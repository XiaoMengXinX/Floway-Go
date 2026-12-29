package core_test

import (
	"context"
	"errors"
	"math"
	"testing"
	"testing/synctest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func TestOAuthOptionalHooks(t *testing.T) {
	t.Parallel()
	mintErr := errors.New("mint")
	old, updated, access := "old", "updated", "access"
	src := core.OAuthTokenSource[string, string, string]{
		Load: func(context.Context) (account, error) { return account{RefreshToken: &old}, nil },
		Mint: func(context.Context, string, account) (string, error) { return "", mintErr },
	}
	if _, err := core.ResolveOAuthAccessToken(t.Context(), src); err != mintErr {
		t.Fatalf("mint: %v", err)
	}
	src.IsRefreshRaceError = func(e error) bool { return e == mintErr }
	src.LoadForRecovery = func(context.Context) (*account, error) {
		return &account{Active: true, RefreshToken: &updated, AccessToken: &access, AccessTokenUsable: true}, nil
	}
	got, err := core.ResolveOAuthAccessToken(t.Context(), src)
	if err != nil || got != (token{Entry: access}) {
		t.Fatalf("recovery: %+v %v", got, err)
	}
}

func TestOAuthTimeoutPresence(t *testing.T) {
	for _, tc := range []struct {
		name     string
		registry *core.OAuthFlightRegistry
		flight   bool
	}{
		{"registry", core.NewOAuthFlightRegistryWithTimeout(0), false},
		{"flight", core.NewOAuthFlightRegistry(time.Second), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				finished := make(chan struct{})
				flight := core.OAuthFlight[string]{
					TimeoutSet: tc.flight,
					Execute: func(context.Context) (string, error) {
						defer close(finished)
						time.Sleep(15 * time.Millisecond)
						return "late", nil
					},
				}
				_, err := core.RunSingleFlight(t.Context(), tc.registry, flight)
				<-finished
				var timeout *core.OAuthRefreshTimeoutError
				if !errors.As(err, &timeout) || timeout.TimeoutMs != 0 {
					t.Fatalf("want zero timeout, got %v", err)
				}
			})
		})
	}
}

func TestOAuthSettledSignal(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		caller, cancel := context.WithCancelCause(t.Context())
		defer cancel(nil)
		ctx, err := core.RunSingleFlight(caller, core.NewOAuthFlightRegistry(0), core.OAuthFlight[context.Context]{
			Execute: func(ctx context.Context) (context.Context, error) { return ctx, nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(16 * time.Second)
		if ctx.Err() != nil {
			t.Fatal(context.Cause(ctx))
		}
		stop := errors.New("caller gone")
		cancel(stop)
		if context.Cause(ctx) != stop {
			t.Errorf("caller cancellation: %v", context.Cause(ctx))
		}
	})
}

type recordFunc func(shared.MetricSample) error

func (f recordFunc) Record(_ context.Context, _ string, s shared.MetricSample) error { return f(s) }

func observation(name string, value float64) shared.MetricObservation {
	return shared.MetricObservation{MetricIdentity: shared.MetricIdentity{Name: name, Labels: jsonx.NewObject()}, Value: value}
}

func TestConcurrentMetricSubmission(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)
		started := make(chan struct{})
		failure := errors.New("b")
		sink := recordFunc(func(s shared.MetricSample) error {
			if s.Name == "a" {
				close(started)
				<-release
				return nil
			}
			<-started
			return failure
		})
		repo := &core.RuntimeRepo{Metrics: sink}
		got := make(chan error, 1)
		go func() {
			got <- core.RecordUpstreamMetrics(t.Context(), repo, "u", []shared.MetricObservation{observation("a", 1), observation("b", 2)}, 1)
		}()
		synctest.Wait()
		select {
		case err := <-got:
			if err != failure {
				t.Fatal(err)
			}
		default:
			t.Fatal("blocked on earlier write")
		}
	})
}

type immediateRecorder struct{ recordFunc }

func (s immediateRecorder) RecordAsync(_ context.Context, _ string, m shared.MetricSample, done func(error)) {
	done(s.recordFunc(m))
}

func TestMetricRejectionPriority(t *testing.T) {
	for _, mode := range []string{"record", "async"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				calls := make(chan string, 2)
				sink := recordFunc(func(s shared.MetricSample) error { calls <- s.Name; return errors.New("store") })
				repo := &core.RuntimeRepo{Metrics: sink}
				if mode == "async" {
					repo.Metrics = immediateRecorder{sink}
				}
				err := core.RecordUpstreamMetrics(t.Context(), repo, "u", []shared.MetricObservation{observation("first", 0), observation("second", math.NaN())}, 0)
				if err == nil || err.Error() != "Invalid upstream metric observation" {
					t.Fatalf("priority: %v", err)
				}
				bad := observation("third", 1)
				bad.Labels = nil
				err = core.RecordUpstreamMetrics(t.Context(), repo, "u", []shared.MetricObservation{bad}, 0)
				if err == nil || err.Error() != "Upstream metric labels must be an object" {
					t.Fatalf("labels: %v", err)
				}
				synctest.Wait()
				if len(calls) != 1 || <-calls != "first" {
					t.Fatal("unexpected writes")
				}
			})
		})
	}
}

func TestServiceDefaults(t *testing.T) {
	t.Parallel()
	if got := core.NewOAuthTokenRateLimitError(core.OAuthTokenRateLimitError{StatusSet: true}); got.Status != 0 {
		t.Fatal(got.Status)
	}
	response := &core.ModelsResponse{Status: 400, Body: "{}"}
	if got := core.NewModelsUnavailableError(response, nil, nil).DisplayResponse; got == nil || got.Status != 400 || got.Body != "{}" {
		t.Fatalf("display: %+v", got)
	}
	task := core.ScheduledTask{Fetcher: func(context.Context, *shared.UpstreamRecord) (httpx.Fetcher, error) {
		return nil, errors.New("unexpected fetch")
	}}
	if err := core.RunScheduledUsageRefresh(t.Context(), &shared.UpstreamRecord{Enabled: true, UsageRefreshIntervalMinutes: math.NaN()}, task, nil, nil); err != nil {
		t.Fatal(err)
	}
}

func TestInterruptHandlerIdentity(t *testing.T) {
	t.Parallel()
	var c core.GracefulInterruptController
	handler := func(core.InterruptCallbacks) {}
	off := c.Register(handler)
	c.Register(handler)
	off()
	if c.Trigger(core.InterruptCallbacks{}) {
		t.Error("same handler still installed")
	}
	makeHandler := func(i int) core.InterruptHandler {
		return func(core.InterruptCallbacks) {
			if i != 2 {
				t.Error("old closure")
			}
		}
	}
	off = c.Register(makeHandler(1))
	c.Register(makeHandler(2))
	off()
	if !c.Trigger(core.InterruptCallbacks{}) {
		t.Error("distinct closure unregistered")
	}
}
