package copilot

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

const githubScopes = "read:user"

type DeviceFlowError struct {
	name, message string
	Status        int
	cause         error
}

func (e *DeviceFlowError) Error() string     { return e.message }
func (e *DeviceFlowError) ErrorName() string { return e.name }
func (e *DeviceFlowError) Unwrap() error     { return e.cause }
func processingError(message string) *DeviceFlowError {
	return &DeviceFlowError{name: "OperationProcessingError", message: message}
}

func propertyError(key, reason string) error {
	return processingError(fmt.Sprintf("\"response\" body %q property must %s", key, reason))
}

func formValue(v string) string {
	return strings.NewReplacer("%2A", "*", "~", "%7E").Replace(url.QueryEscape(j.ToWellFormed(v)))
}

func deviceRequest(ctx context.Context, host, path, body string, fetch httpx.Fetcher) (*httpx.Response, error) {
	origin, err := GitHubWebOrigin(host)
	if err != nil {
		return nil, err
	}
	body += "&client_id=" + formValue(ClientID)
	const contentType = "application/x-www-form-urlencoded;charset=UTF-8"
	return fetch(context.WithoutCancel(ctx), origin+path, httpx.FetchInit{Method: "POST", Redirect: httpx.RedirectManual, Headers: []httpx.HeaderLine{{Name: "accept", Value: "application/json"}, {Name: "content-type", Value: contentType}, {Name: "user-agent", Value: UserAgent}}, Body: httpx.FormBody{BytesBody: httpx.BytesBody(body), ContentType: contentType}})
}

var challengePattern = regexp.MustCompile("^[a-zA-Z0-9!#$%&'*+.^_|~-]+(?:[ \\t]|$)")

func deviceResponse(r *httpx.Response, body string, poll bool) (*j.Object, error) {
	ct, _ := r.Headers.Get("content-type")
	essence, _, _ := strings.Cut(ct, ";")
	jsonType := strings.EqualFold(strings.TrimSpace(essence), "application/json")
	value, err := zodx.ParseJSON(body)
	o := obj(value)
	status := r.Status
	if poll && status == 200 && text(o, "error") != "" {
		status = 400
	}
	const wrongType = "\"response\" content-type must be application/json"
	if status != 200 {
		if challenge, _ := r.Headers.Get("www-authenticate"); challengePattern.MatchString(challenge) {
			return nil, &DeviceFlowError{name: "WWWAuthenticateChallengeError", message: "server responded with a challenge in the WWW-Authenticate HTTP Header", Status: status}
		}
		endpoint := "Device Authorization"
		if poll {
			endpoint = "Token"
			if status >= 400 && status < 500 {
				if !jsonType {
					return nil, processingError(wrongType)
				}
				if text(o, "error") != "" {
					return o, nil
				}
			}
		}
		return nil, processingError("\"response\" is not a conform " + endpoint + " Endpoint response (unexpected HTTP status code)")
	}
	if err != nil {
		if !jsonType {
			return nil, processingError(wrongType)
		}
		e := processingError("failed to parse \"response\" body as JSON")
		e.cause = err
		return nil, e
	}
	if o == nil {
		return nil, processingError("\"response\" body must be a top level object")
	}
	return o, nil
}

func requiredString(o *j.Object, k string) error {
	v, ok := o.String(k)
	if !ok {
		return propertyError(k, "be a string")
	}
	if v == "" && k != "scope" {
		return propertyError(k, "not be empty")
	}
	return nil
}

var floatPrefix = regexp.MustCompile("^[+-]?(?:[0-9]+[.]?[0-9]*|[.][0-9]+)(?:[eE][+-]?[0-9]+)?")

func expiresIn(o *j.Object) error {
	v := o.Field("expires_in")
	if !j.IsNumber(v) {
		prefix := floatPrefix.FindString(j.Trim(zodx.StringOf(v)))
		if n, e := strconv.ParseFloat(prefix, 64); e == nil {
			v = j.Float(n)
			o.Set("expires_in", v)
		}
	}
	n, ok := j.ReadFinite(v)
	if !ok {
		return propertyError("expires_in", "be a number")
	}
	if n < 0 {
		return propertyError("expires_in", "be a non-negative number")
	}
	return nil
}

func StartGitHubDeviceFlow(ctx context.Context, host string, fetch httpx.Fetcher) (*j.Object, error) {
	r, err := deviceRequest(ctx, host, "/login/device/code", "scope="+formValue(githubScopes), fetch)
	if err != nil {
		return nil, err
	}
	body, err := ReadResponseText(r)
	if err != nil {
		return nil, err
	}
	if !success(r) {
		return j.NewObject(j.M("ok", false), j.M("error", "GitHub error: "+body)), nil
	}
	o, err := deviceResponse(r, body, false)
	if err != nil {
		return nil, err
	}
	for _, k := range []string{"device_code", "user_code", "verification_uri"} {
		if err := requiredString(o, k); err != nil {
			return nil, err
		}
	}
	if err := expiresIn(o); err != nil {
		return nil, err
	}
	if o.Has("verification_uri_complete") {
		if err := requiredString(o, "verification_uri_complete"); err != nil {
			return nil, err
		}
	}
	if !o.Has("interval") {
		return nil, errors.New("GitHub device authorization response missing interval")
	}
	n, ok := j.ReadFinite(o.Field("interval"))
	if !ok {
		return nil, propertyError("interval", "be a number")
	}
	if n <= 0 {
		return nil, propertyError("interval", "be a positive number")
	}
	return j.NewObject(j.M("ok", true), j.M("data", o)), nil
}

func PollGitHubDeviceFlow(ctx context.Context, host, code string, fetch httpx.Fetcher) (*j.Object, error) {
	if code == "" {
		return nil, j.TypeErrorf("\"deviceCode\" must not be empty")
	}
	r, err := deviceRequest(ctx, host, "/login/oauth/access_token", "device_code="+formValue(code)+"&grant_type="+formValue("urn:ietf:params:oauth:grant-type:device_code"), fetch)
	if err != nil {
		return nil, err
	}
	body, err := ReadResponseText(r)
	if err != nil {
		return nil, err
	}
	o, err := deviceResponse(r, body, true)
	if err != nil || text(o, "error") != "" {
		return o, err
	}
	for _, k := range []string{"access_token", "token_type"} {
		if err := requiredString(o, k); err != nil {
			return nil, err
		}
	}
	kind := strings.ToLower(text(o, "token_type"))
	o.Set("token_type", kind)
	if o.Has("expires_in") {
		if err := expiresIn(o); err != nil {
			return nil, err
		}
	}
	for _, k := range []string{"refresh_token", "scope", "id_token"} {
		if o.Has(k) {
			if err := requiredString(o, k); err != nil {
				return nil, err
			}
		}
	}
	if o.Has("id_token") {
		parts := strings.Split(text(o, "id_token"), ".")
		switch len(parts) {
		case 5:
			return nil, &DeviceFlowError{name: "UnsupportedOperationError", message: "JWE decryption is not configured"}
		case 3:
			header, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[0], "="))
			var value j.Value
			if err == nil {
				value, err = j.Parse(string(header))
			}
			if err != nil {
				return nil, processingError("failed to parse JWT Header body as base64url encoded JSON")
			}
			object, ok := value.(*j.Object)
			if !ok {
				return nil, processingError("JWT Header must be a top level object")
			}
			if text(object, "alg") != "RS256" {
				return nil, processingError(`unexpected JWT "alg" header parameter`)
			}
		default:
			return nil, processingError("Invalid JWT")
		}
		return nil, processingError("unexpected id_token")
	}
	if kind != "bearer" && kind != "dpop" {
		return nil, &DeviceFlowError{name: "UnsupportedOperationError", message: "unsupported `token_type` value"}
	}
	return o, nil
}
