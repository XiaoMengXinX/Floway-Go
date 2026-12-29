package pipeline_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"weak"

	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
)

var (
	in   = pipeline.NewKey[any]("in")
	out  = pipeline.NewKey[any]("out")
	void = pipeline.Record{}
)

type (
	stageScope = *pipeline.StageScope
	stepScope  = *pipeline.StepScope
	hostScope  = *pipeline.Scope
	yieldInt   = pipeline.Yield[int]
)

func reply(value any) pipeline.Record { return pipeline.NewRecord(out.Of(value)) }

// terminal compiles steps in front of a terminal with the given behavior.
func terminal(t testing.TB, execute func(context.Context, pipeline.Record, stageScope) (pipeline.Record, error), steps ...pipeline.Stage) *pipeline.Compiled {
	t.Helper()
	last := pipeline.MustTerminal(pipeline.TerminalDef{
		Name: "terminal", Request: pipeline.Spec{in.Optional()}, Response: pipeline.Spec{out.Required()}, Execute: execute,
	})
	compiled, err := pipeline.Compile(pipeline.MustCompose(pipeline.PipelineDef{
		Name: "test", Spaces: []*pipeline.Space{space},
		Request: pipeline.Spec{in.Optional()}, Response: pipeline.Spec{out.Required()},
		Stages: append(steps, last),
	}))
	if err != nil {
		t.Fatal(err)
	}
	return compiled
}

// step may replace the response key or answer by itself.
func step(name string, execute func(context.Context, pipeline.Record, stepScope) (pipeline.Record, error)) *pipeline.Step {
	return pipeline.MustStep(pipeline.StepDef{
		Name: name, Execute: execute,
		Response: pipeline.Edge{Provides: pipeline.Spec{out.Required()}}, ShortCircuit: pipeline.Spec{out.Required()},
	})
}

// testHost collects background failures. finish closes it and fails the test for
// anything not cleaned up.
type testHost struct {
	*pipeline.Host
	t        testing.TB
	mu       sync.Mutex
	failures []error
}

func newTestHost(t testing.TB, ctx context.Context, options pipeline.HostOptions) *testHost {
	h := &testHost{t: t}
	options.OnBackgroundError = func(err error, _ pipeline.BackgroundErrorSource) error {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.failures = append(h.failures, err)
		return nil
	}
	h.Host = pipeline.NewHost(ctx, options)
	return h
}

func (h *testHost) finish(wantFailures ...error) {
	h.t.Helper()
	if err := h.Close(); err != nil {
		h.t.Errorf("Close: %v", err)
	}
	h.DrainBackground()
	h.mu.Lock()
	defer h.mu.Unlock()
	if !slices.EqualFunc(h.failures, wantFailures, errors.Is) {
		h.t.Errorf("background failures %v, want %v", h.failures, wantFailures)
	}
}

func check(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// One producer scope serves several goroutines at once, as in a WebSocket
// connection that reads and writes concurrently.
func TestScopeIsSharedByGoroutines(t *testing.T) {
	var opened, disposed, detached atomic.Int64
	streaming := terminal(t, func(_ context.Context, _ pipeline.Record, scope stageScope) (pipeline.Record, error) {
		opened.Add(1)
		stream, err := pipeline.NewStream(scope, pipeline.StreamOptions{
			OnDisposeUnopened: func() func() error { disposed.Add(1); return nil },
		}, func(_ context.Context, _ stageScope, yield yieldInt) error {
			defer disposed.Add(1)
			for i := range 3 {
				yield.Ok(i)
			}
			return nil
		})
		return reply(stream), err
	})
	outer := terminal(t, func(_ context.Context, _ pipeline.Record, scope stageScope) (pipeline.Record, error) {
		stream, err := pipeline.NewStream(scope, pipeline.StreamOptions{}, func(_ context.Context, scope stageScope, yield yieldInt) error {
			var group sync.WaitGroup
			for worker := range 8 {
				group.Go(func() {
					for round := range 40 {
						if err := scope.Detach(func(context.Context, any, *pipeline.Logger) error { detached.Add(1); return nil }); err != nil {
							t.Error(err)
						}
						call := scope.Run(streaming, void, nil)
						if (worker+round)%4 == 0 { // races with the completion
							if err := scope.Cancel(call); err != nil {
								t.Error(err)
							}
							continue
						}
						res, err := call.Wait()
						if err != nil {
							t.Error(err)
							return
						}
						inner, _ := pipeline.AsStream[int](out.Get(res))
						switch (worker + round) % 4 {
						case 1:
							err = scope.Discard(inner)
						case 2:
							var reader *pipeline.Reader[int]
							if reader, err = inner.Open(scope); err == nil {
								_, _, err = reader.Next()
							}
						}
						if err := errors.Join(err, scope.Cancel(call)); err != nil {
							t.Error(err)
						}
					}
				})
			}
			group.Wait()
			yield.Ok(1)
			return nil
		})
		return reply(stream), err
	})

	host := newTestHost(t, t.Context(), pipeline.HostOptions{})
	call := host.Run(outer, void, nil)
	res, err := call.Wait()
	check(t, err)
	stream, _ := pipeline.AsStream[int](out.Get(res))
	reader, err := stream.Open(host)
	check(t, err)
	for _, err := range reader.All() {
		check(t, err)
	}
	check(t, host.Cancel(call))
	host.finish()
	if opened.Load() != 320 || disposed.Load() != 320 || detached.Load() != 320 {
		t.Errorf("%d streams, %d disposed, %d workers; want 320 each", opened.Load(), disposed.Load(), detached.Load())
	}
}

// Whichever of completion, cancellation and Close comes first, the stream of a
// response is disposed exactly once.
func TestCancelRacesWithCompletion(t *testing.T) {
	var disposed atomic.Int64
	compiled := terminal(t, func(_ context.Context, _ pipeline.Record, scope stageScope) (pipeline.Record, error) {
		stream, err := pipeline.NewStream(scope, pipeline.StreamOptions{
			OnDisposeUnopened: func() func() error { disposed.Add(1); return nil },
		}, func(context.Context, stageScope, yieldInt) error { return nil })
		return reply(stream), err
	}, step("pass", func(_ context.Context, req pipeline.Record, scope stepScope) (pipeline.Record, error) {
		return scope.Next(req).Wait()
	}))
	const rounds = 500
	for round := range rounds {
		host := newTestHost(t, t.Context(), pipeline.HostOptions{})
		call := host.Run(compiled, void, nil)
		for range round % 7 {
			runtime.Gosched()
		}
		if round%2 == 0 {
			check(t, host.Cancel(call))
			host.finish()
			continue
		}
		if err := host.Close(); err == nil || err.Error() != "Host closed with 1 uncancelled run(s)" {
			t.Fatalf("Close: %v", err)
		}
		host.DrainBackground()
	}
	if disposed.Load() != rounds {
		t.Errorf("%d of %d streams disposed", disposed.Load(), rounds)
	}
}

func TestDiscardRacesWithReads(t *testing.T) {
	for range 300 {
		host := newTestHost(t, t.Context(), pipeline.HostOptions{})
		var produced atomic.Int64
		stream, err := pipeline.NewStream(&host.Scope, pipeline.StreamOptions{}, func(_ context.Context, _ hostScope, yield yieldInt) error {
			for i := range 20 {
				yield.Ok(i)
				produced.Add(1)
			}
			return nil
		})
		check(t, err)
		reader, err := stream.Open(host)
		check(t, err)
		first := reader.Start()
		var group sync.WaitGroup
		for range 3 {
			group.Go(func() {
				for last := -1; ; {
					item, ok, err := reader.Next()
					if err != nil {
						if err.Error() != "Cannot read from StreamReader: custody has ended" {
							t.Error(err)
						}
						return
					}
					if !ok {
						return
					}
					if item.Value <= last {
						t.Errorf("item %d after %d", item.Value, last)
					}
					last = item.Value
				}
			})
		}
		group.Go(func() {
			if err := reader.Discard(); err != nil {
				t.Error(err)
			}
		})
		group.Wait()
		if item, ok, err := first.Wait(); item.Value != 0 || !ok || err != nil {
			t.Fatalf("a read requested before Discard got %v %v %v", item, ok, err)
		}
		host.finish()
		if produced.Load() != 20 {
			t.Fatalf("the producer stopped after %d items", produced.Load())
		}
	}
}

func TestParallelNextCalls(t *testing.T) {
	fan := step("fan", func(_ context.Context, req pipeline.Record, scope stepScope) (pipeline.Record, error) {
		calls := make([]*pipeline.Call, 16)
		var group sync.WaitGroup
		for i := range calls {
			group.Go(func() { calls[i] = scope.Next(req.With(in.Of(req))) })
		}
		group.Wait()
		return calls[7].Wait() // the others are left pending
	})
	compiled := terminal(t, func(ctx context.Context, _ pipeline.Record, _ stageScope) (pipeline.Record, error) {
		return reply(1), nil
	}, step("cancel", func(_ context.Context, req pipeline.Record, scope stepScope) (pipeline.Record, error) {
		call := scope.Next(req)
		_, err := call.Wait()
		return reply(err), scope.Cancel(call)
	}), fan)
	host := newTestHost(t, t.Context(), pipeline.HostOptions{Assertions: pipeline.AssertNever})
	call := host.Run(compiled, void, nil)
	res, err := call.Wait()
	check(t, err)
	failure, _ := out.Get(res).(error)
	if failure == nil || !strings.HasPrefix(failure.Error(), `Stage "fan" exited with `) {
		t.Errorf("fan ended with %v", failure)
	}
	check(t, host.Cancel(call))
	host.finish()
}

func TestAbortReachesDerivedContexts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		external, abort := context.WithCancelCause(context.Background())
		reason := errors.New("client left")
		started := make(chan struct{})
		compiled := terminal(t, func(ctx context.Context, _ pipeline.Record, _ stageScope) (pipeline.Record, error) {
			derived, cancel := context.WithTimeout(ctx, time.Hour)
			defer cancel()
			close(started)
			<-derived.Done()
			return reply(context.Cause(derived)), nil
		})
		host := newTestHost(t, external, pipeline.HostOptions{})
		call := host.Run(compiled, void, nil)
		<-started
		abort(reason)
		res, err := call.Wait()
		check(t, err)
		if got := out.Get(res); got != reason {
			t.Errorf("cause %v, want %v", got, reason)
		}
		check(t, host.Cancel(call))
		host.finish()
	})
}

// Every signal below an aborted context shows the abort as soon as the function
// that caused it returns.
func TestAbortIsVisibleImmediately(t *testing.T) {
	for _, external := range []bool{true, false} {
		ctx, abort := context.WithCancelCause(context.Background())
		reason := errors.New("reason")
		signals := make(chan context.Context, 2)
		compiled := terminal(t, func(ctx context.Context, _ pipeline.Record, _ stageScope) (pipeline.Record, error) {
			signals <- ctx
			<-ctx.Done()
			return reply(nil), nil
		}, step("outer", func(ctx context.Context, req pipeline.Record, scope stepScope) (pipeline.Record, error) {
			signals <- ctx
			return scope.Next(req).Wait()
		}))
		host := newTestHost(t, ctx, pipeline.HostOptions{})
		call := host.Run(compiled, void, nil)
		outer, inner := <-signals, <-signals
		if external {
			abort(reason)
		} else {
			reason = pipeline.ErrAborted
			check(t, host.Cancel(call))
		}
		for _, signal := range []context.Context{outer, inner} {
			if signal.Err() == nil || context.Cause(signal) != reason {
				t.Errorf("err %v, cause %v; want cause %v", signal.Err(), context.Cause(signal), reason)
			}
		}
		if external {
			_, err := call.Wait()
			check(t, err)
			check(t, host.Cancel(call))
		}
		host.finish()
		abort(nil)
	}
}

// A keep-alive loop waits for one read across many ticks and gives it up on
// abort, which unblocks the producer through its context.
func TestPendingReadSurvivesTicks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		compiled := terminal(t, func(_ context.Context, _ pipeline.Record, scope stageScope) (pipeline.Record, error) {
			source, err := pipeline.NewStream(scope, pipeline.StreamOptions{}, func(ctx context.Context, _ stageScope, yield yieldInt) error {
				time.Sleep(40 * time.Second)
				yield.Ok(1)
				<-ctx.Done()
				yield.Err(context.Cause(ctx))
				return nil
			})
			if err != nil {
				return void, err
			}
			stream, err := pipeline.NewStream(scope, pipeline.StreamOptions{MoveResources: []pipeline.Resource{source}},
				func(ctx context.Context, scope stageScope, yield yieldInt) error {
					reader, err := source.Open(scope)
					if err != nil {
						return err
					}
					defer reader.Discard()
					pending := reader.Start()
					for {
						select {
						case <-pending.Done():
							item, ok, err := pending.Wait()
							if err != nil || !ok {
								return err
							}
							yield(item)
							pending = reader.Start()
						case <-time.After(15 * time.Second):
							yield.Ok(0)
						case <-ctx.Done():
							return nil
						}
					}
				})
			return reply(stream), err
		})
		host := newTestHost(t, t.Context(), pipeline.HostOptions{})
		call := host.Run(compiled, void, nil)
		res, err := call.Wait()
		check(t, err)
		stream, _ := pipeline.AsStream[int](out.Get(res))
		reader, err := stream.Open(host)
		check(t, err)
		var got []int
		for range 4 {
			item, _, err := reader.Next()
			check(t, err)
			got = append(got, item.Value)
		}
		if want := []int{0, 0, 1, 0}; !slices.Equal(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
		last := reader.Start()
		check(t, host.Cancel(call))
		check(t, reader.Discard())
		// The loop may notice the abort itself or be told by its source first.
		if item, ok, err := last.Wait(); err != nil || ok && item.Err != pipeline.ErrAborted {
			t.Errorf("after the abort: %v %v %v", item, ok, err)
		}
		host.finish()
	})
}

// The clean-up code of a producer runs however the stream ends.
func TestProducerCleanup(t *testing.T) {
	broken := errors.New("broken")
	const afterErr = "Stream yielded a value after terminal Err"
	for name, test := range map[string]struct {
		produce func(yield yieldInt) error
		reads   int
		want    string // the outcome of the last read
	}{
		"end":                 {func(yield yieldInt) error { yield.Ok(1); return nil }, 2, "end"},
		"error item":          {func(yield yieldInt) error { yield.Err(broken); return nil }, 1, "item broken"},
		"error":               {func(yieldInt) error { return broken }, 1, "error broken"},
		"panic":               {func(yieldInt) error { panic(broken) }, 1, "error broken"},
		"item after an error": {func(yield yieldInt) error { yield.Err(broken); yield.Ok(1); return nil }, 2, "error " + afterErr},
		"goroutine exit":      {func(yieldInt) error { runtime.Goexit(); return nil }, 1, "error goroutine exited"},
		"discard":             {func(yield yieldInt) error { yield.Ok(1); yield.Ok(2); return nil }, 1, "item <nil>"},
	} {
		t.Run(name, func(t *testing.T) {
			host := newTestHost(t, t.Context(), pipeline.HostOptions{})
			cleaned := false
			stream, err := pipeline.NewStream(&host.Scope, pipeline.StreamOptions{}, func(_ context.Context, _ hostScope, yield yieldInt) error {
				defer func() { cleaned = true }()
				return test.produce(yield)
			})
			check(t, err)
			reader, err := stream.Open(host)
			check(t, err)
			got := ""
			for range test.reads {
				item, ok, err := reader.Next()
				switch {
				case err != nil:
					got = fmt.Sprint("error ", err)
				case !ok:
					got = "end"
				default:
					got = fmt.Sprint("item ", item.Err)
				}
			}
			if got != test.want {
				t.Errorf("got %q, want %q", got, test.want)
			}
			check(t, reader.Discard())
			host.finish()
			if !cleaned {
				t.Error("deferred functions did not run")
			}
		})
	}
}

func TestPanicsBecomeErrors(t *testing.T) {
	cause := errors.New("cause")
	host := newTestHost(t, t.Context(), pipeline.HostOptions{})
	stage := host.Run(terminal(t, func(context.Context, pipeline.Record, stageScope) (pipeline.Record, error) { panic(cause) }), void, nil)
	_, err := stage.Wait()
	var failure *pipeline.PanicError
	if !errors.As(err, &failure) || !errors.Is(err, cause) || !strings.Contains(string(failure.Stack), "TestPanicsBecomeErrors") {
		t.Errorf("stage panic gives %v", err)
	}
	check(t, host.Cancel(stage))

	worker := host.Run(terminal(t, func(_ context.Context, _ pipeline.Record, scope stageScope) (pipeline.Record, error) {
		return reply(nil), scope.Detach(func(context.Context, any, *pipeline.Logger) error { panic(cause) })
	}), void, nil)
	_, err = worker.Wait()
	check(t, err)
	check(t, host.Cancel(worker))

	stream, err := pipeline.NewStream(&host.Scope, pipeline.StreamOptions{OnDisposeUnopened: func() func() error { panic(cause) }},
		func(context.Context, hostScope, yieldInt) error { return nil })
	check(t, err)
	check(t, host.Discard(stream))
	host.finish(cause, cause)
}

// A refused WaitUntil makes the stage fail while it ends. The call it was about
// to pass on must not stay behind.
func TestRefusedCleanupAtStageExit(t *testing.T) {
	refused := errors.New("platform is shutting down")
	var disposed atomic.Bool
	var continuation context.Context
	compiled := terminal(t, func(ctx context.Context, _ pipeline.Record, scope stageScope) (pipeline.Record, error) {
		continuation = ctx
		stream, err := pipeline.NewStream(scope, pipeline.StreamOptions{
			OnDisposeUnopened: func() func() error { disposed.Store(true); return nil },
		}, func(context.Context, stageScope, yieldInt) error { return nil })
		return reply(stream), err
	}, step("settle", func(_ context.Context, req pipeline.Record, scope stepScope) (pipeline.Record, error) {
		failing, err := pipeline.NewStream(scope, pipeline.StreamOptions{}, func(_ context.Context, _ stepScope, yield yieldInt) error {
			yield.Err(io.ErrUnexpectedEOF)
			return nil
		})
		if err != nil {
			return void, err
		}
		reader, err := failing.Open(scope)
		if err != nil {
			return void, err
		}
		if _, _, err := reader.Next(); err != nil {
			return void, err
		}
		return scope.Next(req).Wait()
	}))
	host := newTestHost(t, t.Context(), pipeline.HostOptions{WaitUntil: func(*pipeline.Task) error { return refused }})
	call := host.Run(compiled, void, nil)
	if _, err := call.Wait(); err != refused {
		t.Errorf("got %v, want %v", err, refused)
	}
	if context.Cause(continuation) != pipeline.ErrAborted {
		t.Error("the continuation was not aborted")
	}
	if !disposed.Load() {
		t.Error("the stream of the continuation was not disposed")
	}
	check(t, host.Cancel(call))
	host.finish()
}

func TestDrainBackgroundWaitsForNestedWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		done := false
		inner := terminal(t, func(_ context.Context, _ pipeline.Record, scope stageScope) (pipeline.Record, error) {
			return reply(nil), scope.Detach(func(ctx context.Context, _ any, _ *pipeline.Logger) error {
				time.Sleep(time.Second)
				done = ctx.Err() == nil
				return nil
			})
		})
		ctx, abort := context.WithCancel(context.Background())
		host := newTestHost(t, ctx, pipeline.HostOptions{})
		// The producer starts more work while it is being drained.
		stream, err := pipeline.NewStream(&host.Scope, pipeline.StreamOptions{}, func(_ context.Context, scope hostScope, yield yieldInt) error {
			yield.Ok(1)
			time.Sleep(time.Second)
			call := scope.Run(inner, void, nil)
			_, err := call.Wait()
			return errors.Join(err, scope.Cancel(call))
		})
		check(t, err)
		reader, err := stream.Open(host)
		check(t, err)
		_, _, err = reader.Next()
		check(t, err)
		check(t, reader.Discard())
		abort()
		host.finish()
		if !done {
			t.Error("DrainBackground returned early, or the worker saw the abort")
		}
	})
}

// While a stage waits or streams, nothing of the framework keeps the request.
func TestRequestIsCollectable(t *testing.T) {
	type payload struct{ data [1 << 20]byte }
	waiting, release := make(chan struct{}), make(chan struct{})
	compiled := terminal(t, func(_ context.Context, _ pipeline.Record, scope stageScope) (pipeline.Record, error) {
		close(waiting)
		<-release
		stream, err := pipeline.NewStream(scope, pipeline.StreamOptions{}, func(context.Context, stageScope, yieldInt) error { return nil })
		return reply(stream), err
	}, step("outer", func(_ context.Context, req pipeline.Record, scope stepScope) (pipeline.Record, error) {
		return scope.Next(req).Wait()
	}))
	host := newTestHost(t, t.Context(), pipeline.HostOptions{Assertions: pipeline.AssertNever})
	run := func() (*pipeline.Call, weak.Pointer[payload]) {
		value := new(payload)
		return host.Run(compiled, pipeline.NewRecord(in.Of(value)), nil), weak.Make(value)
	}
	call, value := run()
	<-waiting
	runtime.GC()
	runtime.GC()
	if value.Value() != nil {
		t.Error("the payload is still reachable")
	}
	close(release)
	_, err := call.Wait()
	check(t, err)
	check(t, host.Cancel(call))
	host.finish()
}

// Executions keep the targets they started with when the registry changes.
func TestSnapshotsCoexist(t *testing.T) {
	target := func(answer string) *pipeline.Pipeline {
		return pipeline.MustCompose(pipeline.PipelineDef{
			Name: answer, Spaces: []*pipeline.Space{space}, Response: pipeline.Spec{out.Required()},
			Stages: []pipeline.Stage{pipeline.MustTerminal(pipeline.TerminalDef{
				Name: answer, Response: pipeline.Spec{out.Required()},
				Execute: func(context.Context, pipeline.Record, stageScope) (pipeline.Record, error) { return reply(answer), nil },
			})},
		})
	}
	registry := pipeline.Targets{{Key: "a", Pipeline: target("old")}}
	hold := make(chan struct{})
	dispatch := pipeline.MustBranch(pipeline.BranchDef{
		Name: "dispatch", Dynamic: &pipeline.BranchEdge{Response: pipeline.Edge{Provides: pipeline.Spec{out.Required()}}},
		Execute: func(_ context.Context, req pipeline.Record, scope *pipeline.BranchScope) (pipeline.Record, error) {
			<-hold
			res, err := scope.To("a", req).Wait()
			if err != nil {
				return res, err
			}
			return res.With(out.Of(fmt.Sprint(out.Get(res), scope.TargetKeys(), scope.HasTarget("b")))), nil
		},
	})
	route := pipeline.MustCompose(pipeline.PipelineDef{
		Name: "route", Spaces: []*pipeline.Space{space}, Response: pipeline.Spec{out.Required()},
		Stages: []pipeline.Stage{dispatch.MustBindFactory(func() pipeline.Targets { return registry })},
	})
	host := newTestHost(t, t.Context(), pipeline.HostOptions{})
	var calls []*pipeline.Call
	for _, next := range []pipeline.Targets{registry, {{Key: "b", Pipeline: target("b")}, {Key: "a", Pipeline: target("new")}}} {
		registry = next
		compiled, err := pipeline.Compile(route)
		check(t, err)
		calls = append(calls, host.Run(compiled, void, nil))
	}
	close(hold)
	for i, want := range []string{"old[a] false", "new[b a] true"} {
		res, err := calls[i].Wait()
		check(t, err)
		if got := out.Get(res); got != want {
			t.Errorf("got %v, want %v", got, want)
		}
		check(t, host.Cancel(calls[i]))
	}
	host.finish()
}

func TestStreamOfAnotherItemType(t *testing.T) {
	host := newTestHost(t, t.Context(), pipeline.HostOptions{})
	source, err := pipeline.NewStream(&host.Scope, pipeline.StreamOptions{}, func(_ context.Context, _ hostScope, yield pipeline.Yield[any]) error {
		yield.Ok("text")
		yield.Ok(1)
		return nil
	})
	check(t, err)
	stream, ok := pipeline.AsStream[string](source)
	if !ok {
		t.Fatal("not a stream")
	}
	reader, err := stream.Open(host)
	check(t, err)
	if item, ok, err := reader.Next(); item.Value != "text" || !ok || err != nil {
		t.Errorf("got %v %v %v", item, ok, err)
	}
	if _, ok, err := reader.Next(); ok || err == nil || err.Error() != "stream item is int, want string" {
		t.Errorf("got %v %v", ok, err)
	}
	check(t, reader.Discard())
	host.finish()
}

func TestTransformMisuseOutranksItsError(t *testing.T) {
	host := newTestHost(t, t.Context(), pipeline.HostOptions{})
	source, err := pipeline.NewStream(&host.Scope, pipeline.StreamOptions{}, func(_ context.Context, _ hostScope, yield yieldInt) error {
		yield.Ok(1)
		return nil
	})
	check(t, err)
	stream, err := pipeline.TransformStream(host, source, func(value int, out *pipeline.Emitter[int]) error {
		out.End()
		out.Emit(value)
		return errors.New("later")
	})
	check(t, err)
	reader, err := stream.Open(host)
	check(t, err)
	if _, _, err := reader.Next(); err == nil || err.Error() != "Cannot emit after stream transform has ended" {
		t.Errorf("got %v", err)
	}
	host.finish()
}

// Assertion mode finds streams inside ordinary Go values, however deep.
func TestUndeclaredStreamInGoValues(t *testing.T) {
	type node struct {
		next  *node
		value any
	}
	for name, wrap := range map[string]func(any) any{
		"struct":  func(v any) any { return struct{ Body any }{v} },
		"pointer": func(v any) any { return &node{value: v} },
		"cycle":   func(v any) any { n := &node{value: v}; n.next = n; return n },
		"map":     func(v any) any { return map[string][]any{"a": {1, v}} },
	} {
		t.Run(name, func(t *testing.T) {
			compiled := terminal(t, func(_ context.Context, _ pipeline.Record, scope stageScope) (pipeline.Record, error) {
				stream, err := pipeline.NewStream(scope, pipeline.StreamOptions{}, func(context.Context, stageScope, yieldInt) error { return nil })
				return reply(wrap(stream)), err
			})
			host := newTestHost(t, t.Context(), pipeline.HostOptions{})
			call := host.Run(compiled, void, nil)
			if _, err := call.Wait(); err == nil || err.Error() != `Undeclared resource discovered inside value at key "out"` {
				t.Errorf("got %v", err)
			}
			check(t, host.Cancel(call))
			host.finish()
		})
	}
}
