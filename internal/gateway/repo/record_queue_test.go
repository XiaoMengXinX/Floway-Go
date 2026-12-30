package repo

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
)

func TestRecordIsolation(t *testing.T) {
	for name, constraint := range map[string]string{
		"check":    "CREATE TABLE probe(n INTEGER CHECK(n<>2))",
		"trigger":  "CREATE TABLE probe(n INTEGER); CREATE TRIGGER bad BEFORE INSERT ON probe WHEN new.n=2 BEGIN SELECT abs(-9223372036854775808); END",
		"rollback": "CREATE TABLE probe(n INTEGER); CREATE TRIGGER bad BEFORE INSERT ON probe WHEN new.n=2 BEGIN SELECT RAISE(ROLLBACK,'bad'); END",
		"commit":   "CREATE TABLE parent(n INTEGER PRIMARY KEY); INSERT INTO parent VALUES(1),(3); CREATE TABLE probe(n INTEGER REFERENCES parent(n) DEFERRABLE INITIALLY DEFERRED)",
	} {
		t.Run(name, func(t *testing.T) {
			db := openMigrated(t)
			d := New(db, Options{}).database
			if _, err := db.Exec("CREATE TABLE counts(n INTEGER);" + constraint); err != nil {
				t.Fatal(err)
			}
			var jobs []*recordJob
			for i := 1; i <= 3; i++ {
				jobs = append(jobs, &recordJob{batch: []Statement{statement("INSERT INTO counts VALUES(?)", i), statement("INSERT INTO probe VALUES(?)", i)}, done: make(chan struct{})})
			}
			d.writeRecords(jobs)
			for i, j := range jobs {
				if i == 1 {
					if j.err == nil || j.changes != nil {
						t.Fatalf("failed job: %v, %v", j.changes, j.err)
					}
				} else if j.err != nil || !slices.Equal(j.changes, []int64{1, 1}) {
					t.Fatalf("job %d: %v, %v", i, j.changes, j.err)
				}
			}
			for _, table := range []string{"counts", "probe"} {
				got, err := queryAll(t.Context(), d, readColumn[int], "SELECT n FROM "+table+" ORDER BY n")
				if err != nil || !slices.Equal(got, []int{1, 3}) {
					t.Fatalf("%s: %v, %v", table, got, err)
				}
			}
		})
	}
}

func TestRecordConcurrent(t *testing.T) {
	db := openMigrated(t)
	r := New(db, Options{})
	ctx := context.WithoutCancel(t.Context())
	const n = 24
	var wg sync.WaitGroup
	for range n {
		wg.Go(func() {
			u := contracts.UsageRecord{KeyID: "key", Model: "m", Hour: "2026-01-01T00", Requests: 1, Metrics: []contracts.UsageMetricRecord{{Metric: "input_tokens", Quantity: "5"}, {Metric: "output_tokens", Quantity: "0.5"}}}
			if err := r.Usage.Record(ctx, u); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	for query, want := range map[string]int{"SELECT requests FROM usage_requests": n, "SELECT quantity FROM usage WHERE metric='input_tokens'": 5 * n, "SELECT quantity FROM usage WHERE metric='output_tokens'": n / 2} {
		var got int
		if err := db.QueryRow(query).Scan(&got); err != nil || got != want {
			t.Errorf("%s: %d, %v", query, got, err)
		}
	}
}

func TestRecordCancelable(t *testing.T) {
	db := openMigrated(t)
	d := New(db, Options{}).database
	if _, err := db.Exec("CREATE TABLE probe(n INTEGER)"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := d.recordOne(ctx, statement("INSERT INTO probe VALUES(1)")); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM probe").Scan(&count); err != nil || count != 0 {
		t.Fatalf("count %d: %v", count, err)
	}
}

func TestRecordWaitingForConnection(t *testing.T) {
	db := openMigrated(t)
	d := New(db, Options{}).database
	if _, err := db.Exec("CREATE TABLE probe(n INTEGER CHECK(n>0))"); err != nil {
		t.Fatal(err)
	}
	const insert = "INSERT INTO probe VALUES(?)"
	first := &recordJob{done: make(chan struct{}), batch: []Statement{statement(insert, 1), statement(insert, 0)}}
	waiting := &recordJob{batch: []Statement{statement(insert, 2)}, done: make(chan struct{})}
	d.records.pending = []*recordJob{waiting}
	d.writeRecords([]*recordJob{first})
	select {
	case <-waiting.done:
	default:
		t.Fatal("waiting record was not completed")
	}
	if first.err == nil || first.changes != nil || waiting.err != nil || !slices.Equal(waiting.changes, []int64{1}) {
		t.Fatalf("first: %v, %v; waiting: %v, %v", first.changes, first.err, waiting.changes, waiting.err)
	}
	got, err := queryAll(t.Context(), d, readColumn[int], "SELECT n FROM probe")
	if err != nil || !slices.Equal(got, []int{2}) {
		t.Fatalf("rows: %v, %v", got, err)
	}
}

func TestConcurrentRecordResults(t *testing.T) {
	db := openMigrated(t)
	d := New(db, Options{}).database
	if _, err := db.Exec("CREATE TABLE probe(id INTEGER PRIMARY KEY, n INTEGER CHECK(n > 0))"); err != nil {
		t.Fatal(err)
	}
	ctx := context.WithoutCancel(t.Context())
	start := make(chan struct{})
	var wg sync.WaitGroup
	for id := range 36 {
		wg.Go(func() {
			<-start
			s := statement("INSERT INTO probe VALUES(?, 1)", id)
			switch id % 3 {
			case 0:
				if err := d.recordOne(ctx, s); err != nil {
					t.Error(err)
				}
			case 1:
				counts, err := d.record(ctx, s, statement("UPDATE probe SET n=2 WHERE id=?", id))
				if err != nil || !slices.Equal(counts, []int64{1, 1}) {
					t.Errorf("id %d: %v, %v", id, counts, err)
				}
			case 2:
				counts, err := d.record(ctx, s, statement("UPDATE probe SET n=0 WHERE id=?", id))
				if err == nil || counts != nil {
					t.Errorf("id %d: expected rollback, got %v, %v", id, counts, err)
				}
			}
		})
	}
	close(start)
	wg.Wait()
	var total, correct int
	if err := db.QueryRow("SELECT count(*), sum(n=id%3+1 AND id%3<>2) FROM probe").Scan(&total, &correct); err != nil || total != 24 || correct != total {
		t.Fatalf("committed %d rows, %d correct: %v", total, correct, err)
	}
}

func TestRecordBatchDeadline(t *testing.T) {
	db := openMigrated(t)
	d := New(db, Options{}).database
	if _, err := db.Exec("CREATE TABLE probe(n INTEGER)"); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		done := make(chan error, 2)
		insert := func() { done <- d.recordOne(context.Background(), statement("INSERT INTO probe VALUES(1)")) }
		start := time.Now()
		go insert()
		synctest.Wait()
		time.Sleep(recordBurst / 2)
		go insert()
		synctest.Wait()
		var count int
		if err := db.QueryRow("SELECT count(*) FROM probe").Scan(&count); err != nil || count != 0 {
			t.Fatalf("read during batching: %d rows, %v", count, err)
		}
		for range 2 {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
		if elapsed := time.Since(start); elapsed != recordBurst {
			t.Fatalf("second write moved the deadline: elapsed %v", elapsed)
		}
		synctest.Wait()
		go insert()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if elapsed := time.Since(start); elapsed != recordBurst+recordInterval {
			t.Fatalf("busy queue restarted too early or late: %v", elapsed)
		}
	})
}

func TestRecordDeadlineWhileWriterBlocked(t *testing.T) {
	db := openMigrated(t)
	d := New(db, Options{}).database
	if _, err := db.Exec("CREATE TABLE probe(n INTEGER)"); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		conn, err := db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 2)
		insert := func() { done <- d.recordOne(context.Background(), statement("INSERT INTO probe VALUES(1)")) }
		// The first autocommit is waiting for the only connection when
		// the next batch arrives. Both deadlines pass before release.
		for range 2 {
			go insert()
			synctest.Wait()
			time.Sleep(recordInterval)
			synctest.Wait()
		}
		released := time.Now()
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
		if elapsed := time.Since(released); elapsed != 0 {
			t.Fatalf("extra delay for an overdue batch: %v", elapsed)
		}
	})
}
