package oidc

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dial"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
	"golang.org/x/text/encoding/unicode"
)

func randomValue() string {
	var b [32]byte
	rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

func decodeField(s string) string {
	b := []byte(strings.ReplaceAll(s, "+", " "))
	out := b[:0]
	for len(b) > 0 {
		if b[0] == '%' && len(b) >= 3 {
			if n, err := strconv.ParseUint(string(b[1:3]), 16, 8); err == nil {
				out = append(out, byte(n))
				b = b[3:]
				continue
			}
		}
		out = append(out, b[0])
		b = b[1:]
	}
	result, _ := unicode.UTF8.NewDecoder().Bytes(out)
	return string(result)
}

func params(raw string) dial.URLSearchParams {
	var pairs dial.URLSearchParams
	for item := range strings.SplitSeq(strings.TrimPrefix(j.ToWellFormed(raw), "?"), "&") {
		if item != "" {
			key, value, _ := strings.Cut(item, "=")
			pairs = append(pairs, [2]string{decodeField(key), decodeField(value)})
		}
	}
	return pairs
}

func CallbackState(callback string) (string, bool) {
	for _, pair := range params(callback) {
		if pair[0] == "state" {
			return pair[1], true
		}
	}
	return "", false
}

func endpoint(meta *j.Object, key string) *weburl.URL {
	raw, _ := meta.String(key)
	u, _ := weburl.Parse(raw)
	return u
}

func (c Config) redirectURI() string { return c.PublicOrigin + "/login/callback" }

func BeginAuthorization(ctx context.Context, c Config, schedule platform.BackgroundScheduler) (string, Attempt, error) {
	p, err := lookup(ctx, c.Issuer, schedule)
	if err != nil {
		return "", Attempt{}, err
	}
	a := Attempt{randomValue(), randomValue(), randomValue()}
	hash := sha256.Sum256([]byte(a.CodeVerifier))
	u := endpoint(p.metadata, "authorization_endpoint")
	pairs := params(u.Search())
	fields := dial.URLSearchParams{
		{"client_id", c.ClientID}, {"redirect_uri", c.redirectURI()}, {"response_type", "code"}, {"scope", c.Scopes},
		{"state", a.State}, {"nonce", a.Nonce}, {"code_challenge", base64.RawURLEncoding.EncodeToString(hash[:])}, {"code_challenge_method", "S256"},
	}
	for _, field := range fields {
		kept := pairs[:0]
		replaced := false
		for _, pair := range pairs {
			if pair[0] != field[0] {
				kept = append(kept, pair)
			} else if !replaced {
				kept = append(kept, field)
				replaced = true
			}
		}
		if !replaced {
			kept = append(kept, field)
		}
		pairs = kept
	}
	u.SetComponent("search", string(pairs.Encode().BytesBody))
	return u.String(), a, nil
}

type oauthError struct {
	name, message string
}

func (e *oauthError) ErrorName() string { return e.name }
func (e *oauthError) Error() string     { return e.message }

func oauthFailure(code, kind, message, name string, description j.Value) *Failure {
	obj := j.NewObject()
	obj.Set("error", name)
	obj.Set("error_description", description)
	data, _ := j.Encode(obj)
	return &Failure{code, message + " " + string(data), &oauthError{kind, message}}
}

func callbackCode(meta *j.Object, callback, state string) (string, error) {
	values := url.Values{}
	for _, pair := range params(callback) {
		values.Add(pair[0], pair[1])
	}
	for _, key := range []string{"iss", "state", "error", "code", "response", "id_token", "token", "access_token"} {
		if len(values[key]) > 1 {
			return "", fmt.Errorf("duplicate %q parameter", key)
		}
	}
	if values.Has("response") {
		return "", errors.New("unexpected JWT authorization response")
	}
	required, _ := meta.Bool("authorization_response_iss_parameter_supported")
	if (required || values.Has("iss")) && values.Get("iss") != meta.Field("issuer") {
		return "", errors.New(`unexpected "iss" response parameter`)
	}
	if !values.Has("state") || values.Get("state") != state {
		return "", errors.New(`unexpected "state" response parameter`)
	}
	if values.Has("error") {
		name := values.Get("error")
		code := "misconfigured"
		switch name {
		case "access_denied":
			code = "cancelled"
		case "server_error", "temporarily_unavailable":
			code = "provider_unavailable"
		}
		var desc j.Value = j.Undefined
		if values.Has("error_description") {
			desc = values.Get("error_description")
		}
		return "", oauthFailure(code, "AuthorizationResponseError", "authorization response from the server is an error", name, desc)
	}
	if values.Has("id_token") || values.Has("token") || values.Has("access_token") {
		return "", errors.New("unexpected implicit or hybrid authorization response")
	}
	if values.Get("code") == "" {
		return "", errors.New(`missing "code" response parameter`)
	}
	return values.Get("code"), nil
}

func includes(a *j.Array, s string) bool {
	for _, v := range a.All() {
		if v == s {
			return true
		}
	}
	return false
}

func usePost(meta *j.Object) (bool, error) {
	const post = "client_secret_post"
	methods, _ := meta.Get("token_endpoint_auth_methods_supported")
	switch v := methods.(type) {
	case nil:
		return false, nil
	case *j.Array:
		return includes(v, post), nil
	case string:
		return strings.Contains(v, post), nil
	default:
		return false, errors.New("token_endpoint_auth_methods_supported.includes is not a function")
	}
}

func basicPart(s string) string {
	return strings.ReplaceAll(url.QueryEscape(j.ToWellFormed(s)), "~", "%7E")
}

func CompleteAuthorization(ctx context.Context, c Config, callback string, a Attempt, schedule platform.BackgroundScheduler) (ProviderAccount, error) {
	p, err := lookup(ctx, c.Issuer, schedule)
	if err != nil {
		return ProviderAccount{}, err
	}
	post, err := usePost(p.metadata)
	if err != nil {
		return ProviderAccount{}, err
	}
	code, err := callbackCode(p.metadata, callback, a.State)
	if err != nil {
		return ProviderAccount{}, classify("rejected", err)
	}
	form := dial.URLSearchParams{{"redirect_uri", c.redirectURI()}, {"code", code}, {"code_verifier", a.CodeVerifier}, {"grant_type", "authorization_code"}}
	init := httpx.FetchInit{Method: "POST"}
	if post {
		form = append(form, [2]string{"client_id", c.ClientID}, [2]string{"client_secret", c.ClientSecret})
	} else {
		encoded := base64.StdEncoding.EncodeToString([]byte(basicPart(c.ClientID) + ":" + basicPart(c.ClientSecret)))
		init.Headers = []httpx.HeaderLine{{Name: "authorization", Value: "Basic " + encoded}}
	}
	body := form.Encode()
	body.ContentType = "application/x-www-form-urlencoded"
	init.Body = body
	tokens, err := request(ctx, endpoint(p.metadata, "token_endpoint"), init)
	if err != nil {
		return ProviderAccount{}, classify("rejected", err)
	}
	account, err := p.identity(ctx, tokens, c.ClientID, a.Nonce)
	return account, classify("rejected", err)
}
