package controlplane

import (
	"context"
	"errors"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dial"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type fetchFixture struct {
	platform.SocketDial
	rows  *jsonx.Object
	calls *jsonx.Array
}

func (f *fetchFixture) Connect(_ context.Context, host string, port int, _ bool) (platform.DialedSocket, error) {
	f.calls.Append(jsonx.NewArray("dial", host, jsonx.Int(int64(port))))
	return nil, errors.New("refused")
}

func (f *fetchFixture) List(context.Context) ([]*repo.Proxy, error) {
	f.calls.Append(jsonx.NewArray("proxies.list"))
	proxies, _ := f.rows.Array("proxies")
	var rows []*repo.Proxy
	for _, v := range proxies.All() {
		obj := v.(*jsonx.Object)
		row := &repo.Proxy{}
		row.ID, _ = obj.String("id")
		row.URL, _ = obj.String("url")
		rows = append(rows, row)
	}
	return rows, nil
}
func (f *fetchFixture) ListForUpstream(_ context.Context, id string) ([]repo.ProxyBackoff, error) {
	f.calls.Append(jsonx.NewArray("proxyBackoffs.listForUpstream", id))
	return nil, nil
}
func (f *fetchFixture) RecordDialFailure(_ context.Context, id, upstream, _ string, _ repo.ProxyDialBackoffPolicy) error {
	f.calls.Append(jsonx.NewArray("recordDialFailure", id, upstream))
	return nil
}
func (f *fetchFixture) RecordDialSuccess(_ context.Context, id, upstream string) error {
	f.calls.Append(jsonx.NewArray("recordDialSuccess", id, upstream))
	return nil
}
func (f *fetchFixture) GetByID(_ context.Context, id string) (*repo.StoredUpstream, error) {
	f.calls.Append(jsonx.NewArray("upstreams.getById", id))
	rows, _ := f.rows.Object("upstreams")
	obj, ok := rows.Object(id)
	if !ok {
		return nil, nil
	}
	row := &repo.StoredUpstream{}
	row.ID = id
	row.Kind, _ = obj.String("kind")
	row.ProxyFallbackList = fixtureFallback(obj, "proxyFallbackList")
	return row, nil
}
func fixtureFallback(o *jsonx.Object, key string) []shared.ProxyFallbackEntry {
	a, ok := o.Array(key)
	if !ok {
		return nil
	}
	list := make([]shared.ProxyFallbackEntry, a.Len())
	for i, v := range a.All() {
		list[i].ID, _ = v.(*jsonx.Object).String("id")
	}
	return list
}
func testFetcher(c *testvec.Case) {
	f := &fetchFixture{rows: testvec.Arg[*jsonx.Object](c, 1), calls: jsonx.NewArray()}
	platform.InitFetch(func(_ context.Context, url string, _ httpx.FetchInit) (*httpx.Response, error) {
		f.calls.Append(jsonx.NewArray("fetch", url))
		return &httpx.Response{Status: 204}, nil
	}, platform.FetchOptions{})
	platform.InitSocketDial(f)
	o := testvec.Arg[*jsonx.Object](c, 0)
	opts := FetcherOptions{Override: fixtureFallback(o, "override")}
	if id, ok := o.String("upstreamId"); ok {
		opts.UpstreamID = &id
	}
	if loc, ok := o.String("runtimeLocation"); ok {
		opts.RuntimeLocation = &loc
	}
	fetch, err := resolveFetcher(c.Context(), opts, f, &dial.Stores{Proxies: f, Backoffs: f})
	c.Diff("resolvedCalls", c.Raw.Field("resolvedCalls"), f.calls)
	if err != nil {
		c.Check(nil, err)
	} else {
		_, err := fetch(c.Context(), "https://api.example.test/v1/models", httpx.FetchInit{})
		outcome := "response"
		if err != nil {
			outcome = "failed"
		}
		c.Check(outcome, nil)
	}
	c.Diff("calls", c.Raw.Field("calls"), f.calls)
}
