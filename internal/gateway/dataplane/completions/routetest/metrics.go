package routetest

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type capture struct {
	dump.DumpStore
	dump.DumpBroker
	saved contracts.DumpWriteRecord
}

func (*capture) PrepareRequestBody(context.Context, []byte) (contracts.PreparedDumpRequestBody, error) {
	return contracts.PreparedDumpRequestBody{}, nil
}
func (c *capture) Put(_ context.Context, _ string, record contracts.DumpWriteRecord) error {
	c.saved = record
	return nil
}
func (*capture) Publish(context.Context, string, contracts.DumpMetadata) error { return nil }
func (c *capture) value() *j.Object {
	m := c.saved.Meta
	out := j.NewObject()
	for _, key := range []string{"model", "inputTokens", "outputTokens", "ttftMs", "error", "targetApi"} {
		out.Set(key, m.Field(key))
	}
	id, _ := obj(m, "upstream").Get("id")
	out.Set("upstreamId", id)
	if events := c.saved.Response.Body.Events; len(events) > 0 {
		frames := j.NewArray()
		for _, e := range events {
			frame := obj(e, "frame")
			if frame.Field("type") == "done" {
				frames.Append("done")
			} else {
				frames.Append(frame.Field("event"))
			}
		}
		out.Set("frames", frames)
	}
	return out
}

// These fixtures use distinct upstreams per attempt, so each stored bucket
// represents a single call. Read them in the configured failover order.
func (r *run) metrics(out *j.Object) {
	db := r.services.GatewayRepo
	usage, err := db.Usage.ListAll(r.t.Context())
	check(r.t, err)
	perf, err := db.Performance.ListAll(r.t.Context())
	check(r.t, err)
	usages, performance := j.NewArray(), j.NewArray()
	for _, item := range list(r.raw, "upstreams").All() {
		id := text(item.(*j.Object), "id")
		for _, u := range usage {
			if *u.Upstream != id {
				continue
			}
			metrics := j.NewArray()
			for _, m := range u.Metrics {
				metrics.Append(fields("metric", string(m.Metric), "quantity", m.Quantity, "unitPrice", m.UnitPrice))
			}
			usages.Append(fields("keyId", u.KeyID, "upstream", id, "model", u.Model, "hour", u.Hour, "pricingSelector", u.PricingSelector, "requests", u.Requests, "metrics", metrics))
		}
		for _, p := range perf {
			if p.Upstream != id {
				continue
			}
			method := "recordNeutral"
			if p.ErrorsNoOutput > 0 {
				method = "recordZeroOutputError"
			}
			if p.Neutral+p.ErrorsNoOutput != 1 {
				r.t.Errorf("unexpected performance: %+v", p)
			}
			performance.Append(j.NewArray(method, fields("keyId", p.KeyID, "model", p.Model, "upstream", id, "operation", string(p.Operation), "runtimeLocation", p.RuntimeLocation, "hour", p.Hour)))
		}
	}
	if usages.Len() != len(usage) || performance.Len() != len(perf) {
		r.t.Error("unexpected metered upstream")
	}
	out.Set("usage", usages)
	out.Set("performance", performance)
}
