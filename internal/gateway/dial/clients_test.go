package dial

import (
	"context"
	"io"
	"reflect"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy"
	proxycfg "github.com/XiaoMengXinX/Floway-Go/internal/proxy/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func nativeInit(c *testvec.Case, o *jsonx.Object) httpx.FetchInit {
	raw := readInit(o)
	headers, _ := raw.Headers.([]httpx.HeaderLine)
	init := httpx.FetchInit{Method: raw.Method, Headers: headers, Redirect: raw.Redirect}
	switch b := raw.Body.(type) {
	case nil:
	case string:
		init.Body = httpx.TextBody(b)
	case io.ReadCloser:
		init.Stream = b
	case FormData:
		form, err := b.Encode(c.Context())
		if err != nil {
			c.Fatal(err)
		}
		init.Body = form
	default:
		c.Fatalf("unknown native body %T", b)
	}
	return init
}

func fetcherVector(c *testvec.Case, catalogue *jsonx.Object) {
	args := object(c.Raw, "args")
	rawInit := object(args, "init")
	initial := nativeInit(c, rawInit)
	var timeout *int64
	if ms, ok := jsonx.ReadSafeInteger(args.Field("dialTimeoutMs")); ok {
		timeout = &ms
	}
	m := &mockRepo{}
	upstream := "u"
	cfg := FetcherConfig{FallbackConfig: FallbackConfig{
		Backoffs: m, UpstreamID: &upstream, FallbackList: fallbackList(array(args, "fallbackList")),
		Catalog:    NewProxyCatalog(map[string]ProxyEntry{"a": mockEntry("a", timeout)}),
		SocketDial: platform.GetSocketDial,
	}}
	if flag(args, "hasDecoders") {
		cfg.ContentDecoders = func() httpx.ContentDecoders { return httpx.ContentDecoders{{Coding: "demo"}} }
	}
	ctx := context.Background()
	if rawInit.Has("signal") {
		ctx = c.Context()
	}
	result := func(id string) (*httpx.Response, error) {
		key := str(object(args, "outcomes"), id)
		if key == "ok" {
			return response(200, "ok"), nil
		}
		return nil, readError(catalogue.Field(key))
	}
	cfg.DirectFetch = func(signal context.Context, url string, init httpx.FetchInit) (*httpx.Response, error) {
		if signal != ctx {
			c.Error("direct fetch signal changed")
		}
		same := reflect.DeepEqual(initial, init)
		encoded := messageValue(init.Method, init.Headers, init.Body)
		if init.Headers == nil {
			encoded.Delete("headers")
		}
		if init.Stream != nil {
			encoded.Set("body", obj("$stream", true))
		} else if init.Body == nil && !same {
			encoded.Set("body", nil)
		}
		m.events = append(m.events, obj("runDirectFetch", obj("url", url, "init", encoded, "sameInit", same)))
		return result("direct_fetch")
	}
	run := func(signal context.Context, id string, t proxy.RequestTarget, r *httpx.Request, opts proxy.Options) (*httpx.Response, error) {
		if signal != ctx || opts.SocketDial == nil {
			c.Error("missing socket or changed signal")
		}
		options := obj("signal", nil, "contentDecoders", nil)
		if signal.Done() != nil {
			options.Set("signal", "$signal")
		}
		keys := []string{"contentDecoders"}
		if opts.ContentDecoders != nil {
			options.Set("contentDecoders", "$decoders")
		}
		if opts.DialTimeoutMS != nil {
			options.Set("dialTimeoutMs", *opts.DialTimeoutMS)
			keys = append(keys, "dialTimeoutMs")
		}
		options.Set("keys", append(keys, "signal", "socketDial"))
		event := preparedValue(t, r)
		event.Set("options", options)
		name := "runDirectConnect"
		if id != "direct_connect" {
			name = "runProxied"
			event.Set("proxy", id)
		}
		m.events = append(m.events, obj(name, event))
		return result(id)
	}
	cfg.DirectConnect = func(ctx context.Context, t proxy.RequestTarget, r *httpx.Request, opts proxy.Options) (*httpx.Response, error) {
		return run(ctx, "direct_connect", t, r, opts)
	}
	cfg.Proxied = func(ctx context.Context, p proxycfg.Config, t proxy.RequestTarget, r *httpx.Request, opts proxy.Options) (*httpx.Response, error) {
		return run(ctx, p.Address().Name, t, r, opts)
	}
	resp, err := NewFetcher(cfg)(ctx, str(args, "url"), initial)
	check(c, "events", m.events)
	outcome(c, responseValue(c, resp), err)
}

type fakeConn struct{ httpx.WebSocketConn }

func webSocketVector(c *testvec.Case, catalogue *jsonx.Object) {
	args := object(c.Raw, "args")
	raw := object(args, "init")
	init := WebSocketInit{Headers: readLines(array(raw, "headers")), Subprotocols: stringsOf(array(raw, "subprotocols"))}
	var events []any
	timeout := int64(700)
	cfg := WebSocketConfig{FallbackConfig: FallbackConfig{
		FallbackList: fallbackList(array(args, "fallbackList")),
		Catalog:      NewProxyCatalog(map[string]ProxyEntry{"a": mockEntry("a", &timeout)}),
		SocketDial:   platform.GetSocketDial,
	}}
	conn := &fakeConn{}
	ctx := c.Context()
	run := func(signal context.Context, id string, t proxy.RequestTarget, r *proxy.WebSocketRequest, opts proxy.Options) (httpx.WebSocketConn, error) {
		if signal != ctx || opts.SocketDial == nil {
			c.Error("missing socket or changed signal")
		}
		request := obj("path", r.Path, "headers", lineValues(r.Headers))
		if r.Subprotocols != nil {
			request.Set("subprotocols", r.Subprotocols)
		}
		event := obj("target", targetValue(t), "request", request)
		name := "runDirectConnect"
		if id != "" {
			name = "runProxied"
			event.Set("proxy", id)
		}
		if opts.DialTimeoutMS != nil {
			event.Set("dialTimeoutMs", opts.DialTimeoutMS)
		}
		events = append(events, obj(name, event))
		if key := str(args, "outcome"); key != "ok" {
			return nil, readError(catalogue.Field(key))
		}
		return conn, nil
	}
	cfg.DirectConnect = func(ctx context.Context, t proxy.RequestTarget, r *proxy.WebSocketRequest, opts proxy.Options) (httpx.WebSocketConn, error) {
		return run(ctx, "", t, r, opts)
	}
	cfg.Proxied = func(ctx context.Context, p proxycfg.Config, t proxy.RequestTarget, r *proxy.WebSocketRequest, opts proxy.Options) (httpx.WebSocketConn, error) {
		return run(ctx, p.Address().Name, t, r, opts)
	}
	if flag(args, "nativeFetch") {
		cfg.DirectFetch = func(signal context.Context, url string, init httpx.FetchInit) (*httpx.UpgradeResponse, error) {
			if signal != ctx {
				c.Error("changed signal")
			}
			value := messageValue(init.Method, init.Headers, init.Body)
			if signal.Done() != nil {
				value.Set("signal", "$signal")
			}
			events = append(events, obj("runDirectFetch", obj("url", url, "init", value)))
			resp := response(403, "no")
			resp.Headers = httpx.NewHeaders([]httpx.HeaderLine{{Name: "content-type", Value: "text/plain;charset=UTF-8"}})
			return &httpx.UpgradeResponse{Response: resp}, nil
		}
	}
	got, err := NewWebSocketDialer(cfg)(ctx, str(args, "url"), init)
	check(c, "events", events)
	if err == nil && got != conn {
		c.Error("connection identity lost")
	}
	outcome(c, "connection", err)
}
