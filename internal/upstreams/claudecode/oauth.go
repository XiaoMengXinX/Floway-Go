package claudecode

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
	"golang.org/x/text/encoding/unicode"
)

const (
	AuthorizeURL               = "https://claude.ai/oauth/authorize"
	OAuthTokenURL              = "https://platform.claude.com/v1/oauth/token"
	RedirectURI                = "https://platform.claude.com/oauth/code/callback"
	OAuthScope                 = "org:create_api_key user:profile user:inference"
	SetupTokenScope            = "user:inference"
	SetupTokenExpiresInSeconds = 31536000
	ProfileURL                 = "https://api.anthropic.com/api/oauth/profile"
	UsageProbeURL              = "https://api.anthropic.com/api/oauth/usage"
	oauthBeta                  = "oauth-2025-04-20"
	anthropicVersion           = "2023-06-01"
)

type OAuthSessionTerminatedError struct{ Code, UpstreamMessage string }

func NewOAuthSessionTerminatedError(code, message string) *OAuthSessionTerminatedError {
	return &OAuthSessionTerminatedError{Code: code, UpstreamMessage: message}
}

func (e *OAuthSessionTerminatedError) Error() string {
	return "Claude Code OAuth session terminated: " + e.UpstreamMessage
}

func (e *OAuthSessionTerminatedError) ErrorName() string {
	return "ClaudeCodeOAuthSessionTerminatedError"
}

var exchangeTerminal = []string{"app_session_terminated"}
var refreshTerminal = append(exchangeTerminal, "invalid_grant", "invalid_refresh_token", "invalid_client", "unauthorized_client", "access_denied")

func BuildAuthorizeURL(state, challenge, kind string) string {
	scope := OAuthScope
	if kind == "setup-token" {
		scope = SetupTokenScope
	}
	escape := func(s string) string {
		return strings.NewReplacer("~", "%7E", "%2A", "*").Replace(url.QueryEscape(j.ToWellFormed(s)))
	}
	query := "client_id=" + escape(ClientID) + "&"
	return AuthorizeURL + "?" + query + "response_type=code&code=true&redirect_uri=" + escape(RedirectURI) + "&scope=" + escape(scope) + "&state=" + escape(state) + "&code_challenge=" + escape(challenge) + "&code_challenge_method=S256"
}

func readResponse(r *httpx.Response) ([]byte, string, error) {
	if r.Body == nil {
		return nil, "", nil
	}
	defer r.Body.Close()
	data, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, "", err
	}
	return data, decodeText(data), nil
}

func decodeText(data []byte) string {
	decoded, _ := unicode.UTF8BOM.NewDecoder().Bytes(data)
	return string(decoded)
}

func snippet(s string) string { head, _ := j.CutUTF16(s, 256); return head }
func responseHeaders(h *httpx.Headers) p.Headers {
	var out, cookies p.Headers
	for _, line := range h.Lines() {
		if line.Name == "set-cookie" {
			cookies = append(cookies, p.Plain(line.Name, line.Value))
			continue
		}
		out = append(out, p.Plain(line.Name, line.Value))
	}
	return append(out, cookies...)
}

func extractOAuthError(root *j.Object, raw string) (string, string) {
	nested := object(root, "error")
	code, ok := root.String("error")
	if !ok {
		code, ok = nested.String("code")
	}
	for _, v := range []any{root.Field("error_description"), root.Field("detail"), nested.Field("message")} {
		if msg, ok := v.(string); ok {
			return code, msg
		}
	}
	if ok {
		return code, code
	}
	return "", snippet(raw)
}

func tokenRequest(ctx context.Context, f httpx.Fetcher, body *j.Object, terminal []string) (*j.Object, error) {
	headers := []httpx.HeaderLine{{Name: "content-type", Value: "application/json"}, {Name: "user-agent", Value: UserAgent}, {Name: "accept", Value: "application/json"}}
	r, err := f(ctx, OAuthTokenURL, httpx.FetchInit{Method: "POST", Headers: headers, Body: httpx.BytesBody(common.JSONText(body))})
	if err != nil {
		return nil, err
	}
	data, raw, err := readResponse(r)
	if err != nil {
		return nil, err
	}
	var v any = j.NewObject()
	if raw != "" {
		v, err = zodx.ParseJSON(raw)
	}
	root, _ := v.(*j.Object)
	const prefix = "Claude Code OAuth /token"
	if r.Status == 429 {
		_, msg := extractOAuthError(root, raw)
		ct, _ := r.Headers.Get("content-type")
		limit := core.OAuthTokenRateLimitError{Message: prefix + " returned 429: " + msg, Headers: responseHeaders(r.Headers), Body: core.ParseBufferedBody(data, ct)}
		if retry, ok := r.Headers.Get("retry-after"); ok {
			limit.RetryAfter = &retry
		}
		return nil, core.NewOAuthTokenRateLimitError(limit)
	}
	if err != nil {
		return nil, j.WithCause(fmt.Errorf(prefix+" returned %d with non-JSON body: %s", r.Status, snippet(raw)), err)
	}
	if r.Status < 200 || r.Status >= 300 {
		code, msg := extractOAuthError(root, raw)
		if slices.Contains(terminal, code) {
			return nil, NewOAuthSessionTerminatedError(code, msg)
		}
		return nil, fmt.Errorf(prefix+" returned %d: %s", r.Status, msg)
	}
	if _, array := v.(*j.Array); root == nil && !array {
		return nil, errors.New(prefix + " response is not an object")
	}
	if text(root, "access_token") == "" {
		return nil, errors.New(prefix + " response missing access_token")
	}
	if _, ok := j.ReadFinite(root.Field("expires_in")); !ok {
		return nil, errors.New(prefix + " response missing expires_in")
	}
	result := j.NewObject(j.M("access_token", root.Field("access_token")), j.M("expires_in", root.Field("expires_in")))
	if root.Has("refresh_token") {
		if text(root, "refresh_token") == "" {
			return nil, errors.New(prefix + " response carries non-string refresh_token")
		}
		result.Set("refresh_token", root.Field("refresh_token"))
	}
	scope, ok := root.String("scope")
	if !ok {
		return nil, errors.New(prefix + " response missing scope")
	}
	result.Set("scope", scope)
	return result, nil
}

func ExchangeAuthorizationCode(ctx context.Context, f httpx.Fetcher, code, verifier, state, kind string) (*j.Object, error) {
	body := j.NewObject(j.M("grant_type", "authorization_code"), j.M("code", code), j.M("client_id", ClientID))
	body.Set("redirect_uri", RedirectURI)
	body.Set("code_verifier", verifier)
	body.Set("state", state)
	if kind == "setup-token" {
		body.Set("expires_in", j.Int(SetupTokenExpiresInSeconds))
	}
	return tokenRequest(ctx, f, body, exchangeTerminal)
}

func RefreshAccessToken(ctx context.Context, f httpx.Fetcher, token string) (*j.Object, error) {
	body := j.NewObject(j.M("grant_type", "refresh_token"), j.M("refresh_token", token), j.M("client_id", ClientID))
	return tokenRequest(ctx, f, body, refreshTerminal)
}
