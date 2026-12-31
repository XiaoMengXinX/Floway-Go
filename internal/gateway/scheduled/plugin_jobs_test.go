package scheduled

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type runJob func(context.Context, string) error

func (f runJob) RunJob(ctx context.Context, _, id string, _ *string, _ plugins.Repository, _ plugins.FileStore) error {
	return f(ctx, id)
}

func jobRunner(t *testing.T, job runJob) *Runner {
	t.Helper()
	db := repo.New(testDB(t), repo.Options{})
	status := repo.PluginServerFailed
	_, err := db.Plugins.Insert(t.Context(), &repo.Plugin{
		ID: "demo", Name: "Demo", Version: "1.0.0", SHA256: "sha", ArchiveKey: "demo.zip", Enabled: true,
		PluginEvaluation: repo.PluginEvaluation{ServerStatus: &status},
		ManifestJSON:     `{"schemaVersion":2,"id":"demo","name":"Demo","version":"1.0.0","hostCompat":{"hostContractEpoch":2},"server":{"entry":"server/index.mjs"},"contributions":{"scheduledJobs":[{"id":"demo:z","intervalMs":100},{"id":"demo:a","intervalMs":200}]}}`,
	})
	must(t, err)
	r := New(db)
	r.SetPluginJobs(plugins.NewPluginManager(nil, plugins.PluginManagerOptions{}), job, nil)
	return r
}

func TestPluginJobIntervals(t *testing.T) {
	ctx := t.Context()
	now := int64(1000)
	var calls []string
	r := jobRunner(t, func(_ context.Context, id string) error {
		calls = append(calls, id)
		now += 10
		if len(calls) == 1 {
			return jsonx.TypeErrorf("")
		}
		return nil
	})
	r.now = func() time.Time { return time.UnixMilli(now) }
	var logs []string
	r.log = func(args ...any) { logs = append(logs, args[0].(string)) }
	must(t, r.RunPluginScheduledJobs(ctx, nil))
	rows, err := r.db.PluginScheduledJobs.ListAll(ctx)
	must(t, err)
	if !slices.Equal(calls, []string{"demo:z", "demo:a"}) || len(rows) != 2 || *rows[1].LastRunAt != 1010 || *rows[1].LastError != "TypeError" || rows[1].LockedUntil != nil || *rows[0].LastRunAt != 1020 {
		t.Fatalf("runs %v rows %v", calls, rows)
	}
	if !slices.Equal(logs, []string{`[scheduled] plugin job "demo:z" (demo) failed`}) {
		t.Fatalf("logs %v", logs)
	}
	now = 1109
	must(t, r.RunPluginScheduledJobs(ctx, nil))
	if len(calls) != 2 {
		t.Fatalf("early run: %v", calls)
	}
	now++
	must(t, r.RunPluginScheduledJobs(ctx, nil))
	rows, err = r.db.PluginScheduledJobs.ListAll(ctx)
	must(t, err)
	if len(calls) != 3 || calls[2] != "demo:z" || rows[1].LastError != nil {
		t.Fatalf("retry: %v rows %v", calls, rows)
	}
}

func TestPluginJobRecheck(t *testing.T) {
	ctx := t.Context()
	var r *Runner
	var calls []string
	r = jobRunner(t, func(_ context.Context, id string) error {
		calls = append(calls, id)
		_, err := r.db.Plugins.SetEnabled(ctx, "demo", false, "later")
		return err
	})
	must(t, r.RunPluginScheduledJobs(ctx, nil))
	rows, err := r.db.PluginScheduledJobs.ListAll(ctx)
	must(t, err)
	if !slices.Equal(calls, []string{"demo:z"}) || len(rows) != 1 || rows[0].LastError != nil {
		t.Fatalf("runs %v rows %v", calls, rows)
	}
}

func TestPluginJobRetainedSignal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var retained context.Context
		r := jobRunner(t, func(signal context.Context, _ string) error {
			retained = signal
			return nil
		})
		must(t, r.RunPluginScheduledJobs(t.Context(), nil))
		time.Sleep(jobLockMS * time.Millisecond)
		if err := context.Cause(retained); err != nil {
			t.Fatalf("completed job aborted: %v", err)
		}
	})
}

func TestPluginJobTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		aborted := make(chan error, 1)
		logs := make(chan string, 2)
		r := jobRunner(t, func(signal context.Context, id string) error {
			if id == "demo:z" {
				<-signal.Done()
				aborted <- context.Cause(signal)
				<-release
				return errors.New("late")
			}
			return nil
		})
		r.log = func(args ...any) { logs <- args[0].(string) }
		start := time.Now()
		must(t, r.RunPluginScheduledJobs(t.Context(), nil))
		rows, err := r.db.PluginScheduledJobs.ListAll(t.Context())
		must(t, err)
		reason := `Scheduled job "demo:z" exceeded lock timeout of 300000ms`
		if time.Since(start) != 5*time.Minute || len(rows) != 2 || rows[1].LockedUntil != nil || *rows[1].LastError != reason || rows[0].LastError != nil {
			t.Fatalf("timeout: %v rows %v", time.Since(start), rows)
		}
		if (<-aborted).Error() != reason || <-logs != `[scheduled] plugin job "demo:z" (demo) failed` {
			t.Fatal("wrong abort or first log")
		}
		close(release)
		if got := <-logs; got != `[scheduled] plugin job "demo:z" (demo) rejected after lock timeout` {
			t.Fatalf("late rejection: %q", got)
		}
	})
}

func TestPluginStorageSweep(t *testing.T) {
	ctx := t.Context()
	db := testDB(t)
	r := New(repo.New(db, repo.Options{}))
	_, err := db.Exec(`WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<10001)
 INSERT INTO plugin_kv SELECT 'demo',i,'true',1,10,1 FROM n`)
	must(t, err)
	_, err = db.Exec(`WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<502)
 INSERT INTO plugin_files SELECT 'demo',i,'blob'||i,'text/plain',0,CASE WHEN i=502 THEN 11 ELSE 10 END,1 FROM n`)
	must(t, err)
	var batches []int
	r.deleteFiles = func(_ context.Context, keys []string) error { batches = append(batches, len(keys)); return nil }
	must(t, r.SweepPluginStorage(ctx, 10))
	var kv, files, queued int
	must(t, db.QueryRow("SELECT (SELECT COUNT(*) FROM plugin_kv),(SELECT COUNT(*) FROM plugin_files),(SELECT COUNT(*) FROM spilled_files WHERE owner_kind='plugin-file')").Scan(&kv, &files, &queued))
	if kv != 1 || files != 1 || queued != 501 || !slices.Equal(batches, []int{500, 1}) {
		t.Fatalf("kv %d files %d queued %d batches %v", kv, files, queued, batches)
	}
}

type jobLeaseProbe struct {
	plugins.PluginContributionDriver
	requests []plugins.Requirements
}

func (p *jobLeaseProbe) ResolveMatchingPluginIDs(_ context.Context, _ []plugins.ManifestEntry, _ plugins.Repository, requirements plugins.Requirements) ([]string, error) {
	p.requests = append(p.requests, requirements)
	return nil, errors.New("activation failed")
}

func TestPluginJobLazyLease(t *testing.T) {
	ctx := t.Context()
	r := jobRunner(t, func(context.Context, string) error {
		t.Error("invoked handler after activation failure")
		return nil
	})
	probe := new(jobLeaseProbe)
	r.jobs.manager = plugins.NewPluginManager([]plugins.PluginContributionDriver{probe}, plugins.PluginManagerOptions{ActivationMode: "lazy"})
	r.now = func() time.Time { return time.UnixMilli(1000) }
	r.log = func(...any) {}
	store := r.db.PluginScheduledJobs
	claimed, err := store.TryClaim(ctx, "demo", "demo:z", "other", 999, 1001, 100)
	must(t, err)
	if !claimed {
		t.Fatal("expected prior claim")
	}
	must(t, r.RunPluginScheduledJobs(ctx, nil))
	must(t, r.RunPluginScheduledJobs(ctx, nil))
	if len(probe.requests) != 1 || !slices.Equal(probe.requests[0]["scheduledJobs"], []string{"demo:a"}) {
		t.Fatalf("lease requests %v", probe.requests)
	}
	rows, err := store.ListAll(ctx)
	must(t, err)
	if len(rows) != 2 || *rows[0].LastError != "activation failed" || *rows[0].LastRunAt != 1000 || *rows[1].LockedUntil != 1001 {
		t.Fatalf("rows %v", rows)
	}
}

func TestPluginJobClaimTime(t *testing.T) {
	ctx := t.Context()
	var r *Runner
	var until int64
	now := int64(1000)
	r = jobRunner(t, func(_ context.Context, id string) error {
		if id == "demo:a" {
			rows, err := r.db.PluginScheduledJobs.ListAll(ctx)
			if err != nil {
				return err
			}
			until = *rows[0].LockedUntil
		}
		return nil
	})
	r.now = func() time.Time { return time.UnixMilli(now) }
	uuid := r.uuid
	r.uuid = func() string {
		now += 2000
		return uuid()
	}
	must(t, r.RunPluginScheduledJobs(ctx, nil))
	if until != now+jobLockMS {
		t.Fatalf("lock expires at %d, want %d", until, now+jobLockMS)
	}
}
