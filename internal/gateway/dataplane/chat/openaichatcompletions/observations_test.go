package openaichatcompletions

import (
	"context"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type savedDump struct {
	dump.DumpStore
	dump.DumpBroker
	record contracts.DumpWriteRecord
}

func (*savedDump) PrepareRequestBody(context.Context, []byte) (contracts.PreparedDumpRequestBody, error) {
	return contracts.PreparedDumpRequestBody{}, nil
}

func (*savedDump) Publish(context.Context, string, contracts.DumpMetadata) error { return nil }

func (d *savedDump) Put(_ context.Context, _ string, record contracts.DumpWriteRecord) error {
	d.record = record
	return nil
}

func dumpBody(body contracts.StoredDumpResponseBody) *j.Object {
	out := fields("type", body.Type)
	switch body.Type {
	case "bytes":
		out.Set("body", body.Bytes)
	case "stream":
		frames := j.NewArray()
		for _, e := range body.Events {
			frame := child(e, "frame")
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

func (d *savedDump) value() *j.Object {
	m := d.record.Meta
	meta := j.NewObject()
	for _, k := range []string{"status", "model", "inputTokens", "outputTokens", "ttftMs", "error", "targetApi"} {
		meta.Set(k, m.Field(k))
	}
	id, _ := child(m, "upstream").Get("id")
	meta.Set("upstreamId", id)
	response := d.record.Response
	out := fields("meta", meta, "response", dumpBody(response.Body))
	if upstream := response.Upstream; upstream != nil {
		headers := j.NewArray()
		for _, h := range upstream.Headers {
			headers.Append(j.NewArray(h.Name, h.Value))
		}
		out.Set("upstream", fields("status", coretest.Value(upstream.Status), "headers", headers, "body", dumpBody(upstream.Body)))
	}
	return out
}

func seedModels(t testing.TB, db *repo.Repo, raw *j.Object) {
	t.Helper()
	for _, v := range array(raw, "upstreams").All() {
		u := object(v)
		id := text(u, "id")
		write := &repo.UpstreamModelsWrite{CacheAction: repo.UpstreamModelsCacheAction{Kind: repo.SetModelsCacheFresh, Revision: 1, FetchedAt: 1}}
		for _, v := range array(u, "models").All() {
			write.Models = append(write.Models, repo.UpstreamModelEntry{Model: model(object(v)), Source: repo.AutoModel})
		}
		_, err := db.Upstreams.InsertAtEnd(t.Context(), repo.UpstreamInsertion{
			Upstream:    shared.UpstreamRecord{ID: id, Kind: "custom", Name: id, Enabled: true, Config: fields("baseUrl", "https://"+id+".example/v1"), OptionOverrides: j.NewObject()},
			ModelsWrite: write})
		check(t, err)
	}
	for _, v := range array(raw, "aliases").All() {
		a := object(v)
		alias := &contracts.ModelAlias{ID: text(a, "name"), Name: text(a, "name"), Kind: shared.Generation, Selection: contracts.FirstAvailable}
		for _, x := range array(a, "targets").All() {
			target := object(x)
			alias.Targets = append(alias.Targets, contracts.AliasTarget{TargetModelID: text(target, "target_model_id"), Rules: child(target, "rules")})
		}
		check(t, db.ModelAliases.Insert(t.Context(), alias))
	}
}

// Each scenario makes at most one attempt per upstream. Read the buckets in failover order.
func collectMetrics(t testing.TB, db *repo.Repo, raw, out *j.Object) {
	t.Helper()
	records, err := db.Usage.ListAll(t.Context())
	check(t, err)
	stats, err := db.Performance.ListAll(t.Context())
	check(t, err)
	usage, performance := j.NewArray(), j.NewArray()
	attempts := array(out, "requests")
	key := "upstreamId"
	if attempts.Len() == 0 {
		attempts = array(raw, "upstreams")
		key = "id"
	}
	for _, v := range attempts.All() {
		id := text(object(v), key)
		for _, r := range records {
			if *r.Upstream != id {
				continue
			}
			metrics := j.NewArray()
			for _, m := range r.Metrics {
				metrics.Append(fields("metric", string(m.Metric), "quantity", m.Quantity, "unitPrice", coretest.Value(m.UnitPrice)))
			}
			usage.Append(fields("keyId", r.KeyID, "model", r.Model, "upstream", id, "hour", r.Hour, "pricingSelector", coretest.Value(r.PricingSelector), "requests", j.Int(r.Requests), "metrics", metrics))
		}
		for _, r := range stats {
			if r.Upstream != id {
				continue
			}
			if r.Requests != 1 {
				t.Fatalf("unexpected performance sample count: %d", r.Requests)
			}
			data := fields("keyId", r.KeyID, "model", r.Model, "upstream", id, "operation", string(r.Operation), "runtimeLocation", r.RuntimeLocation, "hour", r.Hour)
			method := "recordSample"
			switch {
			case r.ErrorsNoOutput != 0:
				method = "recordZeroOutputError"
			case r.Neutral != 0:
				method = "recordNeutral"
			default:
				data.Set("success", r.TTFTSamplesOK == 1)
				data.Set("ttftMs", j.Float(r.TTFTMSSum))
				if r.TPOTSamples != 0 {
					data.Set("tpotUs", j.Float(r.TPOTUSSum))
				}
			}
			performance.Append(j.NewArray(method, data))
		}
	}
	if usage.Len() != len(records) || performance.Len() != len(stats) {
		t.Error("unrecognized upstream in metering results")
	}
	out.Set("usage", usage)
	out.Set("performance", performance)
}
