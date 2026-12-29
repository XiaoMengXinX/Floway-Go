// Package oidc implements the dashboard's OpenID Connect authorization code flow.
package oidc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

type Config struct {
	Issuer                                       *weburl.URL
	ClientID, ClientSecret, PublicOrigin, Scopes string
	DefaultGroupIDs                              []int64
	SessionTTLMS                                 int64
}

type Attempt struct {
	State        string `json:"state"`
	Nonce        string `json:"nonce"`
	CodeVerifier string `json:"codeVerifier"`
}

type ProviderAccount struct {
	Issuer, Subject          string
	PreferredUsername, Email *string
	IDTokenClaims            *j.Object
}

type Failure struct {
	Code, Message string
	Cause         error
}

func (f *Failure) ErrorName() string { return "SignInFailure" }
func (f *Failure) Error() string     { return f.Message }
func (f *Failure) Unwrap() error     { return f.Cause }

func diagnostic(err error) string {
	var parts []string
	for ; err != nil; err = errors.Unwrap(err) {
		named, hasName := err.(interface{ ErrorName() string })
		if hasName && named.ErrorName() == "SyntaxError" {
			break
		}
		msg := err.Error()
		if msg == "" {
			switch e := err.(type) {
			case *j.TypeError:
				msg = e.Code
			case *httpx.FetchError:
				msg = e.Code
			case *httpx.SystemError:
				msg = e.Code
			case *httpx.ProtocolError:
				msg = string(e.Code)
			}
			if msg == "" {
				msg = "Error"
				if hasName {
					msg = named.ErrorName()
				}
			}
		}
		if inner := errors.Unwrap(err); inner != nil {
			msg = strings.TrimSuffix(msg, ": "+inner.Error())
		}
		parts = append(parts, msg)
	}
	return strings.Join(parts, ": ")
}

func classify(code string, err error) error {
	if err == nil {
		return nil
	}
	if failure, ok := errors.AsType[*Failure](err); ok {
		return failure
	}
	return &Failure{code, diagnostic(err), err}
}

func request(ctx context.Context, u *weburl.URL, init httpx.FetchInit) (*j.Object, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	init.Redirect = httpx.RedirectManual
	init.Headers = append(init.Headers, httpx.HeaderLine{Name: "accept", Value: "application/json"})
	res, err := platform.Fetcher()(ctx, u.String(), init)
	if err != nil {
		return nil, &Failure{"provider_unavailable", fmt.Sprintf("request to %s failed: %s", u.Origin(), diagnostic(err)), err}
	}
	if res.Status >= 500 {
		if res.Body != nil {
			if err := res.Body.Close(); err != nil {
				return nil, err
			}
		}
		return nil, &Failure{Code: "provider_unavailable", Message: fmt.Sprintf("%s answered %d", u.Origin(), res.Status)}
	}
	if res.Body != nil {
		defer res.Body.Close()
	}
	if init.Method == "POST" && res.Headers != nil {
		header, _ := res.Headers.Get("www-authenticate")
		if strings.Trim(header, ", \t") != "" {
			return nil, classify("misconfigured", &oauthError{"WWWAuthenticateChallengeError", "server responded with a challenge in the WWW-Authenticate HTTP Header"})
		}
	}
	if res.Status != 200 && (init.Method != "POST" || res.Status < 400) {
		return nil, fmt.Errorf("unexpected HTTP response status code %d", res.Status)
	}
	if res.Body == nil {
		return nil, errors.New("expected a response body")
	}
	data, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}
	obj, err := parseObject(data)
	if err != nil {
		return nil, err
	}
	if res.Status != 200 {
		if name, _ := obj.String("error"); name != "" {
			code := "misconfigured"
			if name == "invalid_grant" {
				code = "expired"
			}
			return nil, oauthFailure(code, "ResponseBodyError", "server responded with an error in the response body", name, obj.Field("error_description"))
		}
		return nil, fmt.Errorf("unexpected HTTP response status code %d", res.Status)
	}
	return obj, nil
}

func parseObject(data []byte) (*j.Object, error) {
	v, err := j.Parse(strings.TrimPrefix(string(data), "\uFEFF"))
	if err != nil {
		return nil, j.WithCause(errors.New("failed to parse JSON"), err)
	}
	obj, ok := v.(*j.Object)
	if !ok {
		return nil, errors.New("expected a JSON object")
	}
	return obj, nil
}

func FetchProviderMetadata(ctx context.Context, issuer *weburl.URL) (*j.Object, error) {
	obj, err := discover(ctx, issuer)
	return obj, classify("misconfigured", err)
}

const signingAlgorithms = "id_token_signing_alg_values_supported"

func discover(ctx context.Context, issuer *weburl.URL) (*j.Object, error) {
	if issuer.Protocol() != "https:" && issuer.Protocol() != "http:" {
		return nil, errors.New("invalid issuer protocol")
	}
	endpoint := *issuer
	endpoint.SetComponent("pathname", strings.TrimSuffix(issuer.Pathname(), "/")+"/.well-known/openid-configuration")
	obj, err := request(ctx, &endpoint, httpx.FetchInit{Method: "GET"})
	if err != nil {
		return nil, err
	}
	raw, _ := obj.String("issuer")
	actual, err := weburl.Parse(raw)
	if err != nil || actual.String() != issuer.String() {
		return nil, errors.New(`"response" body "issuer" property does not match the expected value`)
	}
	for _, field := range []string{"authorization_endpoint", "token_endpoint", "jwks_uri"} {
		if !obj.Has(field) {
			return nil, fmt.Errorf("the provider's metadata names no %s", field)
		}
		raw, _ := obj.String(field)
		u, err := weburl.Parse(raw)
		if err != nil || u.Protocol() != "https:" && !(issuer.Protocol() == "http:" && u.Protocol() == "http:") {
			return nil, fmt.Errorf("the provider's metadata has an invalid %s", field)
		}
	}
	if obj.Has(signingAlgorithms) {
		algs, _ := obj.Array(signingAlgorithms)
		var names []string
		usable := false
		for _, v := range algs.All() {
			name, ok := v.(string)
			if !ok {
				break
			}
			names = append(names, name)
			if !strings.HasPrefix(name, "HS") && name != "none" {
				usable = true
			}
		}
		if len(names) == 0 || len(names) != algs.Len() {
			return nil, fmt.Errorf("the provider's metadata has an invalid %s", signingAlgorithms)
		}
		if !usable {
			return nil, fmt.Errorf("the provider signs ID tokens only with %s; choose an RSA or EC signing key for this client", strings.Join(names, ", "))
		}
	}
	return obj, nil
}

type provider struct {
	metadata *j.Object
	keys     keyCache
}
type discovery struct {
	done   chan struct{}
	server *provider
	err    error
}

var cache = struct {
	sync.Mutex
	issuer  string
	server  *provider
	fetched time.Time
	pending map[string]*discovery
}{pending: make(map[string]*discovery)}

func lookup(ctx context.Context, issuer *weburl.URL, schedule platform.BackgroundScheduler) (*provider, error) {
	key := issuer.String()
	cache.Lock()
	if cache.issuer == key && time.Since(cache.fetched) < 5*time.Minute {
		server := cache.server
		cache.Unlock()
		return server, nil
	}
	call := cache.pending[key]
	if call == nil {
		call = &discovery{done: make(chan struct{})}
		cache.pending[key] = call
		cache.Unlock()
		// A disconnected initiator must not cancel discovery for other callers.
		go func() {
			obj, err := FetchProviderMetadata(context.WithoutCancel(ctx), issuer)
			cache.Lock()
			defer cache.Unlock()
			if err == nil {
				call.server = &provider{metadata: obj}
				cache.issuer, cache.server, cache.fetched = key, call.server, time.Now()
			}
			call.err = err
			delete(cache.pending, key)
			close(call.done)
		}()
		if schedule != nil {
			schedule(func() { <-call.done })
		}
	} else {
		cache.Unlock()
	}
	select {
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	case <-call.done:
		return call.server, call.err
	}
}
