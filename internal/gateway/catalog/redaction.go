package catalog

import (
	"cmp"
	"context"
	"errors"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dial"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
	"golang.org/x/text/encoding/unicode"
)

var credentialHeaders = []string{"authorization", "x-api-key", "api-key", "x-goog-api-key"}
var credentialQueryWords = []string{"key", "token", "secret", "password", "credential", "auth", "sig", "signature"}
var camelBoundary = regexp.MustCompile("([a-z0-9])([A-Z])")
var credentialName = regexp.MustCompile("(?i)^(?:x?api|access|refresh|client|auth)(?:key|token|secret|password|credential|sig|signature)$")
var percentByte = regexp.MustCompile("%[0-9a-fA-F]{2}")
var executionBase, _ = weburl.Parse("https://execution.floway")

func isCredentialQueryParam(name string) bool {
	if credentialName.MatchString(name) {
		return true
	}
	words := strings.ToLower(camelBoundary.ReplaceAllString(name, "${1}_${2}"))
	for _, word := range strings.FieldsFunc(words, func(r rune) bool { return r == '-' || r == '_' }) {
		if slices.Contains(credentialQueryWords, word) {
			return true
		}
	}
	return false
}

func decodeForm(s string) string {
	decoded := percentByte.ReplaceAllStringFunc(strings.ReplaceAll(s, "+", " "), func(pair string) string {
		v, _ := url.PathUnescape(pair)
		return v
	})
	text, _ := unicode.UTF8.NewDecoder().String(decoded)
	return text
}

var componentEscapes = strings.NewReplacer("+", "%20", "%21", "!", "%27", "'", "%28", "(", "%29", ")", "%2A", "*")

type credentials struct {
	mu       sync.Mutex
	seen     map[string]bool
	variants []string
}

func (c *credentials) add(value string) {
	if value == "" {
		return
	}
	quoted := jsonx.Quote(value)
	form := dial.URLSearchParams{{"", value}}.Encode()
	for _, v := range []string{value, quoted[1 : len(quoted)-1], componentEscapes.Replace(url.QueryEscape(value)), string(form.BytesBody[1:])} {
		if !c.seen[v] {
			c.seen[v] = true
			c.variants = append(c.variants, v)
		}
	}
}

func (c *credentials) collect(raw string, init httpx.FetchInit) error {
	u, err := executionBase.Resolve(raw)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, v := range []string{u.Username(), u.Password()} {
		c.add(v)
		c.add(decodeForm(v))
	}
	for part := range strings.SplitSeq(strings.TrimPrefix(u.Search(), "?"), "&") {
		name, v, _ := strings.Cut(strings.TrimPrefix(part, "?"), "=")
		if v != "" && isCredentialQueryParam(decodeForm(name)) {
			c.add(decodeForm(v))
			c.add(v)
		}
	}
	headers := httpx.NewHeaders(init.Headers)
	for _, key := range credentialHeaders {
		v, ok := headers.Get(key)
		if !ok {
			continue
		}
		c.add(v)
		if key == "authorization" {
			if i := strings.IndexFunc(v, jsonx.IsSpace); i > 0 {
				c.add(strings.TrimLeftFunc(v[i:], jsonx.IsSpace))
			}
		}
	}
	var body string
	switch b := init.Body.(type) {
	case httpx.TextBody:
		body = string(b)
	case httpx.BytesBody:
		body = string(b)
	case httpx.FormBody:
		body = string(b.BytesBody)
	default:
		return nil
	}
	media, ok := headers.Get("content-type")
	if !ok {
		if form, ok := init.Body.(httpx.FormBody); ok {
			media = form.ContentType
		}
	}
	switch {
	case strings.HasPrefix(media, "application/json") && strings.Contains(body, "\"refresh_token\""):
		parsed, err := zodx.ParseJSON(body)
		if err != nil {
			return err
		}
		if o, ok := parsed.(*jsonx.Object); ok {
			c.add(field(o, "refresh_token"))
		}
	case strings.HasPrefix(media, "application/x-www-form-urlencoded"):
		for part := range strings.SplitSeq(strings.TrimPrefix(body, "?"), "&") {
			name, v, _ := strings.Cut(part, "=")
			if decodeForm(name) == "refresh_token" {
				c.add(decodeForm(v))
				break
			}
		}
	}
	return nil
}

func (c *credentials) redactor() func(string) string {
	c.mu.Lock()
	variants := slices.Clone(c.variants)
	c.mu.Unlock()
	if len(variants) == 0 {
		return nil
	}
	slices.SortStableFunc(variants, func(a, b string) int { return cmp.Compare(jsonx.UTF16Len(b), jsonx.UTF16Len(a)) })
	return func(s string) string {
		for _, v := range variants {
			s = strings.ReplaceAll(s, v, "[REDACTED]")
		}
		return s
	}
}

func (c *credentials) response(res *httpx.Response) (*httpx.Response, error) {
	if res.Status >= 200 && res.Status < 300 {
		return res, nil
	}
	redact := c.redactor()
	if redact == nil {
		return res, nil
	}
	headers := new(httpx.Headers)
	for _, line := range res.Headers.Lines() {
		headers.Append(line.Name, redact(line.Value))
	}
	out := &httpx.Response{Status: res.Status, StatusText: res.StatusText, Headers: headers}
	if res.Body != nil {
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil {
			return nil, err
		}
		decoded, _ := unicode.UTF8.NewDecoder().Bytes(data)
		body := strings.TrimPrefix(string(decoded), "\ufeff")
		if value, err := zodx.ParseJSON(body); err == nil {
			body = common.JSONText(value)
		}
		out.Body = io.NopCloser(strings.NewReader(redact(body)))
		if !headers.Has("content-type") {
			headers.Set("content-type", "text/plain;charset=UTF-8")
		}
	}
	return out, nil
}

// Errors with immutable messages keep their type and cause available to callers.
type redactedError struct {
	original error
	message  string
}

func (e *redactedError) Error() string        { return e.message }
func (e *redactedError) Unwrap() error        { return errors.Unwrap(e.original) }
func (e *redactedError) Is(target error) bool { return errors.Is(e.original, target) }
func (e *redactedError) As(target any) bool   { return errors.As(e.original, target) }
func (e *redactedError) ErrorName() string {
	if named, ok := e.original.(interface{ ErrorName() string }); ok {
		return named.ErrorName()
	}
	return "Error"
}

func redactError(err error, redact func(string) string) error {
	message := redact(err.Error())
	if message == err.Error() {
		return err
	}
	switch e := err.(type) {
	case *httpx.TransportError:
		e.Message = message
	case *jsonx.TypeError:
		e.Message = message
	case *jsonx.SyntaxError:
		e.Message = message
	case *dial.InvalidProxyConfigurationError:
		e.Message = message
	default:
		return &redactedError{err, message}
	}
	return err
}

func withRedactedCredentialEcho(fetch httpx.Fetcher, discover func(httpx.Fetcher) ([]shared.Model, error)) ([]shared.Model, error) {
	c := credentials{seen: map[string]bool{}}
	models, err := discover(func(ctx context.Context, raw string, init httpx.FetchInit) (*httpx.Response, error) {
		if err := c.collect(raw, init); err != nil {
			if init.Stream != nil {
				init.Stream.Close()
			}
			return nil, err
		}
		res, err := fetch(ctx, raw, init)
		if err != nil {
			return nil, err
		}
		return c.response(res)
	})
	if err != nil {
		if redact := c.redactor(); redact != nil {
			if unavailable, ok := err.(*core.ModelsUnavailableError); ok && unavailable.Cause != nil {
				unavailable.Cause = redactError(unavailable.Cause, redact)
			}
			err = redactError(err, redact)
		}
	}
	return models, err
}
