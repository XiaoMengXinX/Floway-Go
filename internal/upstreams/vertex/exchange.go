package vertex

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	proxy "github.com/XiaoMengXinX/Floway-Go/internal/proxy/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

const (
	cloudPlatformScope = "https://www.googleapis.com/auth/cloud-platform"
	jwtLifetimeSeconds = 3600
)

func base64URLJSON(o *jsonx.Object) (string, error) {
	b, err := jsonx.Encode(o)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

type dataError string

func (e dataError) Error() string     { return string(e) }
func (e dataError) ErrorName() string { return "DataError" }

func serviceAccountAssertion(c *jsonx.Object, now int64) (string, error) {
	header := jsonx.NewObject(jsonx.M("alg", "RS256"), jsonx.M("typ", "JWT"), jsonx.M("kid", c.Field("privateKeyId")))
	payload := jsonx.NewObject(jsonx.M("iss", c.Field("clientEmail")), jsonx.M("scope", cloudPlatformScope),
		jsonx.M("aud", c.Field("tokenUri")), jsonx.M("iat", jsonx.Int(now)), jsonx.M("exp", jsonx.Int(now+jwtLifetimeSeconds)))
	h, err := base64URLJSON(header)
	if err != nil {
		return "", err
	}
	p, err := base64URLJSON(payload)
	if err != nil {
		return "", err
	}
	der, err := jsonx.DecodeForgivingBase64(keyData(c.Field("privateKey").(string)))
	if err != nil {
		return "", err
	}
	key, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return "", dataError("Invalid keyData")
	}
	private, ok := key.(*rsa.PrivateKey)
	if !ok {
		return "", dataError("Invalid key type")
	}
	input := h + "." + p
	hash := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(nil, private, crypto.SHA256, hash[:])
	if err != nil {
		return "", err
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

var formEscapes = strings.NewReplacer("%2A", "*", "~", "%7E")

func formComponent(s string) string {
	return formEscapes.Replace(url.QueryEscape(jsonx.ToWellFormed(s)))
}

func tokenRequestBody(c *jsonx.Object, nowSeconds int64) (string, error) {
	if c.Field("type") == "authorized_user" {
		field := func(name string) string { return formComponent(c.Field(name).(string)) }
		return "grant_type=refresh_token&client_id=" + field("clientId") + "&client_secret=" + field("clientSecret") + "&refresh_token=" + field("refreshToken"), nil
	}
	assertion, err := serviceAccountAssertion(c, nowSeconds)
	if err != nil {
		return "", err
	}
	return "grant_type=urn%3Aietf%3Aparams%3Aoauth%3Agrant-type%3Ajwt-bearer&assertion=" + formComponent(assertion), nil
}

type TokenExchangeError struct {
	Status  int
	Body    common.BufferedHTTPBody
	Headers *httpx.Headers
}

func NewTokenExchangeError(status int, body common.BufferedHTTPBody, headers *httpx.Headers) *TokenExchangeError {
	return &TokenExchangeError{Status: status, Body: body, Headers: httpx.NewHeaders(headers.Lines())}
}

func (e *TokenExchangeError) ErrorName() string { return "VertexTokenExchangeError" }
func (e *TokenExchangeError) Error() string {
	return fmt.Sprintf("Google OAuth token exchange failed with HTTP %d: %s", e.Status, core.FormatBodySnippet(e.Body, core.SnippetChars))
}

func mintAccessToken(ctx context.Context, c *jsonx.Object, fetcher httpx.Fetcher) (*AccessTokenEntry, error) {
	now := time.Now()
	form, err := tokenRequestBody(c, now.Unix())
	if err != nil {
		return nil, err
	}
	res, err := fetcher(ctx, c.Field("tokenUri").(string), httpx.FetchInit{
		Method: "POST",
		Headers: []httpx.HeaderLine{
			{Name: "content-type", Value: "application/x-www-form-urlencoded"},
			{Name: "accept", Value: "application/json"},
		},
		Body: httpx.BytesBody(form),
	})
	if err != nil {
		return nil, err
	}
	var body []byte
	if res.Body != nil {
		defer res.Body.Close()
		body, err = io.ReadAll(res.Body)
		if err != nil {
			return nil, err
		}
	}
	if res.Status < 200 || res.Status >= 300 {
		contentType, _ := res.Headers.Get("content-type")
		return nil, NewTokenExchangeError(res.Status, core.ParseBufferedBody(body, contentType), res.Headers)
	}
	text := strings.TrimPrefix(proxy.DecodeUTF8Lossy(body), "\ufeff")
	value, err := jsonx.Parse(text)
	if err != nil {
		return nil, jsonx.WithCause(fmt.Errorf("Google OAuth token exchange returned a non-JSON body (HTTP %d): %s", res.Status, text), err)
	}
	obj, _ := value.(*jsonx.Object)
	token, _ := obj.String("access_token")
	seconds, ok := jsonx.ReadFinite(obj.Field("expires_in"))
	if token == "" || !ok || seconds <= 0 {
		return nil, fmt.Errorf("Google OAuth token exchange returned invalid token payload: %s", text)
	}
	return &AccessTokenEntry{token, float64(now.UnixMilli()) + seconds*1000}, nil
}
