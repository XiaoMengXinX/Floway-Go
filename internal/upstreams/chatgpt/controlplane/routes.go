package controlplane

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	gw "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	g "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/chatgpt"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/chatgpt/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	z "github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

var (
	authorizeBody = cp.OAuthAuthorizeURLBody
	previewBody   = z.Object(z.F("raw_json", z.String().Min(1)))
	refreshBody   = cp.RecordOnlyBody
	creditsBody   = cp.RecordOnlyBody
	consumeBody   = cp.RecordOnlyBody.Extend(z.F("credit_id", z.String().Min(1)), z.F("idempotency_key", z.String().Min(1)))
	manualBody    = z.Object(
		z.F("access_token", z.String().Min(1)),
		z.F("refresh_token", z.String().Nullable().ExactOptional()),
		z.F("id_token", z.String().Nullable().ExactOptional()),
		z.F("account_id", z.String().Nullable().ExactOptional()),
		z.F("email", z.String().Nullable().ExactOptional()),
		z.F("plan_type", z.String().Nullable().ExactOptional()),
		z.F("expires_at", z.Union(z.Number(), z.String()).Nullable().ExactOptional()),
	)
	ImportExchangeBody = cp.RecordOnlyBody.Extend(
		z.F("json", previewBody.Extend(z.F("source_index", z.Number().Int().NonNegative())).ExactOptional()),
		z.F("callback", z.Object(z.F("code", z.String().Min(1)), z.F("verifier", z.String().Min(1))).ExactOptional()),
		z.F("manual", manualBody.ExactOptional()),
	).Refine(func(raw any) bool {
		o := raw.(*j.Object)
		n := 0
		for _, key := range []string{"json", "callback", "manual"} {
			if o.Has(key) {
				n++
			}
		}
		return n == 1
	}, "Provide exactly one of json, callback, or manual")
)

const wrongKind = "Upstream is not a ChatGPT upstream"
const notFound = "Upstream not found"

type Services struct {
	Storage  func() (*core.RuntimeRepo, func(context.Context, string) (*repo.StoredUpstream, error), error)
	Resolve  func(context.Context, cp.FetcherOptions) (httpx.Fetcher, error)
	Schedule platform.BackgroundScheduler
}

func storage() (*core.RuntimeRepo, func(context.Context, string) (*repo.StoredUpstream, error), error) {
	db, err := repo.Get()
	if err != nil {
		return nil, nil, err
	}
	return runtimeRepo(db), db.Upstreams.GetByID, nil
}

type routes struct {
	cp.RouteDeps
	Services
}

type response struct {
	status int
	body   *j.Object
	err    error
}

func failure(status int, message string) response {
	return response{status: status, body: j.NewObject(j.M("error", message))}
}

func internal(err error) response         { return response{err: err} }
func ok(key string, v any) response       { return response{status: 200, body: j.NewObject(j.M(key, v))} }
func text(o *j.Object, key string) string { s, _ := o.String(key); return s }

func NewRoutes(deps cp.RouteDeps, services Services) http.Handler {
	rt := routes{deps, services}
	mux := http.NewServeMux()
	for path, schema := range map[string]z.Schema{
		"/import/preview":        previewBody,
		"/import/exchange":       ImportExchangeBody,
		"/oauth/authorize-url":   authorizeBody,
		"/oauth/refresh":         refreshBody,
		"/reset-credits":         creditsBody,
		"/reset-credits/consume": consumeBody,
	} {
		mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
			res := rt.handle(r, path, schema)
			if res.err != nil {
				_ = gw.InternalErrorResponse(w, r, res.err)
				return
			}
			_ = gw.WriteJSON(w, r, res.status, res.body)
		})
	}
	return mux
}

func (rt routes) handle(r *http.Request, path string, schema z.Schema) response {
	ctx := r.Context()
	raw, err := z.ReadJSONBody(r)
	if err != nil {
		return failure(400, err.Error())
	}
	parsed, err := z.Parse(ctx, schema, raw)
	if err != nil {
		var invalid *z.Error
		if errors.As(err, &invalid) {
			return failure(400, invalid.FirstMessage())
		}
		return internal(err)
	}
	o := parsed.(*j.Object)
	if path == "/import/preview" {
		candidates, err := g.PreviewJSON(text(o, "raw_json"))
		if err != nil {
			return failure(400, err.Error())
		}
		return ok("candidates", candidates)
	}
	record, _ := o.Object("record")
	id := text(record, "id")
	user, err := gw.UserFromContext(ctx)
	if err != nil {
		return internal(err)
	}
	subject := j.NewObject(j.M("id", j.Int(user.ID)), j.M("username", user.Username), j.M("isAdmin", user.IsAdmin))
	if status, msg := rt.FullUpstreamActionError(subject, id); status != 0 {
		return failure(status, msg)
	}
	if path == "/oauth/authorize-url" {
		return ok("authorize_url", g.BuildAuthorizeURL(text(o, "state"), text(o, "challenge")))
	}
	if record.Field("kind") != g.Kind {
		return failure(400, wrongKind)
	}
	switch path {
	case "/import/exchange":
		if id != "" && rt.Background != nil {
			rt.Schedule = rt.Background(r)
		}
		return rt.exchange(ctx, o, record, id)
	case "/oauth/refresh":
		return rt.refresh(ctx, record, id)
	default:
		return rt.reset(ctx, o, record, id, path == "/reset-credits/consume")
	}
}

func options(record *j.Object, id string) cp.FetcherOptions {
	location := gw.GetRuntimeLocation()
	opts := cp.FetcherOptions{RuntimeLocation: &location}
	if id != "" {
		opts.UpstreamID = &id
	}
	if list, ok := record.Array("proxy_fallback_list"); ok {
		opts.Override = make([]s.ProxyFallbackEntry, list.Len())
		for i, v := range list.All() {
			item := v.(*j.Object)
			opts.Override[i].ID = text(item, "id")
			colos, _ := item.Array("colos")
			for _, colo := range colos.All() {
				opts.Override[i].Colos = append(opts.Override[i].Colos, colo.(string))
			}
		}
	}
	return opts
}

func (rt routes) exchange(ctx context.Context, o, record *j.Object, id string) response {
	var patch *j.Object
	var err error
	opts := options(record, id)
	callback, isCallback := o.Object("callback")
	if isCallback {
		f, e := rt.Resolve(ctx, opts)
		if e != nil {
			return failure(400, e.Error())
		}
		if err := httpx.AbortReason(ctx); err != nil {
			return internal(err)
		}
		patch, err = g.ImportCallback(context.WithoutCancel(ctx), f, text(callback, "code"), text(callback, "verifier"))
	} else if raw, ok := o.Object("json"); ok {
		patch, err = g.ImportJSON(text(raw, "raw_json"), raw.Field("source_index"))
	} else {
		manual, _ := o.Object("manual")
		patch, err = g.ImportManual(manual)
	}
	if err != nil {
		msg, _ := cp.UpstreamErrorMessage(err)
		return failure(400, msg)
	}
	if id != "" {
		if !isCallback && ctx.Err() != nil {
			return internal(ctx.Err())
		}
		ctx = context.WithoutCancel(ctx)
		_, load, err := rt.Storage()
		if err != nil {
			return internal(err)
		}
		previous, err := load(ctx, id)
		if err != nil {
			return internal(err)
		}
		if previous == nil {
			return failure(404, notFound)
		}
		if previous.Kind != g.Kind {
			return failure(400, wrongKind)
		}
		next := previous.UpstreamRecord
		next.Config = patch.Field("config")
		next.State = patch.Field("state")
		next.UpdatedAt = g.Stamp()
		_, err = rt.SaveUpstream(ctx, cp.Change{Previous: &previous.UpstreamRecord, PreviousVersion: previous.Version, PreviousModelsCache: previous.ModelsCache, Next: &next, RuntimeLocation: opts.RuntimeLocation, Scheduler: rt.Schedule})
		if err != nil {
			return internal(err)
		}
	}
	return ok("patch", patch)
}

func inactive(account *j.Object) string {
	return "ChatGPT upstream is " + text(account, "state") + "; re-run OAuth exchange to recover"
}

func (rt routes) refresh(ctx context.Context, record *j.Object, id string) response {
	if id == "" {
		return failure(400, "refresh requires a persisted upstream")
	}
	state, err := shared.ReadState(record.Field("state"))
	if err != nil {
		return internal(err)
	}
	account := shared.Account(state)
	if account.Field("state") != "active" {
		return failure(400, inactive(account))
	}
	fetcher, err := rt.Resolve(ctx, options(record, id))
	if err != nil {
		return failure(400, err.Error())
	}
	db, _, err := rt.Storage()
	if err != nil {
		return internal(err)
	}
	ref := g.AccountRef{Repo: db, UpstreamID: id, AccountID: account.Field("chatgptAccountId")}
	if _, err := ensureAccess(ctx, ref, fetcher, true); err != nil {
		var action *actionError
		if errors.As(err, &action) {
			return failure(action.status, action.message)
		}
		return internal(err)
	}
	saved, err := db.Upstreams.GetByID(context.WithoutCancel(ctx), id)
	if err != nil {
		return internal(err)
	}
	if saved == nil {
		return failure(404, notFound)
	}
	return ok("patch", j.NewObject(j.M("state", saved.State)))
}

type actionError struct {
	status  int
	message string
}

func (e *actionError) Error() string { return e.message }

func actionFailure(err error) response {
	var action *actionError
	if errors.As(err, &action) {
		return failure(action.status, action.message)
	}
	return failure(502, err.Error())
}

func ensureAccess(ctx context.Context, ref g.AccountRef, f httpx.Fetcher, force bool) (*j.Object, error) {
	if err := httpx.AbortReason(ctx); err != nil {
		return nil, err
	}
	// A control-plane refresh times out the waiter, not the token exchange.
	// A provider may already have invalidated the previous refresh token.
	ctx = context.WithoutCancel(ctx)
	fetch := func(_ context.Context, url string, init httpx.FetchInit) (*httpx.Response, error) {
		return f(ctx, url, init)
	}
	token, err := ref.EnsureAccessToken(ctx, g.AccessOptions{Fetcher: fetch, Force: force})
	var terminal *g.OAuthSessionTerminatedError
	var only *g.AccessOnlyCredentialError
	if errors.As(err, &terminal) {
		if saveErr := ref.PersistRefreshFailure(ctx, terminal.UpstreamMessage); saveErr != nil {
			return nil, saveErr
		}
		return nil, &actionError{400, fmt.Sprintf("ChatGPT refresh failed: %s. Re-run OAuth exchange to recover.", terminal.UpstreamMessage)}
	}
	if force && errors.As(err, &only) {
		return nil, &actionError{400, only.Error()}
	}
	if force && err != nil {
		return nil, &actionError{502, err.Error()}
	}
	return token, err
}

type access struct {
	ref g.AccountRef
	api g.API
}

func (rt routes) actionAccess(ctx context.Context, record *j.Object, id string) (*access, error) {
	if id == "" {
		return nil, &actionError{400, "ChatGPT reset credits require a persisted upstream"}
	}
	db, _, err := rt.Storage()
	if err != nil {
		return nil, err
	}
	stored, err := db.Upstreams.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if stored == nil {
		return nil, &actionError{404, notFound}
	}
	if stored.Kind != g.Kind {
		return nil, &actionError{400, wrongKind}
	}
	config, err := g.ParseConfig(stored.Config)
	if err != nil {
		return nil, err
	}
	state, err := shared.ReadState(stored.State)
	if err != nil {
		return nil, err
	}
	accountID := shared.Account(config).Field("chatgptAccountId")
	if shared.FindAccountIndex(state, accountID) < 0 {
		return nil, &actionError{400, "Configured ChatGPT account is missing from stored state"}
	}
	if account := shared.Account(state); account.Field("state") != "active" {
		return nil, &actionError{400, inactive(account)}
	}
	f, err := rt.Resolve(ctx, options(record, id))
	if err != nil {
		return nil, &actionError{400, err.Error()}
	}
	ref := g.AccountRef{Repo: db, UpstreamID: id, AccountID: accountID}
	token, err := ensureAccess(ctx, ref, f, false)
	if err != nil {
		return nil, err
	}
	return &access{ref, g.API{Fetcher: f, AccessToken: text(token, "token"), AccountID: accountID}}, nil
}

func (a *access) withResetAccess(ctx context.Context, operation func(g.API) (*j.Object, error)) (*j.Object, error) {
	result, err := operation(a.api)
	var request *g.ResetRequestError
	if !errors.As(err, &request) || request.Status != 401 {
		return result, err
	}
	token, err := a.ref.Invalidate(ctx, a.api.AccessToken)
	if err != nil {
		return nil, err
	}
	if token == nil {
		token, err = ensureAccess(ctx, a.ref, a.api.Fetcher, false)
		if err != nil {
			return nil, err
		}
	}
	a.api.AccessToken = text(token, "token")
	return operation(a.api)
}

func (rt routes) reset(ctx context.Context, o, record *j.Object, id string, consume bool) response {
	a, err := rt.actionAccess(ctx, record, id)
	if err != nil {
		return actionFailure(err)
	}
	list := func(api g.API) (*j.Object, error) { return api.FetchResetCredits(ctx) }
	if !consume {
		data, err := a.withResetAccess(ctx, list)
		if err != nil {
			return actionFailure(err)
		}
		return ok("reset_credits", data)
	}
	outcome, err := a.withResetAccess(ctx, func(api g.API) (*j.Object, error) {
		return api.ConsumeResetCredit(ctx, text(o, "credit_id"), text(o, "idempotency_key"))
	})
	if err != nil {
		return failure(502, err.Error())
	}
	var messages []string
	switch outcome.Field("code") {
	case "reset", "already_redeemed":
		if err := a.ref.ClearQuota(context.WithoutCancel(ctx)); err != nil {
			messages = append(messages, err.Error())
		}
	}
	var credits, message any
	if data, err := a.withResetAccess(ctx, list); err != nil {
		messages = append(messages, err.Error())
	} else {
		credits = data
	}
	if len(messages) > 0 {
		message = strings.Join(messages, "; ")
	}
	return response{status: 200, body: j.NewObject(j.M("outcome", outcome), j.M("reset_credits", credits), j.M("refresh_error", message))}
}
