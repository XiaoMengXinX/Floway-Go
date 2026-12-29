package dial

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	proxycfg "github.com/XiaoMengXinX/Floway-Go/internal/proxy/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

type mockRepo struct {
	events                            []any
	rows                              []*repo.Proxy
	backoffs                          []repo.ProxyBackoff
	listFails, recordFails, failFirst bool
	mode                              string
}

func (m *mockRepo) List(context.Context) ([]*repo.Proxy, error) {
	m.events = append(m.events, "proxies.list")
	if m.failFirst {
		m.failFirst = false
		return nil, errors.New("db down")
	}
	return m.rows, nil
}
func (m *mockRepo) ListForUpstream(_ context.Context, id string) ([]repo.ProxyBackoff, error) {
	switch m.mode {
	case "perRequest":
		m.events = append(m.events, "listForUpstream "+id)
	case "twoPass":
		m.events = append(m.events, obj("listForUpstream", []string{id}))
	}
	if m.listFails {
		return nil, errors.New("list outage")
	}
	return m.backoffs, nil
}
func (m *mockRepo) RecordDialSuccess(_ context.Context, id, upstream string) error {
	switch m.mode {
	case "perRequest":
		m.events = append(m.events, "recordDialSuccess "+id+" "+upstream)
	case "twoPass":
		m.events = append(m.events, obj("recordDialSuccess", []string{id, upstream}))
	}
	if m.recordFails {
		return errors.New("store outage")
	}
	return nil
}
func (m *mockRepo) RecordDialFailure(_ context.Context, id, upstream, msg string, policy repo.ProxyDialBackoffPolicy) error {
	if m.mode == "perRequest" {
		m.events = append(m.events, fmt.Sprintf("recordDialFailure %s %s %s", id, upstream, msg))
	} else {
		m.events = append(m.events, obj("recordDialFailure", []any{id, upstream, msg, obj("initialDelaySeconds", policy.InitialDelaySeconds, "maxDelaySeconds", policy.MaxDelaySeconds)}))
	}
	if m.recordFails {
		return errors.New("store outage")
	}
	return nil
}

type blockedSocket struct {
	refusedSocket
	repo *mockRepo
}

func (s blockedSocket) ShouldConnectErrorFallbackToFetch(cause error) bool {
	s.repo.events = append(s.repo.events, obj("shouldConnectErrorFallbackToFetch", errorValue(cause)))
	return cause.Error() == "blocked"
}

func mockEntry(id string, timeout *int64) ProxyEntry {
	return ProxyEntry{Config: &proxycfg.SOCKS5{Server: proxycfg.Server{Name: id, Host: "p", Port: 1}}, DialTimeoutMS: timeout}
}

func twoPassVector(c *testvec.Case, catalogue *jsonx.Object) {
	if str(c.Raw, "symbol") == "errorCatalogue" {
		for name, raw := range catalogue.All() {
			if diff := testvec.Diff(raw, testvec.AnyOrder(errorValue(readError(raw)))); diff != "" {
				c.Errorf("%s: %s", name, diff)
			}
		}
		return
	}
	scenario := object(c.Raw, "scenario")
	m := &mockRepo{mode: "twoPass", listFails: flag(scenario, "listFails"), recordFails: flag(scenario, "recordFails")}
	for _, v := range array(scenario, "backoffRows").All() {
		row := v.(*jsonx.Object)
		m.backoffs = append(m.backoffs, repo.ProxyBackoff{ProxyID: str(row, "proxyId"), ExpiresAt: integer(row, "expiresAt")})
	}
	entries := map[string]ProxyEntry{}
	for _, id := range stringsOf(array(scenario, "knownProxies")) {
		entries[id] = mockEntry(id, nil)
	}
	var warnings []any
	cfg := FallbackConfig{
		UpstreamID: optionalString(scenario.Field("upstreamId")), Backoffs: m, Catalog: NewProxyCatalog(entries),
		FallbackList: fallbackList(array(scenario, "fallbackList")), RuntimeLocation: optionalString(scenario.Field("runtimeLocation")),
		SocketDial: func() platform.SocketDial {
			m.events = append(m.events, obj("socketDial", true))
			if flag(scenario, "shouldFallback") {
				return blockedSocket{repo: m}
			}
			return refusedSocket{}
		},
		Now:  func() time.Time { return time.UnixMilli(integer(c.Raw, "nowMs")) },
		Warn: func(msg string, err error) { warnings = append(warnings, obj("warn", msg, "error", errorValue(err))) },
	}
	ctx, cancel := context.WithCancel(c.Context())
	defer cancel()
	if flag(scenario, "preAborted") {
		cancel()
	}
	counts := map[string]int{}
	attempt := func(id string) (string, error) {
		m.events = append(m.events, obj("attempt", id))
		v := object(scenario, "outcomes").Field(id)
		if sequence, ok := v.(*jsonx.Array); ok {
			v = sequence.At(counts[id])
			counts[id]++
		}
		key, _ := v.(string)
		if key == "" || key == "ok" {
			return "value:" + id, nil
		}
		if rest, ok := strings.CutPrefix(key, "abort+"); ok {
			cancel()
			key = rest
		}
		return "", readError(catalogue.Field(key))
	}
	result, err := RunTwoPassDial(ctx, cfg, ResolveFallbackPlan(cfg.FallbackList, cfg.RuntimeLocation), Handlers[string]{
		DirectFetch:   func() (string, error) { return attempt("direct_fetch") },
		DirectConnect: func(platform.SocketDial) (string, error) { return attempt("direct_connect") },
		Proxied: func(entry ProxyEntry, _ platform.SocketDial) (string, error) {
			return attempt(entry.Config.Address().Name)
		},
	})
	check(c, "events", m.events)
	check(c, "warnings", warnings)
	outcome(c, result, err)
}
