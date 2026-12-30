package scheduled

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

type testLease struct {
	maintenanceLease
	claim func() (bool, error)
	renew func() error
}

func (l testLease) TryClaim(context.Context, string, int64, int64) (bool, error) { return l.claim() }
func (l testLease) Renew(context.Context, string, int64) error                   { return l.renew() }

func TestRenewalsQueueAndStop(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		unblock := make(chan struct{})
		lost := errors.New("lease lost")
		r := Runner{now: time.Now, lease: testLease{renew: func() error {
			if calls.Add(1) == 1 {
				<-unblock
				return nil
			}
			return lost
		}}}
		beat := r.startMaintenanceHeartbeat(t.Context(), "lease")
		time.Sleep(3 * time.Minute)
		synctest.Wait()
		if n := calls.Load(); n != 1 {
			t.Fatalf("concurrent renewals: %d", n)
		}
		stopped := make(chan error, 1)
		go func() { stopped <- beat.stop() }()
		synctest.Wait()
		select {
		case <-stopped:
			t.Fatal("returned before renewal completed")
		default:
		}
		close(unblock)
		if err := <-stopped; err != lost || calls.Load() != 2 {
			t.Fatalf("calls=%d err=%v", calls.Load(), err)
		}
	})
}

type blockedList struct {
	*repo.UpstreamStore
	started, unblock, done chan struct{}
}

func (b blockedList) ListEnabledModelsCacheRows(context.Context) ([]*repo.EnabledUpstreamModelsCache, error) {
	close(b.started)
	<-b.unblock
	close(b.done)
	return nil, nil
}

func TestLeaseFailureLeavesOtherBranchesRunning(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		l := blockedList{started: make(chan struct{}), unblock: make(chan struct{}), done: make(chan struct{})}
		listed, done := make(chan struct{}), make(chan struct{})
		failure := errors.New("claim failed")
		r := Runner{
			now: time.Now, uuid: func() string { return "lease" },
			refresh: &catalog.Refresher{Upstreams: l},
			list: func(context.Context) ([]*repo.StoredUpstream, error) {
				close(listed)
				<-l.unblock
				close(done)
				return nil, nil
			},
			lease: testLease{claim: func() (bool, error) { <-l.started; <-listed; return false, failure }},
		}
		err := r.RunScheduledMaintenance(t.Context(), nil, nil, nil)
		close(l.unblock)
		<-l.done
		<-done
		if err != failure {
			t.Fatal(err)
		}
	})
}

type recordingExpirationQueue struct {
	domain    string
	claims    int
	completed []completion
}

func (q *recordingExpirationQueue) BackfillCleanupTracking(context.Context, float64) error {
	return nil
}
func (q *recordingExpirationQueue) Claim(context.Context, string, int64, int64) (*repo.ExpirationSweepClaim, error) {
	if q.claims > 0 {
		return nil, nil
	}
	q.claims++
	return &repo.ExpirationSweepClaim{Domain: q.domain, KeyID: "k", Revision: 3}, nil
}
func (q *recordingExpirationQueue) Complete(_ context.Context, _ string, _ int64, c completion) error {
	q.completed = append(q.completed, c)
	return nil
}

func TestUnknownExpirationDomainRetries(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		domain  string
		message string
	}{
		{"other", "Cannot read properties of undefined (reading 'sweepKey')"},
		{"toString", "adapters[claim.domain].sweepKey is not a function"},
		{"constructor", "adapters[claim.domain].sweepKey is not a function"},
		{"__proto__", "adapters[claim.domain].sweepKey is not a function"},
	} {
		t.Run(tc.domain, func(t *testing.T) {
			q := &recordingExpirationQueue{domain: tc.domain}
			var logged [][]any
			r := &Runner{
				queue: q,
				uuid:  func() string { return "token" },
				log:   func(args ...any) { logged = append(logged, args) },
			}
			if err := r.SweepExpirations(t.Context(), 1000); err != nil {
				t.Fatal(err)
			}
			if len(q.completed) != 1 || q.completed[0].Kind != "partial" || q.completed[0].RetryAt != 1000+errorRetryMS {
				t.Fatalf("completions = %+v", q.completed)
			}
			if len(logged) != 1 || logged[0][0] != "[scheduled] "+tc.domain+" expiration failed" || logged[0][1] != "k" {
				t.Fatalf("logs = %#v", logged)
			}
			failure, ok := logged[0][2].(error)
			named, isNamed := failure.(interface{ ErrorName() string })
			if !ok || !isNamed || named.ErrorName() != "TypeError" || failure.Error() != tc.message {
				t.Fatalf("failure = %#v, want %q", logged[0][2], tc.message)
			}
		})
	}
}

func TestErrorText(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		err  error
		want string
	}{
		{errors.New("failed"), "Error: failed"},
		{jsonx.TypeErrorf("bad"), "TypeError: bad"},
		{errors.New(""), "Error"},
		{&catalog.AggregateError{Message: "Upstream scheduled tasks failed", Errors: []error{jsonx.WithCause(errors.New("Scheduled upstream task failed for u"), jsonx.TypeErrorf("invalid data"))}}, "AggregateError: Upstream scheduled tasks failed\n  Error: Scheduled upstream task failed for u (caused by TypeError: invalid data)"},
	} {
		if got := errorText(tc.err); got != tc.want {
			t.Errorf("errorText(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}

type retryDueList struct{ *repo.UpstreamStore }

func (retryDueList) ListEnabledModelsCacheRows(context.Context) ([]*repo.EnabledUpstreamModelsCache, error) {
	return []*repo.EnabledUpstreamModelsCache{{ID: "a", Kind: "custom", Config: jsonx.NewObject(), ModelsCache: repo.UpstreamModelsCacheState{LastError: &repo.UpstreamModelsCacheError{At: 1001 - 60000, FailureCount: 1}}}}, nil
}

func TestRefreshDueDuringMaintenance(t *testing.T) {
	s := scenario{raw: object("registrations", jsonx.NewArray(object("kind", "custom")))}
	prev, err := core.Registry.ReplaceAllBuiltinsForTesting(s.registrations())
	must(t, err)
	defer func() { _, err := core.Registry.ReplaceAllBuiltinsForTesting(prev); must(t, err) }()
	var clock atomic.Int64
	clock.Store(998)
	r := Runner{
		now: func() time.Time { return time.UnixMilli(clock.Add(2)) }, uuid: func() string { return "lease" },
		lease:   testLease{claim: func() (bool, error) { return false, nil }},
		list:    func(context.Context) ([]*repo.StoredUpstream, error) { return nil, nil },
		refresh: &catalog.Refresher{Upstreams: retryDueList{}},
	}
	jobs := 0
	if err := r.RunScheduledMaintenance(t.Context(), nil, func(func()) { jobs++ }, nil); err != nil || jobs != 1 {
		t.Fatalf("jobs=%d err=%v", jobs, err)
	}
}

func TestSessionSweepNeedsLease(t *testing.T) {
	ctx := t.Context()
	db := testDB(t)
	now := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	r := repo.New(db, repo.Options{Now: func() time.Time { return now }})
	expiry := now.Format("2006-01-02T15:04:05.000Z")
	for id, deadline := range map[string]string{"due": expiry, "later": now.Add(time.Second).Format("2006-01-02T15:04:05.000Z")} {
		must(t, r.PasskeyChallenges.Create(ctx, &repo.PasskeyChallenge{ID: id, Kind: "authentication", ExpiresAt: deadline}))
	}
	session, err := r.Sessions.Create(ctx, 1, &expiry)
	must(t, err)
	runner := New(r)
	runner.now = func() time.Time { return now }
	runner.sweepImages = func(context.Context, time.Time) error { return nil }
	check := func(want int) {
		t.Helper()
		must(t, runner.storage(ctx, now.UnixMilli()))
		var n int
		must(t, db.QueryRow("SELECT count(*) FROM sessions WHERE id=?", session.ID).Scan(&n))
		if n != want {
			t.Fatalf("session count = %d, want %d", n, want)
		}
		for id, expected := range map[string]int{"due": want, "later": 1} {
			must(t, db.QueryRow("SELECT count(*) FROM passkey_challenges WHERE id=?", id).Scan(&n))
			if n != expected {
				t.Fatalf("challenge %s count = %d, want %d", id, n, expected)
			}
		}
	}
	claimed, err := r.ScheduledMaintenance.TryClaim(ctx, "other", now.UnixMilli(), now.UnixMilli()-maintenanceClaimTimeoutMS)
	must(t, err)
	if !claimed {
		t.Fatal("expected initial lease")
	}
	check(1)
	must(t, r.ScheduledMaintenance.Release(ctx, "other"))
	check(0)
}
