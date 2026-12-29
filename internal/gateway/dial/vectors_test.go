package dial

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/bodysource"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func TestVectors(t *testing.T) {
	setupPlatform()
	data, err := os.ReadFile("testdata/vectors/runTwoPassDial.json")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := jsonx.Parse(string(data))
	if err != nil {
		t.Fatal(err)
	}
	catalogue := object(raw.(*jsonx.Array).At(0), "errors")
	testvec.RunWith(t, testvec.Options{Parallel: true}, testvec.Handlers{
		"entryMatchesColo": func(c *testvec.Case) {
			c.Check(EntryMatchesColo(fallbackList(jsonx.NewArray(c.Arg(0)))[0], optionalString(c.Arg(1))), nil)
		},
		"resolveFallbackPlan": func(c *testvec.Case) {
			plan := ResolveFallbackPlan(fallbackList(testvec.Arg[*jsonx.Array](c, 0)), optionalString(c.Arg(1)))
			c.Check(obj("list", plan.List, "hasDirectFetch", plan.HasDirectFetch), nil)
		},
		"InvalidProxyConfigurationError": func(c *testvec.Case) {
			err := NewInvalidProxyConfigurationError(testvec.Arg[string](c, 0), readError(c.Arg(1)))
			result := errorValue(err)
			result.Set("hasCause", errors.Unwrap(err) != nil)
			result.Set("failoverEligible", httpx.IsFailoverTransportError(err))
			check(c, "result", result)
		},
		"runUpstreamTransport":    transportVector,
		"runTwoPassDial":          func(c *testvec.Case) { twoPassVector(c, catalogue) },
		"createReplayableRequest": replayVector,
		"createFetcher":           func(c *testvec.Case) { fetcherVector(c, catalogue) },
		"createWebSocketDialer":   func(c *testvec.Case) { webSocketVector(c, catalogue) },
		"loadProxyCatalog":        catalogVector,
		"perRequest":              perRequestVector,
	})
}

func obj(kv ...any) *jsonx.Object {
	o := jsonx.NewObject()
	for i := 0; i < len(kv); i += 2 {
		o.Set(kv[i].(string), kv[i+1])
	}
	return o
}
func object(v any, k string) *jsonx.Object         { o, _ := v.(*jsonx.Object).Object(k); return o }
func array(o *jsonx.Object, k string) *jsonx.Array { a, _ := o.Array(k); return a }
func str(o *jsonx.Object, k string) string         { s, _ := o.String(k); return s }
func flag(o *jsonx.Object, k string) bool          { b, _ := o.Bool(k); return b }
func integer(o *jsonx.Object, k string) int64      { n, _ := jsonx.ReadSafeInteger(o.Field(k)); return n }
func optionalString(v any) *string {
	s, ok := v.(string)
	if !ok {
		return nil
	}
	return &s
}
func stringsOf(a *jsonx.Array) []string {
	if a == nil {
		return nil
	}
	values := make([]string, a.Len())
	for i, v := range a.All() {
		values[i] = v.(string)
	}
	return values
}
func fallbackList(a *jsonx.Array) []shared.ProxyFallbackEntry {
	var list []shared.ProxyFallbackEntry
	for _, v := range a.All() {
		if id, ok := v.(string); ok {
			list = append(list, shared.ProxyFallbackEntry{ID: id})
			continue
		}
		o := v.(*jsonx.Object)
		list = append(list, shared.ProxyFallbackEntry{ID: str(o, "id"), Colos: stringsOf(array(o, "colos"))})
	}
	return list
}

// The events use raw marker objects, including $stream: true and $thrown.
func check(c *testvec.Case, key string, value any) {
	c.Helper()
	if diff := testvec.Diff(c.Raw.Field(key), testvec.AnyOrder(value)); diff != "" {
		c.Errorf("%s: %s", key, diff)
	}
}

func outcome(c *testvec.Case, result any, err error) {
	c.Helper()
	if err != nil {
		check(c, "error", errorValue(err))
	} else {
		check(c, "result", result)
	}
}

type thrown string

func (e thrown) Error() string { return string(e) }

func readError(raw any) error {
	o, ok := raw.(*jsonx.Object)
	if !ok {
		return nil
	}
	message := str(o, "message")
	cause := readError(o.Field("cause"))
	switch name := str(o, "name"); name {
	case "ProxyDialError":
		return &proxy.DialError{Stage: proxy.Stage(str(o, "stage")), Message: message, Cause: cause}
	case "HttpTransportError":
		return &httpx.TransportError{Message: message, Cause: cause}
	case "HttpBodySourceError":
		return &bodysource.Error{Message: message, Cause: cause}
	case "WebSocketUpgradeRejectedError":
		return &httpx.UpgradeRejectedError{Status: int(integer(o, "status")), StatusText: str(o, "statusText"), Headers: readLines(array(o, "headers")), Body: decode(str(object(o, "body"), "$bytes"))}
	case "AggregateError":
		agg := &httpx.AggregateError{Message: message, Cause: cause}
		for _, e := range array(o, "errors").All() {
			agg.Errors = append(agg.Errors, readError(e))
		}
		return agg
	case "TypeError":
		return &httpx.FetchError{Message: message, Cause: cause}
	case "AbortError":
		return &httpx.AbortError{Name: name, Message: message}
	case "Error":
		return errors.New(message)
	case "":
		return thrown(str(o, "$thrown"))
	default:
		panic(name)
	}
}

func errorValue(err error) *jsonx.Object {
	if e, ok := err.(thrown); ok {
		return obj("$thrown", string(e))
	}
	o := obj("name", testvec.ErrorName(err), "message", err.Error())
	if cause := errors.Unwrap(err); cause != nil {
		o.Set("cause", errorValue(cause))
	}
	switch e := err.(type) {
	case *proxy.DialError:
		o.Set("stage", e.Stage)
	case *httpx.AggregateError:
		var members []any
		for _, member := range e.Errors {
			members = append(members, errorValue(member))
		}
		o.Set("errors", members)
	case *httpx.UpgradeRejectedError:
		o.Set("status", e.Status)
		o.Set("statusText", e.StatusText)
		o.Set("headers", lineValues(e.Headers))
		o.Set("body", bytesValue(e.Body))
	case *jsonx.TypeError:
		if e.Message == "Invalid URL" {
			o.Set("code", "ERR_INVALID_URL")
		}
	}
	return o
}

func transportVector(c *testvec.Case) {
	args := array(c.Raw, "args")
	run := args.At(0).(*jsonx.Object)
	ctx, cancel := context.WithCancel(c.Context())
	defer cancel()
	if flag(args.At(1).(*jsonx.Object), "aborted") {
		cancel()
	}
	original := readError(run.Field("value"))
	result, err := RunUpstreamTransport(ctx, func() (any, error) { return run.Field("return"), original })
	outcome(c, result, err)
	if err != nil {
		check(c, "sameIdentity", err == original)
		source, ok := err.(*bodysource.Error)
		check(c, "isBodySource", ok && source == httpx.FindBodySourceError(original))
		check(c, "failoverEligible", httpx.IsFailoverTransportError(err))
	}
}

func decode(s string) []byte {
	data, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return data
}
func bytesValue(data []byte) *jsonx.Object {
	return obj("$bytes", base64.StdEncoding.EncodeToString(data))
}

type refusedSocket struct{ platform.SocketDial }

func (refusedSocket) Connect(_ context.Context, host string, port int, _ bool) (platform.DialedSocket, error) {
	return nil, fmt.Errorf("refused %s:%d", host, port)
}

func response(status int, body string) *httpx.Response {
	return &httpx.Response{Status: status, Body: io.NopCloser(strings.NewReader(body))}
}
func responseValue(c *testvec.Case, r *httpx.Response) any {
	if r == nil {
		return nil
	}
	defer r.Body.Close()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		c.Fatal(err)
	}
	return obj("status", r.Status, "body", string(body))
}

func setupPlatform() {
	platform.InitFetch(func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
		return response(200, "native"), nil
	}, platform.FetchOptions{})
	platform.InitSocketDial(refusedSocket{})
}
