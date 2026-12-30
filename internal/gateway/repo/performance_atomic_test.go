package repo

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
)

// hookedSQL calls before with each statement about to run on SQLite.
type hookedSQL struct {
	driver.Connector
	before func(query string)
}

func (h *hookedSQL) Connect(ctx context.Context) (driver.Conn, error) {
	c, err := h.Connector.Connect(ctx)
	return hookedConn{c, h}, err
}

type hookedConn struct {
	driver.Conn
	*hookedSQL
}

func (c hookedConn) Prepare(query string) (driver.Stmt, error) {
	s, err := c.Conn.Prepare(query)
	return hookedStmt{s, c.hookedSQL, query}, err
}

func (c hookedConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.before(query)
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, query, args)
}

func (c hookedConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.before(query)
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, query, args)
}

type hookedStmt struct {
	driver.Stmt
	*hookedSQL
	query string
}

func (s hookedStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	s.before(s.query)
	return s.Stmt.(driver.StmtExecContext).ExecContext(ctx, args)
}

// openPerformance returns a store with one sample. The hook runs once, just
// before the given statement.
func openPerformance(t *testing.T, query string, hook func(*sql.DB, *PerformanceStore)) (*PerformanceStore, contracts.PerformanceSample) {
	t.Helper()
	var db *sql.DB
	var store *PerformanceStore
	armed := false
	db = sql.OpenDB(&hookedSQL{openMigrated(t).Driver().(driver.Connector), func(q string) {
		if armed && q == query {
			armed = false
			hook(db, store)
		}
	}})
	db.SetMaxOpenConns(1)
	t.Cleanup(func() {
		if armed {
			t.Errorf("%q did not run", query)
		}
		db.Close()
	})
	store = New(db, Options{}).Performance
	sample := contracts.PerformanceSample{
		PerformanceDimensions: contracts.PerformanceDimensions{Hour: "2026-01-01T00", PerformanceMetricsContext: contracts.PerformanceMetricsContext{
			KeyID: "k", Model: "m", Upstream: "u", Operation: "chat", RuntimeLocation: "HKG",
		}},
		TTFTMS: 150, TPOTUS: new(4000.0), Success: true,
	}
	if err := store.RecordSample(t.Context(), sample); err != nil {
		t.Fatal(err)
	}
	armed = true
	return store, sample
}

const (
	readSummaries = "SELECT " + performanceDimensions + "," + performanceCountColumns + " FROM performance_summary ORDER BY hour"
	readBuckets   = "SELECT " + performanceDimensions + ",metric,lower,upper,count FROM performance_buckets ORDER BY hour,metric,lower"
)

// queueSample returns once a write is waiting for the connection in use. The
// pool then hands the connection to that write as soon as it is released.
func queueSample(ctx context.Context, db *sql.DB, store *PerformanceStore, sample contracts.PerformanceSample) <-chan error {
	done := make(chan error, 1)
	waiting := db.Stats().WaitCount
	// Without cancellation the whole sample waits for the connection only once.
	go func() { done <- store.RecordSample(context.WithoutCancel(ctx), sample) }()
	for db.Stats().WaitCount == waiting {
		time.Sleep(time.Millisecond)
	}
	return done
}

func checkPerformance(t *testing.T, store *PerformanceStore, records int, requests int64) {
	t.Helper()
	rows, err := store.ListAll(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	checkRecords(t, rows, records, requests)
}

func checkRecords(t *testing.T, rows []*contracts.PerformanceMetricsRecord, records int, requests int64) {
	t.Helper()
	var total int64
	for _, r := range rows {
		total += r.Requests
		counts := map[string]float64{}
		for _, b := range r.Buckets {
			counts[b.Metric] += b.Count
		}
		if counts[contracts.TTFTMetric] != float64(r.TTFTSamplesOK) || counts[contracts.TPOTMetric] != float64(r.TPOTSamples) {
			t.Errorf("histogram counts %v disagree with %+v", counts, r)
		}
	}
	if len(rows) != records || total != requests {
		t.Errorf("got %d records with %d requests, want %d with %d", len(rows), total, records, requests)
	}
}

func TestPerformanceReadSnapshot(t *testing.T) {
	for name, c := range map[string]struct {
		model   string
		records int
	}{"same dimensions": {"m", 1}, "new dimensions": {"m2", 2}} {
		t.Run(name, func(t *testing.T) {
			var sample contracts.PerformanceSample
			var written <-chan error
			store, sample := openPerformance(t, readSummaries, func(db *sql.DB, store *PerformanceStore) {
				written = queueSample(t.Context(), db, store, sample)
			})
			sample.Model = c.model
			rows, err := store.ListAll(t.Context())
			if e := <-written; e != nil {
				t.Fatal(e)
			}
			if err != nil {
				t.Fatal(err)
			}
			checkRecords(t, rows, 1, 1)
			checkPerformance(t, store, c.records, 2)
		})
	}
}

func TestPerformanceDeleteAllConcurrentSample(t *testing.T) {
	var sample contracts.PerformanceSample
	var written <-chan error
	store, sample := openPerformance(t, "DELETE FROM performance_buckets", func(db *sql.DB, store *PerformanceStore) {
		written = queueSample(t.Context(), db, store, sample)
	})
	err := store.DeleteAll(t.Context())
	if e := <-written; e != nil {
		t.Fatal(e)
	}
	if err != nil {
		t.Fatal(err)
	}
	checkPerformance(t, store, 1, 1)
}

func TestPerformanceCancellation(t *testing.T) {
	for name, c := range map[string]struct {
		query string
		run   func(*PerformanceStore, context.Context) error
	}{
		"list": {readBuckets, func(s *PerformanceStore, ctx context.Context) error {
			_, err := s.ListAll(ctx)
			return err
		}},
		"delete": {"DELETE FROM performance_summary", (*PerformanceStore).DeleteAll},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			store, _ := openPerformance(t, c.query, func(*sql.DB, *PerformanceStore) { cancel() })
			if err := c.run(store, ctx); !errors.Is(err, context.Canceled) {
				t.Fatalf("got %v, want cancellation", err)
			}
			checkPerformance(t, store, 1, 1)
		})
	}
}
