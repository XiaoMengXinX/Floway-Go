package dial

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type InvalidProxyConfigurationError struct {
	Message string
	Cause   error
}

func NewInvalidProxyConfigurationError(message string, cause error) *InvalidProxyConfigurationError {
	return &InvalidProxyConfigurationError{Message: message, Cause: cause}
}

func (e *InvalidProxyConfigurationError) Error() string     { return e.Message }
func (e *InvalidProxyConfigurationError) ErrorName() string { return "InvalidProxyConfigurationError" }
func (e *InvalidProxyConfigurationError) Unwrap() error     { return e.Cause }

// Stores selects the two stores used by dial. A nil *Stores in the per-request
// and detached constructors selects the process-wide repo.
type Stores struct {
	Proxies  ProxyStore
	Backoffs BackoffStore
}

func (s *Stores) resolve() (*Stores, error) {
	if s != nil {
		return s, nil
	}
	r, err := repo.Get()
	if err != nil {
		return nil, err
	}
	return &Stores{Proxies: r.Proxies, Backoffs: r.ProxyBackoffs}, nil
}

func platformFetcher(cfg FallbackConfig) httpx.Fetcher {
	return NewFetcher(FetcherConfig{
		FallbackConfig: cfg, DirectFetch: platform.Fetcher(),
		DirectConnect: proxy.RunDirectRequest, Proxied: proxy.RunRequest,
		ContentDecoders: platform.ContentDecoders,
	})
}

func platformWebSocket(cfg FallbackConfig) WebSocketDialer {
	return NewWebSocketDialer(WebSocketConfig{
		FallbackConfig: cfg, DirectFetch: platform.WebSocketFetch(),
		DirectConnect: proxy.ConnectWebSocketDirect, Proxied: proxy.ConnectWebSocket,
	})
}

func proxyIDs(list []shared.ProxyFallbackEntry, location *string, all bool) []string {
	var ids []string
	seen := make(map[string]bool)
	for _, entry := range list {
		if isProxy(entry.ID) && !seen[entry.ID] && (all || EntryMatchesColo(entry, location)) {
			seen[entry.ID] = true
			ids = append(ids, entry.ID)
		}
	}
	return ids
}

func malformedProxy(upstream, id string, err error) string {
	return fmt.Sprintf("upstream %s references malformed proxy %s: %s", upstream, id, err)
}

type FetcherResolver func(upstreamID string) (httpx.Fetcher, error)

func NewPerRequestFetcher(ctx context.Context, location *string, upstreams []*shared.UpstreamSnapshot, stores *Stores) (FetcherResolver, error) {
	return newFetcherResolver(ctx, location, upstreams, stores, false)
}

func NewValidatedPerRequestFetcher(ctx context.Context, location *string, upstreams []*shared.UpstreamSnapshot, stores *Stores) (FetcherResolver, error) {
	return newFetcherResolver(ctx, location, upstreams, stores, true)
}

func newFetcherResolver(ctx context.Context, location *string, upstreams []*shared.UpstreamSnapshot, stores *Stores, eager bool) (FetcherResolver, error) {
	stores, err := stores.resolve()
	if err != nil {
		return nil, err
	}
	type target struct {
		list []shared.ProxyFallbackEntry
		ids  []string
	}
	targets := make(map[string]target, len(upstreams))
	for _, u := range upstreams {
		targets[u.ID] = target{u.ProxyFallbackList, proxyIDs(u.ProxyFallbackList, location, eager)}
	}
	var referenced []string
	for _, t := range targets {
		referenced = append(referenced, t.ids...)
	}
	catalog, err := LoadProxyCatalog(ctx, stores.Proxies, referenced)
	if err != nil {
		return nil, err
	}
	return func(upstreamID string) (httpx.Fetcher, error) {
		t, ok := targets[upstreamID]
		if !ok {
			return nil, errors.New("unknown upstream id requested from per-request fetcher: " + upstreamID)
		}
		for _, id := range t.ids {
			if cause := catalog.ParseError(id); cause != nil {
				message := malformedProxy(upstreamID, id, cause)
				if eager {
					return nil, NewInvalidProxyConfigurationError(message, cause)
				}
				return func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
					return nil, errors.New(message)
				}, nil
			}
		}
		if eager {
			for _, id := range t.ids {
				if _, ok := catalog.Lookup(id); !ok {
					return nil, NewInvalidProxyConfigurationError(unknownProxy(id), nil)
				}
			}
		}
		return platformFetcher(FallbackConfig{
			Backoffs: stores.Backoffs, UpstreamID: &upstreamID, FallbackList: t.list,
			RuntimeLocation: location, Catalog: catalog, SocketDial: platform.GetSocketDial,
		}), nil
	}, nil
}

// NewDetachedFetcher validates an unsaved list and dials without backoff state.
func NewDetachedFetcher(ctx context.Context, rawList []shared.ProxyFallbackEntry, location *string, stores *Stores) (httpx.Fetcher, error) {
	stores, err := stores.resolve()
	if err != nil {
		return nil, err
	}
	list := shared.NormalizeProxyFallbackList(rawList)
	ids := proxyIDs(list, location, true)
	catalog, err := LoadProxyCatalog(ctx, stores.Proxies, ids)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if cause := catalog.ParseError(id); cause != nil {
			return nil, NewInvalidProxyConfigurationError(fmt.Sprintf("malformed proxy %s: %s", id, cause), cause)
		}
		if _, ok := catalog.Lookup(id); !ok {
			return nil, NewInvalidProxyConfigurationError(unknownProxy(id), nil)
		}
	}
	return platformFetcher(FallbackConfig{FallbackList: list, RuntimeLocation: location, Catalog: catalog, SocketDial: platform.GetSocketDial}), nil
}

// OnDemandDialFactory caches HTTP and WebSocket clients separately by upstream ID.
type OnDemandDialFactory struct {
	SharedProxyCatalog *SharedProxyCatalog
	location           *string
	backoffs           BackoffStore
	mu                 sync.Mutex
	fetchers           map[string]httpx.Fetcher
	dialers            map[string]WebSocketDialer
}

func NewOnDemandDialFactory(stores Stores, location *string, catalog *SharedProxyCatalog) *OnDemandDialFactory {
	if catalog == nil {
		catalog = NewSharedProxyCatalog(stores.Proxies)
	}
	return &OnDemandDialFactory{
		SharedProxyCatalog: catalog, location: location, backoffs: stores.Backoffs,
		fetchers: make(map[string]httpx.Fetcher), dialers: make(map[string]WebSocketDialer),
	}
}

func (f *OnDemandDialFactory) Fetcher(u *shared.UpstreamSnapshot) httpx.Fetcher {
	return cachedClient(f, u, f.fetchers, platformFetcher)
}

func (f *OnDemandDialFactory) WebSocketDialer(u *shared.UpstreamSnapshot) WebSocketDialer {
	return cachedClient(f, u, f.dialers, platformWebSocket)
}

func cachedClient[I, T any, F ~func(context.Context, string, I) (T, error)](f *OnDemandDialFactory, u *shared.UpstreamSnapshot, clients map[string]F, build func(FallbackConfig) F) F {
	f.mu.Lock()
	defer f.mu.Unlock()
	if client, ok := clients[u.ID]; ok {
		return client
	}
	cfg := FallbackConfig{
		Backoffs: f.backoffs, UpstreamID: &u.ID, FallbackList: u.ProxyFallbackList,
		RuntimeLocation: f.location, SocketDial: platform.GetSocketDial,
	}
	ids := proxyIDs(cfg.FallbackList, f.location, false)
	if len(ids) == 0 {
		client := build(cfg)
		clients[u.ID] = client
		return client
	}
	var initialized lazy[F]
	initialize := func(ctx context.Context) (F, error) {
		catalog, err := f.SharedProxyCatalog.EnsureProxies(ctx, ids)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			if cause := catalog.ParseError(id); cause != nil {
				message := malformedProxy(u.ID, id, cause)
				return func(context.Context, string, I) (T, error) {
					var zero T
					return zero, errors.New(message)
				}, nil
			}
		}
		cfg.Catalog = catalog
		return build(cfg), nil
	}
	client := func(ctx context.Context, url string, init I) (T, error) {
		ready, err := initialized.get(ctx, initialize)
		if err != nil {
			var zero T
			return zero, err
		}
		return ready(ctx, url, init)
	}
	clients[u.ID] = client
	return client
}
