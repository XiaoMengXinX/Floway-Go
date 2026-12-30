package repo

import (
	"strconv"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
)

func TestUsageReadSnapshot(t *testing.T) {
	for _, method := range []string{"Query", "ListAll"} {
		t.Run(method, func(t *testing.T) {
			ctx := t.Context()
			store := New(openMigrated(t), Options{}).Usage
			record := contracts.UsageRecord{
				KeyID: "k", Model: "m", Hour: "2026-01-01T00", Requests: 1,
				Metrics: []contracts.UsageMetricRecord{{Metric: "input_tokens", Quantity: "10"}},
			}
			if err := store.Record(ctx, record); err != nil {
				t.Fatal(err)
			}
			// Integer increments commit both tables in the same batch.
			record.Metrics[0].Quantity = "5"
			done := make(chan error, 1)
			go func() {
				for range 64 {
					if err := store.Record(ctx, record); err != nil {
						done <- err
						return
					}
				}
				done <- nil
			}()
			defer func() {
				if err := <-done; err != nil {
					t.Error(err)
				}
			}()
			for range 64 {
				var rows []contracts.UsageRecord
				var err error
				if method == "Query" {
					rows, err = store.Query(ctx, UsageQuery{KeyIDs: []string{"k"}, Start: record.Hour, End: "2026-01-01T01"})
				} else {
					rows, err = store.ListAll(ctx)
				}
				if err != nil {
					t.Fatal(err)
				}
				if len(rows) != 1 || len(rows[0].Metrics) != 1 || rows[0].Metrics[0].Quantity != strconv.FormatInt(5+5*rows[0].Requests, 10) {
					t.Fatalf("inconsistent usage snapshot: %+v", rows)
				}
			}
		})
	}
}
