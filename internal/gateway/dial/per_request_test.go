package dial

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy/proxytest"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func proxyRows(a *jsonx.Array) []*repo.Proxy {
	var rows []*repo.Proxy
	for _, v := range a.All() {
		raw := v.(*jsonx.Object)
		row := &repo.Proxy{ID: str(raw, "id"), URL: str(raw, "url")}
		if n, ok := raw.Number("dialTimeoutSeconds"); ok {
			seconds := n.Float64()
			row.DialTimeoutSeconds = &seconds
		}
		rows = append(rows, row)
	}
	return rows
}

func catalogValues(catalog *ProxyCatalog, rows []*repo.Proxy) (*jsonx.Object, *jsonx.Object) {
	var entries, failures [][2]any
	for _, row := range rows {
		if entry, ok := catalog.Lookup(row.ID); ok {
			value := obj("config", proxytest.Object(entry.Config), "dialTimeoutMs", entry.DialTimeoutMS)
			entries = append(entries, [2]any{row.ID, value})
		}
		if err := catalog.ParseError(row.ID); err != nil {
			failures = append(failures, [2]any{row.ID, errorValue(err)})
		}
	}
	return obj("$map", entries), obj("$map", failures)
}

func catalogVector(c *testvec.Case) {
	args := array(c.Raw, "args")
	m := &mockRepo{rows: proxyRows(args.At(0).(*jsonx.Array))}
	ids := stringsOf(array(args.At(1).(*jsonx.Object), "$set"))
	catalog, err := LoadProxyCatalog(c.Context(), m, ids)
	if err != nil {
		c.Fatal(err)
	}
	entries, failures := catalogValues(catalog, m.rows)
	check(c, "events", m.events)
	check(c, "result", obj("proxyById", entries, "parseErrors", failures))
}

func perRequestVector(c *testvec.Case) {
	args := object(c.Raw, "args")
	m := &mockRepo{mode: "perRequest", rows: proxyRows(array(c.Raw, "proxies")), failFirst: flag(args, "proxiesListFailsFirst")}
	stores := &Stores{Proxies: m, Backoffs: m}
	location := optionalString(args.Field("runtimeLocation"))
	defer func() { check(c, "events", m.events) }()
	ctx := c.Context()
	var fetch httpx.Fetcher
	var err error
	switch symbol := str(c.Raw, "symbol"); symbol {
	case "createDetachedFetcher":
		fetch, err = NewDetachedFetcher(ctx, fallbackList(array(args, "rawList")), location, stores)
	case "createPerRequestFetcher", "createValidatedPerRequestFetcher":
		var targets []*shared.UpstreamSnapshot
		for _, v := range array(args, "upstreams").All() {
			o := v.(*jsonx.Object)
			targets = append(targets, &shared.UpstreamSnapshot{ID: str(o, "id"), ProxyFallbackList: fallbackList(array(o, "proxyFallbackList"))})
		}
		factory := NewPerRequestFetcher
		if symbol == "createValidatedPerRequestFetcher" {
			factory = NewValidatedPerRequestFetcher
		}
		resolve, buildErr := factory(ctx, location, targets, stores)
		if buildErr != nil {
			c.Fatal(buildErr)
		}
		id := "u"
		if str(args, "step") == `resolve "ghost"` {
			id = "ghost"
		}
		fetch, err = resolve(id)
	case "createOnDemandDialFactory":
		result, err := onDemandScenario(c, NewOnDemandDialFactory(*stores, location, nil), m)
		outcome(c, result, err)
		return
	default:
		c.Fatal(symbol)
	}
	if err != nil || str(args, "step") == "build and resolve" {
		if err == nil && fetch == nil {
			c.Fatal("nil fetcher")
		}
		outcome(c, "resolved", err)
		return
	}
	req := array(args, "request")
	resp, err := fetch(ctx, req.At(0).(string), nativeInit(c, req.At(1).(*jsonx.Object)))
	outcome(c, responseValue(c, resp), err)
}

func upstream(id string, ids ...string) *shared.UpstreamSnapshot {
	u := &shared.UpstreamSnapshot{ID: id}
	for _, proxyID := range ids {
		u.ProxyFallbackList = append(u.ProxyFallbackList, shared.ProxyFallbackEntry{ID: proxyID})
	}
	return u
}

func onDemandScenario(c *testvec.Case, f *OnDemandDialFactory, m *mockRepo) (any, error) {
	ctx := c.Context()
	call := func(fetch httpx.Fetcher) (any, error) {
		resp, err := fetch(ctx, "https://up.example/x", httpx.FetchInit{Method: "GET"})
		return responseValue(c, resp), err
	}
	attempt := func(fetch httpx.Fetcher) any {
		value, err := call(fetch)
		if err != nil {
			return errorValue(err)
		}
		return value
	}
	switch name := str(c.Raw, "name"); name {
	case "direct-only upstream never lists proxies":
		return call(f.Fetcher(upstream("u", "direct_fetch")))
	case "list happens on first call, shared across upstreams":
		first := f.Fetcher(upstream("u1", "ok"))
		second := f.Fetcher(upstream("u2", "slow"))
		if len(m.events) > 0 {
			c.Fatal("premature proxy listing")
		}
		return []any{attempt(first), attempt(second), attempt(first)}, nil
	case "clients are cached by upstream id even if the list changes":
		a := f.Fetcher(upstream("u", "direct_fetch"))
		b := f.Fetcher(upstream("u", "bad"))
		first, second := attempt(a), attempt(b)
		return obj("same", reflect.DeepEqual(first, second), "body", second), nil
	case "malformed proxy is a plain Error on every call":
		fetch := f.Fetcher(upstream("u", "direct_fetch", "bad"))
		return []any{attempt(fetch), attempt(fetch)}, nil
	case "malformed proxy scoped elsewhere is ignored":
		u := upstream("u", "bad", "direct_fetch")
		u.ProxyFallbackList[0].Colos = []string{"NRT"}
		return call(f.Fetcher(u))
	case "missing proxy":
		return call(f.Fetcher(upstream("u", "missing")))
	case "a failed listing is retried on the next call":
		fetch := f.Fetcher(upstream("u", "ok", "direct_fetch"))
		return []any{attempt(fetch), attempt(fetch)}, nil
	case "fetcher and webSocketDialer caches are separate, catalog shared":
		u := upstream("u", "ok")
		first := attempt(f.Fetcher(u))
		_, err := f.WebSocketDialer(u)(ctx, "wss://up.example/x", WebSocketInit{})
		if err == nil {
			c.Fatal("socket unexpectedly succeeded")
		}
		return []any{first, errorValue(err)}, nil
	case "ensureProxies":
		ensure := func(ids ...string) *ProxyCatalog {
			catalog, err := f.SharedProxyCatalog.EnsureProxies(ctx, ids)
			if err != nil {
				c.Fatal(err)
			}
			return catalog
		}
		empty := ensure()
		first := ensure("ok")
		size := len(first.entries)
		second := ensure("ok", "bad", "missing")
		_, failures := catalogValues(second, m.rows)
		return obj("emptySize", len(empty.entries), "afterFirst", size, "afterSecond", len(second.entries), "errors", failures, "sameMap", first == second), nil
	default:
		return nil, fmt.Errorf("unknown scenario %q", name)
	}
}
func TestPerRequestFetcherDeduplicatesUpstreamIDs(t *testing.T) {
	setupPlatform()
	m := &mockRepo{mode: "perRequest", rows: []*repo.Proxy{{ID: "p1", URL: "socks5://p:1080"}}}
	stores := &Stores{Proxies: m, Backoffs: m}
	upstreams := []*shared.UpstreamSnapshot{upstream("u1", "p1"), upstream("u1", "direct_connect")}
	resolve, err := NewPerRequestFetcher(t.Context(), nil, upstreams, stores)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.events) != 0 {
		t.Fatalf("listed proxies: %v", m.events)
	}
	fetch, err := resolve("u1")
	if err != nil || fetch == nil {
		t.Fatalf("resolve = %v, %v", fetch, err)
	}
	if len(m.events) != 0 {
		t.Fatalf("events = %v", m.events)
	}
}
