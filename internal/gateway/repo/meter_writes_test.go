package repo

import (
	"context"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
)

func BenchmarkMeterWrites(b *testing.B) {
	db := openMigrated(b)
	ctx := context.Background()
	d := contracts.PerformanceDimensions{Hour: "2026-01-01T00", PerformanceMetricsContext: contracts.PerformanceMetricsContext{KeyID: "key-00001", Model: "example-model", Upstream: "upstream", Operation: "chat", RuntimeLocation: "HKG"}}
	ttft, _ := BucketForTTFTMS(40)
	tpot, _ := BucketForTPOTUS(3000)
	price := "0.000001"
	batch := []Statement{
		statement(insertRequests+"requests+excluded.requests", d.KeyID, d.Model, &d.Upstream, d.Hour, "{}", int64(1)),
		statement(addMetric, d.KeyID, d.Model, &d.Upstream, d.Hour, "{}", "input_tokens", "42", &price),
		statement(addMetric, d.KeyID, d.Model, &d.Upstream, d.Hour, "{}", "output_tokens", "7", &price),
		upsertSummary(summaryAddSQL, contracts.PerformanceMetricsRecord{PerformanceDimensions: d, Requests: 1, TTFTSamplesOK: 1, TPOTSamples: 1, TTFTMSSum: 40, TPOTUSSum: 3000}),
		bucketStatement(d, contracts.TTFTMetric, ttft),
		bucketStatement(d, contracts.TPOTMetric, tpot),
	}
	b.ReportAllocs()
	for b.Loop() {
		tx, err := db.Begin()
		if err != nil {
			b.Fatal(err)
		}
		for range 16 {
			for _, s := range batch {
				if n, err := execute(ctx, tx, s); err != nil || n != 1 {
					b.Fatalf("changed %d: %v", n, err)
				}
			}
		}
		if err := tx.Commit(); err != nil {
			b.Fatal(err)
		}
	}
}

func TestMeterWriteBindings(t *testing.T) {
	db := openMigrated(t)
	if _, err := db.Exec("CREATE TABLE audit(k,m,u); CREATE TRIGGER log_request AFTER INSERT ON usage_requests BEGIN INSERT INTO audit VALUES(new.key_id,new.model,new.upstream); END"); err != nil {
		t.Fatal(err)
	}
	const q = insertRequests + "requests+excluded.requests"
	for _, key := range []string{"key\x00one", "key\xed\xa0\x80two"} {
		n, err := execute(t.Context(), db, statement(q, key, "模型", "up", "2026-01-01T00", "{}", 1))
		if err != nil || n != 1 {
			t.Fatalf("changed %d: %v", n, err)
		}
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM audit WHERE k IN (?,?) AND m=? AND u=?", "key\x00one", "key\uFFFDtwo", "模型", "up").Scan(&count); err != nil || count != 2 {
		t.Fatalf("audit rows %d: %v", count, err)
	}
}
