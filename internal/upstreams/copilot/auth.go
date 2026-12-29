package copilot

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

type TokenFetchError struct {
	Head     core.ResponseHead
	Body     common.BufferedHTTPBody
	Status   int
	BodyText string
}

func newTokenFetchError(head core.ResponseHead, body common.BufferedHTTPBody) *TokenFetchError {
	return &TokenFetchError{head, body, head.Status, core.FormatBodySnippet(body, core.SnippetChars)}
}

func (e *TokenFetchError) Error() string {
	return fmt.Sprintf("Copilot token fetch failed: %d %s", e.Status, e.BodyText)
}

func (e *TokenFetchError) ErrorName() string { return "CopilotTokenFetchError" }
func IsTokenFetchError(err error) bool       { var e *TokenFetchError; return errors.As(err, &e) }

type TokenResponseError struct {
	message string
	cause   error
}

func (e *TokenResponseError) Error() string     { return "Copilot token exchange " + e.message }
func (e *TokenResponseError) ErrorName() string { return "CopilotTokenResponseError" }
func (e *TokenResponseError) Unwrap() error     { return e.cause }

var errEmptyToken = errors.New("Copilot githubToken must be a non-empty string")

func ExchangeToken(ctx context.Context, host, token string, fetch httpx.Fetcher) (*j.Object, error) {
	token = j.Trim(token)
	if token == "" {
		return nil, errEmptyToken
	}
	r, err := githubGet(ctx, host, "/copilot_internal/v2/token", GitHubHeaders(token), fetch)
	if err != nil {
		return nil, err
	}
	b, err := readBytes(r)
	if err != nil {
		if success(r) {
			return nil, &TokenResponseError{"returned invalid JSON", err}
		}
		return nil, err
	}
	if !success(r) {
		head := core.ResponseHead{Status: r.Status}
		for _, h := range r.Headers.Lines() {
			head.Headers = append(head.Headers, p.Plain(h.Name, h.Value))
		}
		ct, _ := r.Headers.Get("content-type")
		return nil, newTokenFetchError(head, core.ParseBufferedBody(b, ct))
	}
	raw, err := zodx.ParseJSON(responseText(b))
	if err != nil {
		return nil, &TokenResponseError{"returned invalid JSON", err}
	}
	o := obj(raw)
	if o == nil {
		return nil, &TokenResponseError{"response must be a JSON object", nil}
	}
	if j.Trim(text(o, "token")) == "" {
		return nil, &TokenResponseError{"response missing token", nil}
	}
	if _, ok := j.ReadFinite(o.Field("expires_at")); !ok {
		return nil, &TokenResponseError{"response missing finite expires_at", nil}
	}
	base := text(child(o, "endpoints"), "api")
	if j.Trim(base) == "" {
		return nil, &TokenResponseError{"response missing endpoints.api", nil}
	}
	return j.NewObject(j.M("token", o.Field("token")), j.M("expiresAt", o.Field("expires_at")), j.M("baseUrl", base)), nil
}

type Auth struct {
	ID                      string
	Version                 int64
	GitHubHost, GitHubToken string
}

func authFor(id string, version int64, cfg *j.Object) Auth {
	return Auth{id, version, text(cfg, "githubHost"), text(cfg, "githubToken")}
}

type AcquiredToken struct {
	Token         *j.Object
	FreshlyMinted bool
}
type TokenOptions struct {
	Detach core.DetachFunc
	Log    *p.Logger
}

const (
	tokenTTL      = 60000
	maxRetries    = 3
	minTimeout    = time.Second
	backoffFactor = 2
)

type cachedToken struct {
	version  int64
	entry    *j.Object
	cachedAt int64
}

var tokenCache = struct {
	sync.Mutex
	entries map[string]cachedToken
}{entries: make(map[string]cachedToken)}
var tokenFlights = core.NewOAuthFlightRegistry(0)

func ClearInProcessTokenCache() {
	tokenCache.Lock()
	defer tokenCache.Unlock()
	clear(tokenCache.entries)
}

func validToken(o *j.Object, now time.Time) bool {
	return text(o, "token") != "" && number(o, "expiresAt") > float64(now.Unix()+60)
}

func cached(auth Auth) *j.Object {
	tokenCache.Lock()
	defer tokenCache.Unlock()
	entry, ok := tokenCache.entries[auth.ID]
	now := time.Now()
	if ok && entry.version == auth.Version && validToken(entry.entry, now) && now.UnixMilli()-entry.cachedAt < tokenTTL {
		return entry.entry
	}
	return nil
}

func remember(auth Auth, token *j.Object) {
	tokenCache.Lock()
	defer tokenCache.Unlock()
	tokenCache.entries[auth.ID] = cachedToken{auth.Version, token, time.Now().UnixMilli()}
}

func InvalidateToken(ctx context.Context, id, rejected string, repo *core.RuntimeRepo) error {
	tokenCache.Lock()
	if e, ok := tokenCache.entries[id]; ok && text(e.entry, "token") == rejected {
		delete(tokenCache.entries, id)
	}
	tokenCache.Unlock()
	return repo.Upstreams.SaveState(ctx, id, func(raw any, _ int64) (any, error) {
		state, err := ReadUpstreamState(raw)
		if err != nil {
			return nil, err
		}
		if token := child(state, "copilotToken"); token == nil || text(token, "token") != rejected {
			return raw, nil
		}
		state.Set("copilotToken", nil)
		return state, nil
	})
}

func sleepAbortable(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return httpx.AbortReason(ctx)
	case <-timer.C:
		return nil
	}
}

func retryable(err error) bool {
	var f *TokenFetchError
	if errors.As(err, &f) {
		return f.Status >= 500 && f.Status <= 599
	}
	var r *TokenResponseError
	if errors.As(err, &r) {
		return false
	}
	var t httpx.TransportFailure
	return !errors.As(err, &t) || httpx.IsFailoverTransportError(err)
}

func retryTokenFetch(ctx context.Context, auth Auth, fetch httpx.Fetcher, log *p.Logger) (*j.Object, error) {
	delay := minTimeout
	for attempt := 0; ; attempt++ {
		if ctx.Err() != nil {
			return nil, httpx.AbortReason(ctx)
		}
		token, err := ExchangeToken(ctx, auth.GitHubHost, auth.GitHubToken, fetch)
		if err == nil {
			return token, nil
		}
		if ctx.Err() != nil {
			return nil, httpx.AbortReason(ctx)
		}
		if attempt == maxRetries || !retryable(err) {
			return nil, err
		}
		message := fmt.Sprintf("Retry %d/%d after %dms: %s", attempt+1, maxRetries, delay.Milliseconds(), err)
		if log != nil {
			log.Warn(message)
		} else {
			consoleWarn(message)
		}
		if err := sleepAbortable(ctx, delay); err != nil {
			return nil, err
		}
		delay *= backoffFactor
	}
}

func loadPersisted(ctx context.Context, auth Auth, repo *core.RuntimeRepo) (*j.Object, error) {
	r, err := repo.Upstreams.GetByID(ctx, auth.ID)
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, fmt.Errorf("Copilot upstream %s disappeared mid-token-refresh", auth.ID)
	}
	if r.Version != auth.Version {
		return nil, nil
	}
	state, err := ReadUpstreamState(r.State)
	if err != nil {
		return nil, err
	}
	token := child(state, "copilotToken")
	if validToken(token, time.Now()) {
		return token, nil
	}
	return nil, nil
}

func persistMinted(ctx context.Context, auth Auth, token *j.Object, repo *core.RuntimeRepo, log *p.Logger) {
	err := repo.Upstreams.SaveState(ctx, auth.ID, func(raw any, version int64) (any, error) {
		if auth.Version != version {
			return raw, nil
		}
		state, err := ReadUpstreamState(raw)
		if err != nil {
			return nil, err
		}
		state.Set("copilotToken", token)
		return state, nil
	})
	if err != nil {
		if log != nil {
			log.Warn("Failed to persist Copilot token for "+auth.ID, p.F("error", err))
		} else {
			consoleWarn("Failed to persist Copilot token for "+auth.ID+":", err)
		}
	}
}

func AcquireToken(ctx context.Context, auth Auth, fetch httpx.Fetcher, repo *core.RuntimeRepo, opts TokenOptions) (AcquiredToken, error) {
	if j.Trim(auth.GitHubToken) == "" {
		return AcquiredToken{}, errEmptyToken
	}
	if token := cached(auth); token != nil {
		return AcquiredToken{token, false}, nil
	}
	return core.RunSingleFlight(ctx, tokenFlights, core.OAuthFlight[AcquiredToken]{Key: common.JSONText(j.NewArray(auth.ID, j.Int(auth.Version))), Detach: opts.Detach, Execute: func(ctx context.Context) (AcquiredToken, error) {
		token, err := loadPersisted(ctx, auth, repo)
		if err != nil {
			return AcquiredToken{}, err
		}
		fresh := token == nil
		if fresh {
			token, err = retryTokenFetch(ctx, auth, fetch, opts.Log)
			if err != nil {
				return AcquiredToken{}, err
			}
		}
		remember(auth, token)
		if fresh {
			persistMinted(ctx, auth, token, repo, opts.Log)
		}
		return AcquiredToken{token, fresh}, nil
	}})
}

func ResolveToken(ctx context.Context, auth Auth, fetch httpx.Fetcher, repo *core.RuntimeRepo, opts TokenOptions) (p.Result[AcquiredToken], error) {
	var t AcquiredToken
	var err error
	if ctx.Err() == nil {
		t, err = AcquireToken(ctx, auth, fetch, repo, opts)
		if err == nil {
			return p.Ok(t), nil
		}
	}
	var f *TokenFetchError
	switch {
	case ctx.Err() != nil:
		err = core.AbortedErrorResult(ctx, err).Err
	case errors.As(err, &f):
		err = core.RawErrorResult(f.Head, f.Body).Err
	case httpx.IsFailoverTransportError(err):
		err = core.TransportErrorResult(err, nil).Err
	default:
		return p.Result[AcquiredToken]{}, err
	}
	return p.Err[AcquiredToken](err), nil
}
