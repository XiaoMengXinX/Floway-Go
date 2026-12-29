package repo

import (
	"database/sql"
	"fmt"
	"slices"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
)

func overviewDatabase(t testing.TB) *sql.DB {
	t.Helper()
	db, err := sqldb.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := migrations.Apply(t.Context(), db, migrations.Files); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestUsageOverviewFilteredMetrics(t *testing.T) {
	db := overviewDatabase(t)
	store := New(db, Options{}).Usage
	scope := OverviewScope{Start: "2026-01-01T00", End: "2026-01-01T03", IsAdmin: true}
	q := UsageOverviewQuery{OverviewRange: OverviewRange{OverviewScope: scope}, Filters: contracts.UsageOverviewFilters{Models: []string{"m"}}}
	execStoredRow(t, db, `INSERT INTO usage(key_id,model,hour,metric,quantity,unit_price) VALUES
	('k','m','2026-01-01T01','output_tokens','2','0.1'),
	('k','m','2026-01-01T00','input_tokens','3','0.2'),
	('k','z','2026-01-01T02','input_tokens','1.0',NULL)`)
	execStoredRow(t, db, "INSERT INTO usage_requests(key_id,model,hour,requests) VALUES ('k','m','2026-01-01T01',-1)")
	if _, err := store.QueryOverview(t.Context(), q); err == nil || err.Error() != `Stored usage metric input_tokens quantity must be canonical: "1.0"` {
		t.Fatalf("filtered validation: %v", err)
	}
	execStoredRow(t, db, "UPDATE usage SET quantity='1' WHERE model='z'")
	execStoredRow(t, db, "UPDATE usage_requests SET requests=4")
	rows, err := store.QueryOverview(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].FirstHour != scope.Start || rows[0].LastHour != "2026-01-01T02" || !slices.Equal(rows[0].DimensionValues.Models, []string{"m", "z"}) {
		t.Fatalf("buckets: %+v", rows)
	}
	groups := rows[0].Axes["userId"]
	if len(groups) != 1 || groups[0].Group != "0.0" || groups[0].Requests != 4 || groups[0].Cost == nil || *groups[0].Cost != "0.8" || len(groups[0].Metrics) != 2 || groups[0].Metrics[0].Metric != "output_tokens" {
		t.Fatalf("groups: %+v", groups)
	}
}

func TestPerformanceOverviewSeriesOrder(t *testing.T) {
	db := overviewDatabase(t)
	store := New(db, Options{}).Performance
	scope := OverviewScope{Start: "2026-01-01T00", End: "2026-01-01T02", IsAdmin: true}
	for i, model := range []string{"z", "a"} {
		hour := fmt.Sprintf("2026-01-01T%02d", i)
		dims := contracts.PerformanceDimensions{Hour: hour, PerformanceMetricsContext: contracts.PerformanceMetricsContext{KeyID: "k", Model: model, Upstream: "u", Operation: "chat", RuntimeLocation: "HKG"}}
		if err := store.RecordNeutral(t.Context(), dims); err != nil {
			t.Fatal(err)
		}
		execStoredRow(t, db, insertBucket, hour, "k", model, "u", "chat", "HKG", "ttft_ms", 300000, nil, 1)
	}
	result, err := store.QueryOverview(t.Context(), PerformanceOverviewQuery{OverviewScope: scope, GroupBy: "model", BucketForHour: func(hour string) (string, error) { return hour, nil }})
	if err != nil {
		t.Fatal(err)
	}
	if rows := result.Series; len(rows) != 2 || rows[0].Group != "z" || rows[1].Group != "a" || rows[0].TTFTMSP95 == nil || *rows[0].TTFTMSP95 != 300000 {
		t.Fatalf("series: %+v", rows)
	}
}

func BenchmarkDashboardOverview(b *testing.B) {
	for _, size := range []int{4096, 16384} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			db := overviewDatabase(b)
			_, err := db.Exec(fmt.Sprintf(`
 WITH RECURSIVE seq(i) AS (VALUES(0) UNION ALL SELECT i+1 FROM seq WHERE i+1<%d)
 INSERT INTO usage(key_id,model,upstream,hour,metric,quantity,unit_price)
 SELECT 'k'||(i/24),'m'||(i%%32),'u'||(i%%7),printf('2026-01-01T%%02d',i%%24),'input_tokens',cast(i+1 AS TEXT),'0.000002' FROM seq;
 INSERT INTO usage_requests(key_id,model,upstream,hour,requests) SELECT key_id,model,upstream,hour,1 FROM usage;
 INSERT INTO performance_summary(hour,key_id,model,upstream,operation,runtime_location,requests,ttft_samples_ok,errors_with_output,errors_no_output,neutral,tpot_samples,ttft_ms_sum,tpot_us_sum)
 SELECT hour,key_id,model,upstream,'chat','HKG',1,1,0,0,0,0,50,0 FROM usage;
 INSERT INTO performance_buckets(hour,key_id,model,upstream,operation,runtime_location,metric,lower,upper,count)
 SELECT hour,key_id,model,upstream,'chat','HKG','ttft_ms',0,100,1 FROM usage;`, size))
			if err != nil {
				b.Fatal(err)
			}
			if size == 16384 {
				if _, err := db.Exec("UPDATE performance_summary SET model=key_id; UPDATE performance_buckets SET model=key_id"); err != nil {
					b.Fatal(err)
				}
			}
			r := New(db, Options{})
			scope := OverviewScope{Start: "2026-01-01T00", End: "2026-01-02T00", IsAdmin: true}
			b.Run("Usage", func(b *testing.B) {
				q := UsageOverviewQuery{OverviewRange: OverviewRange{OverviewScope: scope}}
				for b.Loop() {
					if _, err := r.Usage.QueryOverview(b.Context(), q); err != nil {
						b.Fatal(err)
					}
				}
			})
			b.Run("Performance", func(b *testing.B) {
				q := PerformanceOverviewQuery{OverviewScope: scope, GroupBy: "model", BucketForHour: func(hour string) (string, error) { return hour, nil }}
				for b.Loop() {
					if _, err := r.Performance.QueryOverview(b.Context(), q); err != nil {
						b.Fatal(err)
					}
				}
			})
		})
	}
}
