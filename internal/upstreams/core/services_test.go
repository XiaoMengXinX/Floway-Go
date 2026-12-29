package core_test

import (
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func modelsResponse(v any) *core.ModelsResponse {
	h := head(v)
	if h == nil {
		return nil
	}
	return &core.ModelsResponse{Status: h.Status, Headers: core.TestHeaders(httpx.NewHeaders(core.TestWireLines(h.Headers)).Lines()), Body: str(raw(v).Field("body"))}
}

func strBool(v any) string {
	if b, ok := v.(bool); ok {
		return "-" + strconv.FormatBool(b)
	}
	return ""
}
func serviceVector(c *testvec.Case) {
	a, b := c.Arg(0), c.Arg(1)
	o := raw(a)
	h := head(a)
	var got any
	var err error
	switch symbol, _ := c.Raw.String("symbol"); symbol {
	case "UpstreamContractError":
		opts := raw(b)
		h = head(b)
		if !opts.Has("headers") {
			h.Headers = nil
		}
		got = &core.ContractError{Message: str(a), Status: h.Status, ContentType: stringPtr(opts.Field("contentType")), BodySnippet: str(opts.Field("bodySnippet")), Headers: h.Headers, Cause: thrown(opts.Field("cause"))}
	case "UpstreamModelsUnavailableError":
		var display []*core.ModelsResponse
		if v := c.Arg(2); v != jsonx.Undefined {
			display = append(display, modelsResponse(v))
		}
		var cause error
		if b != nil {
			cause = thrown(b)
		}
		got = core.NewModelsUnavailableError(modelsResponse(a), cause, display...)
	case "OAuthTokenRateLimitError":
		got = core.NewOAuthTokenRateLimitError(core.OAuthTokenRateLimitError{
			Message: str(o.Field("message")), Status: h.Status, StatusSet: o.Has("status"),
			Body: buffered(o.Field("body")), Headers: h.Headers, RetryAfter: stringPtr(o.Field("retryAfter")),
		})
	case "OAuthRefreshTimeoutError":
		got = &core.OAuthRefreshTimeoutError{TimeoutMs: int64(num(a))}
	case "WebSocketMessageTooLargeError":
		got = &core.WebSocketMessageTooLargeError{BodyByteLength: int64(num(a)), MaxMessageBytes: int64(num(b))}
	case "WebSocketStaleConnectionError":
		got = &core.WebSocketStaleConnectionError{Message: str(a), Cause: thrown(b)}
	case "fetchUpstreamModels":
		got, err = core.FetchUpstreamModels(func() (*httpx.Response, error) {
			if msg, ok := o.String("error"); ok {
				return nil, errors.New(msg)
			}
			res := &httpx.Response{Status: h.Status, Headers: httpx.NewHeaders(core.TestWireLines(h.Headers))}
			if text, ok := o.String("body"); ok {
				res.Body = io.NopCloser(strings.NewReader(text))
				if !res.Headers.Has("content-type") {
					res.Headers.Set("content-type", "text/plain;charset=UTF-8")
				}
			}
			return res, nil
		}, func(v jsonx.Value) (*jsonx.Array, bool, error) {
			list, ok := raw(v).Array("data")
			return list, ok, nil
		})
	case "upstreamRegistry":
		if a == "get" {
			_, err = core.Registry.Get(str(b))
		} else {
			r := &core.Registration{Kind: str(b)}
			if err := core.Registry.RegisterBuiltin(r); err != nil {
				c.Fatal(err)
			}
			err = core.Registry.RegisterBuiltin(&core.Registration{Kind: r.Kind})
		}
	case "upstreamRequiresNetworkForModels":
		r := &core.Registration{Kind: str(o.Field("catalogMode")) + strBool(o.Field("requires")), CatalogMode: shared.UpstreamCatalogMode(str(o.Field("catalogMode")))}
		if v, ok := o.Bool("requires"); ok {
			r.RequiresNetworkForModels = func(*shared.UpstreamRecord) bool { return v }
		}
		if err := core.Registry.RegisterBuiltin(r); err != nil {
			c.Fatal(err)
		}
		got, err = core.RequiresNetworkForModels(&shared.UpstreamRecord{Kind: r.Kind})
	case "runScheduledUsageRefresh":
		synctest.Test(c.TB.(*testing.T), func(t *testing.T) {
			time.Sleep(time.Until(time.UnixMilli(int64(num(c.Arg(2))))))
			u := &shared.UpstreamRecord{Enabled: o.Field("enabled") == true, UsageRefreshIntervalMinutes: num(o.Field("usageRefreshIntervalMinutes"))}
			var last *float64
			if v, ok := jsonx.ReadFinite(b); ok {
				last = &v
			}
			calls := jsonx.NewArray()
			task := core.ScheduledTask{Repo: &core.RuntimeRepo{}, Fetcher: func(context.Context, *shared.UpstreamRecord) (httpx.Fetcher, error) {
				calls.Append("fetcher")
				return func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
					return &httpx.Response{URL: "f"}, nil
				}, nil
			}}
			err = core.RunScheduledUsageRefresh(t.Context(), u, task, last, func(ctx context.Context, f httpx.Fetcher, r *core.RuntimeRepo) error {
				if r != task.Repo {
					t.Error("unexpected repo")
				}
				res, e := f(ctx, "", httpx.FetchInit{})
				calls.Append(jsonx.NewArray("refresh", res.URL, "repo"))
				return e
			})
			got = calls
		})
	case "createUpstreamRuntimeRepo", "recordUpstreamMetrics":
		sink := &metricSink{rows: jsonx.NewArray()}
		repo := &core.RuntimeRepo{Metrics: sink}
		if symbol == "createUpstreamRuntimeRepo" {
			err = repo.RecordUpstreamMetric(c.Context(), str(a), shared.MetricSample{MetricIdentity: shared.MetricIdentity{Name: str(b), Labels: raw(c.Arg(2))}, Value: num(c.Arg(3)), Timestamp: num(c.Arg(4))})
		} else {
			var rows []shared.MetricObservation
			for _, v := range b.(*jsonx.Array).All() {
				m := raw(v)
				rows = append(rows, shared.MetricObservation{MetricIdentity: shared.MetricIdentity{Name: str(m.Field("name")), Labels: raw(m.Field("labels"))}, Value: num(m.Field("value"))})
			}
			err = core.RecordUpstreamMetrics(c.Context(), repo, str(a), rows, num(c.Arg(2)))
		}
		got = sink.rows
	default:
		c.Fatalf("unknown symbol %q", symbol)
	}
	coretest.Check(c, got, err)
}

type metricSink struct{ rows *jsonx.Array }

func (s *metricSink) RecordAsync(ctx context.Context, id string, sample shared.MetricSample, done func(error)) {
	done(s.Record(ctx, id, sample))
}

func (s *metricSink) Record(_ context.Context, id string, m shared.MetricSample) error {
	s.rows.Append(obj("upstreamId", id, "name", m.Name, "labels", m.Labels, "value", m.Value, "timestamp", m.Timestamp))
	return nil
}
