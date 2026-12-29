package chatgpt

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strings"
	"time"

	"golang.org/x/text/encoding/unicode"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func TokenExpiresAt(seconds float64) float64 { return float64(time.Now().UnixMilli()) + seconds*1000 }

var formEscapes = strings.NewReplacer("~", "%7E", "%2A", "*")

func form(fields ...string) string {
	var pairs []string
	for i := 0; i < len(fields); i += 2 {
		k, v := fields[i], fields[i+1]
		escaped := url.QueryEscape(j.ToWellFormed(v))
		pairs = append(pairs, k+"="+formEscapes.Replace(escaped))
	}
	return strings.Join(pairs, "&")
}

func BuildAuthorizeURL(state, challenge string) string {
	return AuthorizeURL + "?" + form(
		"response_type", "code",
		"client_id", ClientID,
		"redirect_uri", RedirectURI,
		"scope", OAuthScope,
		"state", state,
		"code_challenge", challenge,
		"code_challenge_method", "S256",
		"id_token_add_organizations", "true",
		"codex_cli_simplified_flow", "true",
		"originator", Originator,
	)
}

type OAuthSessionTerminatedError struct{ Code, UpstreamMessage string }

func (e *OAuthSessionTerminatedError) ErrorName() string { return "ChatGPTOAuthSessionTerminatedError" }

func (e *OAuthSessionTerminatedError) Error() string {
	return "ChatGPT OAuth session terminated: " + e.UpstreamMessage
}

var exchangeTerminal = []string{"app_session_terminated"}
var refreshTerminal = append(exchangeTerminal, "invalid_grant", "invalid_refresh_token", "invalid_client", "unauthorized_client", "access_denied")

func decodeText(b []byte) string { s, _ := unicode.UTF8BOM.NewDecoder().Bytes(b); return string(s) }

func readBytes(r *httpx.Response) ([]byte, error) {
	if r.Body == nil {
		return nil, nil
	}
	defer r.Body.Close()
	return io.ReadAll(r.Body)
}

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

func tokenRequest(ctx context.Context, f httpx.Fetcher, body string, terminal []string) (*j.Object, error) {
	resp, err := f(ctx, OAuthTokenURL, httpx.FetchInit{Method: "POST", Headers: []httpx.HeaderLine{
		{Name: "content-type", Value: "application/x-www-form-urlencoded"},
		{Name: "user-agent", Value: OAuthUserAgent},
		{Name: "accept", Value: "application/json"},
	}, Body: httpx.BytesBody(body)})
	if err != nil {
		return nil, err
	}
	data, err := readBytes(resp)
	if err != nil {
		return nil, err
	}
	raw := decodeText(data)
	v, err := zodx.ParseJSON(raw)
	if err != nil {
		v = j.NewObject()
	}
	obj, ok := v.(*j.Object)
	if resp.Status < 200 || resp.Status >= 300 {
		code, has := obj.String("error")
		message := code
		if !has {
			detail := object(obj, "error")
			code = text(detail, "code")
			if message, has = detail.String("message"); !has {
				if message, has = obj.String("detail"); !has {
					message, _ = j.CutUTF16(raw, 256)
				}
			}
		}
		failure := fmt.Sprintf("ChatGPT OAuth /token returned %d: %s", resp.Status, message)
		if resp.Status == 429 {
			content, _ := resp.Headers.Get("content-type")
			limit := core.OAuthTokenRateLimitError{Message: failure, Body: core.ParseBufferedBody(data, content), Headers: responseHeaders(resp.Headers)}
			if s, ok := resp.Headers.Get("retry-after"); ok {
				limit.RetryAfter = &s
			}
			return nil, core.NewOAuthTokenRateLimitError(limit)
		}
		if slices.Contains(terminal, code) {
			return nil, &OAuthSessionTerminatedError{code, message}
		}
		return nil, errors.New(failure)
	}
	const prefix = "ChatGPT OAuth /token response "
	if _, array := v.(*j.Array); !ok && !array {
		return nil, errors.New(prefix + "is not an object")
	}
	result := j.NewObject()
	for _, k := range []string{"access_token", "refresh_token", "id_token"} {
		if value := text(obj, k); value != "" {
			result.Set(k, value)
		} else if k != "id_token" {
			return nil, errors.New(prefix + "missing " + k)
		}
	}
	if _, ok := j.ReadFinite(obj.Field("expires_in")); !ok {
		return nil, errors.New(prefix + "missing expires_in")
	}
	result.Set("expires_in", obj.Field("expires_in"))
	return result, nil
}

func ExchangeAuthorizationCode(ctx context.Context, f httpx.Fetcher, code, verifier string) (*j.Object, error) {
	resp, err := tokenRequest(ctx, f, form("grant_type", "authorization_code", "client_id", ClientID, "code", code, "redirect_uri", RedirectURI, "code_verifier", verifier), exchangeTerminal)
	if err == nil && !resp.Has("id_token") {
		return nil, errors.New("ChatGPT OAuth /token response missing id_token")
	}
	return resp, err
}

func RefreshAccessToken(ctx context.Context, f httpx.Fetcher, token string) (*j.Object, error) {
	return tokenRequest(ctx, f, form("grant_type", "refresh_token", "refresh_token", token, "client_id", ClientID, "scope", OAuthScope), refreshTerminal)
}
