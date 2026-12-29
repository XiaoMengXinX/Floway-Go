package dial

import (
	"context"
	"errors"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/bodysource"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy"
	proxycfg "github.com/XiaoMengXinX/Floway-Go/internal/proxy/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

type FetcherConfig struct {
	FallbackConfig
	DirectFetch     httpx.Fetcher
	DirectConnect   func(context.Context, proxy.RequestTarget, *httpx.Request, proxy.Options) (*httpx.Response, error)
	Proxied         func(context.Context, proxycfg.Config, proxy.RequestTarget, *httpx.Request, proxy.Options) (*httpx.Response, error)
	ContentDecoders func() httpx.ContentDecoders
}

func NewFetcher(cfg FetcherConfig) httpx.Fetcher {
	plan := ResolveFallbackPlan(cfg.FallbackList, cfg.RuntimeLocation)
	needsDial := slices.ContainsFunc(plan.List, func(id string) bool { return id != shared.DirectFetchID })
	prepareFirst := needsDial && slices.Contains(plan.List[:len(plan.List)-1], shared.DirectFetchID)
	return func(ctx context.Context, rawURL string, init httpx.FetchInit) (*httpx.Response, error) {
		if needsDial && init.Stream != nil {
			return nil, errors.New("streaming request bodies are not replayable through direct-connect or proxy transports")
		}
		owner := NewReplayableRequest(ctx, rawURL, &RequestInit{Method: init.Method, Headers: init.Headers, Body: init.Body, Redirect: init.Redirect})
		stream := init.Stream
		if prepareFirst {
			if _, err := owner.Prepared(); err != nil {
				return nil, err
			}
		}
		run := func(entry ProxyEntry, socket platform.SocketDial) (*httpx.Response, error) {
			prepared, err := owner.Prepared()
			if err != nil {
				return nil, err
			}
			return RunUpstreamTransport(ctx, func() (*httpx.Response, error) {
				options := proxy.Options{SocketDial: socket, DialTimeoutMS: entry.DialTimeoutMS}
				if cfg.ContentDecoders != nil {
					options.ContentDecoders = cfg.ContentDecoders()
				}
				if entry.Config == nil {
					return cfg.DirectConnect(ctx, prepared.Target, &prepared.Request, options)
				}
				return cfg.Proxied(ctx, entry.Config, prepared.Target, &prepared.Request, options)
			})
		}
		return RunTwoPassDial(ctx, cfg.FallbackConfig, plan, Handlers[*httpx.Response]{
			DirectFetch: func() (*httpx.Response, error) {
				return RunUpstreamTransport(ctx, func() (*httpx.Response, error) {
					current := owner.FetchInit()
					var body bodysource.Replayable
					if current.Body != nil {
						body = current.Body.(bodysource.Replayable)
					}
					return cfg.DirectFetch(owner.Context(), rawURL, httpx.FetchInit{
						Method: current.Method, Headers: current.Headers.([]httpx.HeaderLine), Body: body, Stream: stream, Redirect: current.Redirect,
					})
				})
			},
			DirectConnect: func(socket platform.SocketDial) (*httpx.Response, error) { return run(ProxyEntry{}, socket) },
			Proxied:       run,
		})
	}
}

type WebSocketInit struct {
	Headers      []httpx.HeaderLine
	Subprotocols []string
}

type WebSocketDialer func(context.Context, string, WebSocketInit) (httpx.WebSocketConn, error)

type WebSocketConfig struct {
	FallbackConfig
	DirectFetch   httpx.UpgradeFetcher
	DirectConnect func(context.Context, proxy.RequestTarget, *proxy.WebSocketRequest, proxy.Options) (httpx.WebSocketConn, error)
	Proxied       func(context.Context, proxycfg.Config, proxy.RequestTarget, *proxy.WebSocketRequest, proxy.Options) (httpx.WebSocketConn, error)
}

func parseWebSocketURL(rawURL string) (target proxy.RequestTarget, path, httpURL string, err error) {
	u, err := weburl.Parse(rawURL)
	if err != nil {
		return target, "", "", err
	}
	scheme := "http"
	switch u.Protocol() {
	case "wss:", "https:":
		scheme = "https"
	case "ws:", "http:":
	default:
		return target, "", "", errors.New("Unsupported WebSocket dial URL protocol: " + u.Protocol())
	}
	target = targetFor(u, scheme == "https")
	target.ALPN = []string{"http/1.1"}
	path = u.Pathname() + u.Search()
	return target, path, scheme + "://" + u.Host() + path, nil
}

func NewWebSocketDialer(cfg WebSocketConfig) WebSocketDialer {
	plan := ResolveFallbackPlan(cfg.FallbackList, cfg.RuntimeLocation)
	return func(ctx context.Context, rawURL string, init WebSocketInit) (httpx.WebSocketConn, error) {
		target, path, httpURL, err := parseWebSocketURL(rawURL)
		if err != nil {
			return nil, err
		}
		request := &proxy.WebSocketRequest{Path: path, Headers: init.Headers, Subprotocols: init.Subprotocols}
		if request.Headers == nil {
			request.Headers = []httpx.HeaderLine{}
		}
		direct := func(socket platform.SocketDial) (httpx.WebSocketConn, error) {
			return RunUpstreamTransport(ctx, func() (httpx.WebSocketConn, error) {
				return cfg.DirectConnect(ctx, target, request, proxy.Options{SocketDial: socket})
			})
		}
		return RunTwoPassDial(ctx, cfg.FallbackConfig, plan, Handlers[httpx.WebSocketConn]{
			DirectFetch: func() (httpx.WebSocketConn, error) {
				if cfg.DirectFetch == nil {
					return direct(cfg.SocketDial())
				}
				return RunUpstreamTransport(ctx, func() (httpx.WebSocketConn, error) {
					return httpx.ConnectWebSocketViaFetch(ctx, cfg.DirectFetch, httpURL, request.Headers, request.Subprotocols)
				})
			},
			DirectConnect: direct,
			Proxied: func(entry ProxyEntry, socket platform.SocketDial) (httpx.WebSocketConn, error) {
				return RunUpstreamTransport(ctx, func() (httpx.WebSocketConn, error) {
					return cfg.Proxied(ctx, entry.Config, target, request, proxy.Options{SocketDial: socket, DialTimeoutMS: entry.DialTimeoutMS})
				})
			},
		})
	}
}
