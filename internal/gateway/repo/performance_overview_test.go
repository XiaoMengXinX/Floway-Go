package repo

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestPerformanceOverviewTotalsInvalidBounds(t *testing.T) {
	for _, column := range []string{"lower", "upper"} {
		t.Run(column, func(t *testing.T) {
			db := overviewDatabase(t)
			store := New(db, Options{}).Performance
			q := PerformanceOverviewQuery{
				OverviewScope: OverviewScope{Start: "2026-01-01T00", End: "2026-01-02T00", IsAdmin: true},
				GroupBy:       "model", BucketForHour: func(hour string) (string, error) { return hour, nil },
			}
			// Group order and bound order disagree. Report the first scan error
			// from the full query even when only the totals will be displayed.
			for i, model := range []string{"a", "b"} {
				execStoredRow(t, db, "INSERT INTO performance_summary(hour,key_id,model,upstream,operation,requests) VALUES(?,?,?,'u','chat',1)", q.Start, model, model)
				execStoredRow(t, db, insertBucket, q.Start, model, model, "u", "chat", "unknown", "ttft_ms", 1-i, 100, 1)
			}
			for _, bounds := range [][2]string{{"z_bad", "a_bad"}, {"9007199254740995", "9007199254740993"}} {
				execStoredRow(t, db, "UPDATE performance_buckets SET "+column+"=CASE model WHEN 'a' THEN ? ELSE ? END", bounds[0], bounds[1])
				_, full := store.QueryOverview(t.Context(), q)
				_, totals := store.QueryOverviewTotals(t.Context(), q)
				if full == nil || !strings.Contains(full.Error(), bounds[0]) || totals == nil || totals.Error() != full.Error() {
					t.Fatalf("full = %v, totals = %v", full, totals)
				}
			}
		})
	}
}

func TestPerformanceOverviewTotals(t *testing.T) {
	db := overviewDatabase(t)
	store := New(db, Options{}).Performance
	q := PerformanceOverviewQuery{
		OverviewScope: OverviewScope{Start: "2026-01-01T00", End: "2026-01-02T00", IsAdmin: true},
		GroupBy:       "model", BucketForHour: func(hour string) (string, error) { return hour, nil },
	}
	check := func(wantError string) {
		t.Helper()
		full, err := store.QueryOverview(t.Context(), q)
		totals, totalErr := store.QueryOverviewTotals(t.Context(), q)
		if wantError != "" {
			if err == nil || totalErr == nil || err.Error() != wantError || totalErr.Error() != wantError {
				t.Fatalf("full=%v totals=%v, want %q", err, totalErr, wantError)
			}
			return
		}
		if err != nil || totalErr != nil {
			t.Fatalf("full=%v totals=%v", err, totalErr)
		}
		if !reflect.DeepEqual(totals, full.Axes["none"]) {
			t.Fatalf("totals=%+v, want %+v", totals, full.Axes["none"])
		}
	}
	check("")
	execStoredRow(t, db, `INSERT INTO performance_summary(hour,key_id,model,upstream,operation,requests) VALUES
 ('2026-01-01T00','a','m','u','chat',1),('2026-01-01T01','b','n','v','chat',2)`)
	execStoredRow(t, db, `INSERT INTO performance_buckets(hour,key_id,model,upstream,operation,metric,lower,upper,count)
 SELECT hour,key_id,model,upstream,operation,'ttft_ms',0,100,requests FROM performance_summary`)
	check("")
	q.IsAdmin = false
	q.VisibleUpstreams = []string{"u"}
	check("")
	q.IsAdmin = true
	execStoredRow(t, db, "UPDATE performance_buckets SET upper=200 WHERE model='m'")
	execStoredRow(t, db, insertBucket, q.Start, "orphan", "m", "u", "chat", "unknown", "ttft_ms", 0, 100, 1)
	check("performance_buckets rows disagree on histogram bounds")
	execStoredRow(t, db, "UPDATE performance_summary SET requests=-1 WHERE model='m'")
	check(`Performance overview requests must be a non-negative integer: "-1"`)
	execStoredRow(t, db, "UPDATE performance_summary SET requests=9007199254740992 WHERE model='m'")
	check("Performance overview requests exceeds the safe integer range: 9007199254740992")
	execStoredRow(t, db, "UPDATE performance_summary SET requests=1,operation='bad' WHERE model='m'")
	check(`Invalid performance operation: "bad"`)
}

func BenchmarkPerformanceOverviewHistograms(b *testing.B) {
	for _, models := range []int{32, 4096} {
		b.Run(fmt.Sprintf("models=%d", models), func(b *testing.B) {
			db := overviewDatabase(b)
			_, err := db.Exec(fmt.Sprintf(`
 WITH RECURSIVE seq(i) AS (VALUES(0) UNION ALL SELECT i+1 FROM seq WHERE i<4095)
 INSERT INTO performance_summary(hour,key_id,model,upstream,operation,runtime_location,requests,ttft_samples_ok,tpot_samples)
 SELECT printf('2026-01-01T%%02d',i%%24),'k'||(i/24),'m'||(i%%%d),'u'||(i%%7),'chat','HKG',1,1,1 FROM seq;
 INSERT INTO performance_buckets(hour,key_id,model,upstream,operation,runtime_location,metric,lower,upper,count)
 SELECT hour,key_id,model,upstream,operation,runtime_location,metric,0,100,1 FROM performance_summary
 CROSS JOIN (SELECT 'ttft_ms' AS metric UNION ALL SELECT 'tpot_us');`, models))
			if err != nil {
				b.Fatal(err)
			}
			store := New(db, Options{}).Performance
			q := PerformanceOverviewQuery{OverviewScope: OverviewScope{Start: "2026-01-01T00", End: "2026-01-02T00", IsAdmin: true}, GroupBy: "model", BucketForHour: func(hour string) (string, error) { return hour, nil }}
			b.Run("full", func(b *testing.B) {
				for b.Loop() {
					if _, err := store.QueryOverview(b.Context(), q); err != nil {
						b.Fatal(err)
					}
				}
			})
			b.Run("totals", func(b *testing.B) {
				for b.Loop() {
					if _, err := store.QueryOverviewTotals(b.Context(), q); err != nil {
						b.Fatal(err)
					}
				}
			})
		})
	}
}

func TestPerformanceOverviewMergedHours(t *testing.T) {
	db := overviewDatabase(t)
	store := New(db, Options{}).Performance
	execStoredRow(t, db, `INSERT INTO performance_summary(hour,key_id,model,upstream,operation,requests,ttft_samples_ok) VALUES
 ('2026-01-01T00','k','m','u','chat',1,1),('2026-01-01T01','k','m','u','chat',2,2)`)
	execStoredRow(t, db, `INSERT INTO performance_buckets(hour,key_id,model,upstream,operation,metric,lower,upper,count)
 SELECT hour,key_id,model,upstream,operation,'ttft_ms',0,100,requests FROM performance_summary`)
	q := PerformanceOverviewQuery{OverviewScope: OverviewScope{Start: "2026-01-01T00", End: "2026-01-02T00", IsAdmin: true}, GroupBy: "model", BucketForHour: func(h string) (string, error) { return h, nil }}
	hourly, err := store.QueryOverview(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	q.BucketForHour = func(string) (string, error) { return "day", nil }
	daily, err := store.QueryOverview(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	if len(hourly.Series) != 2 || len(daily.Series) != 1 || !reflect.DeepEqual(hourly.Axes, daily.Axes) {
		t.Fatalf("hourly=%+v daily=%+v", hourly, daily)
	}
	row := daily.Series[0]
	if row.Requests != 3 || row.TTFTMSP50 == nil || *row.TTFTMSP50 != 50 {
		t.Fatalf("merged histogram: %+v", row)
	}
}
