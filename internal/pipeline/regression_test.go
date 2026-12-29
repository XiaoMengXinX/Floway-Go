package pipeline

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
)

var (
	errRefused = errors.New("waitUntil-refused")
	anyKey     = NewKey[any]("r")
)

func refuseAll(*Task) error { return errRefused }

// compileTerminal returns a pipeline of one terminal with the optional request
// key r and the optional response key r.
func compileTerminal(t testing.TB, execute func(context.Context, Record, *StageScope) (Record, error), steps ...Stage) *Compiled {
	t.Helper()
	compiled, err := Compile(MustCompose(PipelineDef{
		Name: "p", Spaces: []*Space{DefineSpace()},
		Request: Spec{anyKey.Optional()}, Response: Spec{anyKey.Optional()},
		Stages: append(steps, MustTerminal(TerminalDef{
			Name: "t", Request: Spec{anyKey.Optional()}, Response: Spec{anyKey.Optional()}, Execute: execute,
		})),
	}))
	if err != nil {
		t.Fatal(err)
	}
	return compiled
}

// blocked returns a pipeline that waits for release, whatever its context.
func blocked(t testing.TB, release <-chan struct{}) *Compiled {
	return compileTerminal(t, func(context.Context, Record, *StageScope) (Record, error) {
		<-release
		return Record{}, nil
	})
}

func counting[S ProducerScope[S]](t testing.TB, scope S, n int) Stream[int] {
	t.Helper()
	stream, err := NewStream(scope, StreamOptions{}, func(_ context.Context, _ S, yield Yield[int]) error {
		for i := range n {
			yield.Ok(i + 1)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return stream
}

func openOn[T any](t testing.TB, scope Holder, stream Stream[T]) *Reader[T] {
	t.Helper()
	reader, err := stream.Open(scope)
	if err != nil {
		t.Fatal(err)
	}
	return reader
}

func wantError(t testing.TB, err error, want string) {
	t.Helper()
	if err == nil || err.Error() != want {
		t.Errorf("got error %v, want %s", err, want)
	}
}

func TestPanickingWaitUntilIsARefusal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ran := false
		host := NewHost(context.Background(), HostOptions{WaitUntil: func(*Task) error { panic(errRefused) }})
		call := host.Run(compileTerminal(t, func(_ context.Context, _ Record, scope *StageScope) (Record, error) {
			return Record{}, scope.Detach(func(context.Context, any, *Logger) error { ran = true; return nil })
		}), Record{}, nil)
		if _, err := call.Wait(); !errors.Is(err, errRefused) {
			t.Errorf("got %v", err)
		}
		if err := errors.Join(host.Cancel(call), host.Close()); err != nil {
			t.Error(err)
		}
		host.DrainBackground()
		if ran {
			t.Error("the refused worker ran")
		}
	})
}

func TestTransformReportsRefusedDrain(t *testing.T) {
	for name, finish := range map[string]func(*Emitter[int]){
		"end":  (*Emitter[int]).End,
		"fail": func(out *Emitter[int]) { out.Fail(errors.New("item")) },
	} {
		t.Run(name, func(t *testing.T) {
			host := NewHost(context.Background(), HostOptions{WaitUntil: refuseAll})
			stream, err := TransformStream(host, counting(t, &host.Scope, 3), func(value int, out *Emitter[int]) error {
				out.Emit(value)
				finish(out)
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			reader := openOn(t, host, stream)
			if item, ok, err := reader.Next(); item.Value != 1 || !ok || err != nil {
				t.Errorf("first read: %v %v %v", item, ok, err)
			}
			if name == "fail" {
				if item, ok, err := reader.Next(); item.Err == nil || !ok || err != nil {
					t.Errorf("failed item: %v %v %v", item, ok, err)
				}
			}
			if _, _, err := reader.Next(); err != errRefused {
				t.Errorf("last read: %v", err)
			}
			if err := host.Close(); err != nil {
				t.Error(err)
			}
			host.DrainBackground()
		})
	}
}

func TestCloseReturnsRefusal(t *testing.T) {
	release := make(chan struct{})
	host := NewHost(context.Background(), HostOptions{WaitUntil: refuseAll})
	call := host.Run(blocked(t, release), Record{}, nil)
	if err := host.Close(); err != errRefused {
		t.Errorf("got %v", err)
	}
	if err := host.Close(); err != nil {
		t.Errorf("second Close: %v", err)
	}
	close(release)
	host.DrainBackground()
	if _, err := call.Wait(); err != nil {
		t.Error(err)
	}
}

func TestUnopenedDisposalStopsAtRefusal(t *testing.T) {
	for _, async := range []bool{false, true} {
		release := make(chan struct{})
		offered, hookRan := 0, false
		var failures []string
		host := NewHost(context.Background(), HostOptions{
			WaitUntil: func(*Task) error {
				if offered++; offered == 1 {
					return errRefused
				}
				return nil
			},
			OnBackgroundError: func(err error, source BackgroundErrorSource) error {
				failures = append(failures, fmt.Sprint(source, ": ", err))
				return nil
			},
		})
		stream, err := NewStream(&host.Scope, StreamOptions{
			MoveCalls: []*Call{host.Run(blocked(t, release), Record{}, nil)},
			OnDisposeUnopened: func() func() error {
				hookRan = true
				if async {
					return func() error { return nil }
				}
				return nil
			},
		}, func(context.Context, *Scope, Yield[int]) error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		if err := host.Discard(stream); err != nil {
			t.Errorf("Discard: %v", err)
		}
		close(release)
		if err := host.Close(); err != nil {
			t.Error(err)
		}
		host.DrainBackground()
		if hookRan || !slices.Equal(failures, []string{"resource-dispose: waitUntil-refused"}) {
			t.Errorf("hook ran: %v, failures: %q", hookRan, failures)
		}
	}
}

func TestMovedCallsMustNotShareAResource(t *testing.T) {
	host := NewHost(context.Background(), HostOptions{})
	compiled := compileTerminal(t, func(_ context.Context, req Record, scope *StageScope) (Record, error) {
		if _, ok := anyKey.Lookup(req); ok {
			return req, nil
		}
		return NewRecord(anyKey.Of(counting(t, scope, 1))), nil
	})
	first := host.Run(compiled, Record{}, nil)
	res, err := first.Wait()
	if err != nil {
		t.Fatal(err)
	}
	second := host.Run(compiled, res, nil)
	if _, err := second.Wait(); err != nil {
		t.Fatal(err)
	}
	_, err = NewStream(&host.Scope, StreamOptions{MoveCalls: []*Call{first, second}}, func(context.Context, *Scope, Yield[int]) error { return nil })
	wantError(t, err, "Cannot move call: holder does not own unopened custody of its returned resources")
	if err := errors.Join(host.Cancel(first), host.Cancel(second), host.Close()); err != nil {
		t.Error(err)
	}
}

type errorCarrier struct {
	Carry
	Err  error
	Body any
}

func TestAssertionsLookIntoStandardErrors(t *testing.T) {
	host := NewHost(context.Background(), HostOptions{Assertions: AssertAlways})
	stream, stale := counting(t, &host.Scope, 1), counting(t, &host.Scope, 1)
	for name, err := range map[string]error{
		"Errorf":          fmt.Errorf("wrapped: %w", &Thrown{stream}),
		"Errorf of two":   fmt.Errorf("%w, %w", errors.New("a"), &Thrown{stream}),
		"Join":            errors.Join(errors.New("a"), &Thrown{stream}),
		"Errorf and Join": fmt.Errorf("wrapped: %w", errors.Join(&Thrown{stream})),
	} {
		t.Run(name, func(t *testing.T) {
			wantError(t, verifyOutbound(NewRecord(Field{"err", err}), Record{}), `Undeclared resource discovered inside value at key "err"`)
		})
	}
	carrier := &errorCarrier{Err: fmt.Errorf("wrapped: %w", errors.New("inner")), Body: stream}
	if err := CarryResources(carrier, stream); err != nil {
		t.Fatal(err)
	}
	if err := verifyOutbound(NewRecord(Field{"c", carrier}), Record{}); err != nil {
		t.Error(err)
	}
	if err := CarryResources(carrier, stale); err != nil {
		t.Fatal(err)
	}
	wantError(t, verifyOutbound(NewRecord(Field{"c", carrier}), Record{}), `Carried resource not found inside value at key "c"`)
	if err := errors.Join(host.Discard(stream), host.Discard(stale), host.Close()); err != nil {
		t.Error(err)
	}
}

func TestEmitterMisuseStopsTheTransform(t *testing.T) {
	for name, misuse := range map[string]func(*Emitter[int]){
		"emit": func(out *Emitter[int]) { out.Emit(1) },
		"fail": func(out *Emitter[int]) { out.Fail(errRefused) },
		"end":  (*Emitter[int]).End,
	} {
		for _, recovers := range []bool{false, true} {
			host := NewHost(context.Background(), HostOptions{})
			went, seen := false, ""
			stream, err := TransformStream(host, counting(t, &host.Scope, 1), func(value int, out *Emitter[int]) error {
				out.Emit(value)
				out.End()
				if recovers {
					defer func() { seen = fmt.Sprint(recover()) }()
				}
				misuse(out)
				went = true
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			want := "Cannot " + name + " after stream transform has ended"
			item, ok, err := openOn(t, host, stream).Next()
			switch {
			case went:
				t.Errorf("%s: the transform went on", name)
			case !recovers:
				wantError(t, err, want)
			case seen != want || item.Value != 1 || !ok || err != nil:
				t.Errorf("%s: recovered %q, then read %v %v %v", name, seen, item, ok, err)
			}
			_ = host.Close()
			host.DrainBackground()
		}
	}
}

func TestItemTypeMismatchFailsTheStream(t *testing.T) {
	host := NewHost(context.Background(), HostOptions{})
	source := counting(t, &host.Scope, 2)
	stream, _ := AsStream[string](source)
	reader := openOn(t, host, stream)
	_, _, err := reader.Next()
	wantError(t, err, "stream item is int, want string")
	_, _, err = reader.Next()
	wantError(t, err, "Stream has already panicked")
	if err := host.Close(); err != nil {
		t.Errorf("custody was not released: %v", err)
	}
	host.DrainBackground()
}

func TestDrainBackgroundExcludesRefusedCleanup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		reported := make(chan struct{})
		host := NewHost(context.Background(), HostOptions{
			WaitUntil:         refuseAll,
			OnBackgroundError: func(error, BackgroundErrorSource) error { close(reported); return nil },
		})
		stream, err := NewStream(&host.Scope, StreamOptions{}, func(_ context.Context, _ *Scope, yield Yield[int]) error {
			yield.Ok(1)
			<-release
			return errors.New("late")
		})
		if err != nil {
			t.Fatal(err)
		}
		reader := openOn(t, host, stream)
		if _, _, err := reader.Next(); err != nil {
			t.Fatal(err)
		}
		if err := reader.Discard(); err != errRefused {
			t.Errorf("Discard: %v", err)
		}
		if err := host.Close(); err != nil {
			t.Error(err)
		}
		host.DrainBackground()
		close(release)
		<-reported
	})
}

func TestInvalidStagesAndTargets(t *testing.T) {
	empty := func(name string) *Pipeline {
		return MustCompose(PipelineDef{Name: name, Spaces: []*Space{DefineSpace()}, Stages: []Stage{MustTerminal(TerminalDef{Name: name, Response: Spec{}})}})
	}
	dynamic := MustBranch(BranchDef{Name: "b", Dynamic: &BranchEdge{}})
	named := MustBranch(BranchDef{Name: "n", Edges: []BranchEdge{
		{Name: "a", Request: Edge{Needs: Spec{}}}, // replaced, so its error does not matter
		{Name: "z"},
		{Name: "a"},
	}})
	for _, branch := range []*Branch{dynamic, named} {
		_, err := branch.BindFactory(nil)
		wantError(t, err, fmt.Sprintf(`Branch "%s".to() requires a targets object`, branch.Name()))
	}

	for _, stage := range []Stage{nil, (*Step)(nil), (*Terminal)(nil), (*Branch)(nil), (*BoundBranch)(nil), (*Pipeline)(nil), new(Step), new(Terminal), new(Branch), new(BoundBranch), new(Pipeline), struct{ Stage }{}} {
		compose := func(stages ...Stage) error {
			_, err := Compose(PipelineDef{Name: "p", Spaces: []*Space{DefineSpace()}, Stages: stages})
			return err
		}
		wantError(t, compose(stage), `Pipeline "p" final stage must be a valid terminal, bound branch, or pipeline`)
		wantError(t, compose(stage, empty("x")), `Pipeline "p" stages[0] is not a valid step stage`)
	}

	_, err := Compose(PipelineDef{Name: "p", Spaces: []*Space{new(Space)}, Stages: []Stage{empty("x")}})
	wantError(t, err, `Pipeline "p" spaces[0] is not a valid Space created by defineSpace`)
	bad := Targets{{Key: "x", Pipeline: new(Pipeline)}}
	_, err = dynamic.Bind(bad)
	wantError(t, err, `Target "x" on branch "b" must be a Pipeline or a thunk returning a Pipeline`)
	for _, bound := range []*BoundBranch{
		dynamic.MustBind(Targets{{Key: "x", Resolve: func() *Pipeline { return new(Pipeline) }}}),
		dynamic.MustBindFactory(func() Targets { return bad }),
	} {
		_, err = Compile(MustCompose(PipelineDef{Name: "p", Spaces: []*Space{DefineSpace()}, Stages: []Stage{bound}}))
		wantError(t, err, `Branch target "x" on branch "b" in pipeline "p" did not resolve to a Pipeline`)
	}

	targets := Targets{{Key: "a"}, {Key: "z", Pipeline: empty("z")}, {Key: "a", Pipeline: empty("last")}}
	for _, bound := range []*BoundBranch{
		dynamic.MustBind(targets), dynamic.MustBindFactory(func() Targets { return targets }), named.MustBind(targets),
	} {
		compiled, err := Compile(MustCompose(PipelineDef{Name: "root", Spaces: []*Space{DefineSpace()}, Stages: []Stage{bound}}))
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, target := range compiled.targets[compiled.root] {
			got = append(got, target.key+"="+target.pipeline.name)
		}
		if !slices.Equal(got, []string{"a=last", "z=z"}) {
			t.Errorf("targets %q", got)
		}
	}
}

func TestHeadersFromHTTPIsDeterministic(t *testing.T) {
	for range 50 {
		headers := HeadersFromHTTP(http.Header{"x-foo": {"c"}, "X-Foo": {"a", "b"}, "X-FOO": {"0"}})
		if value, _, _ := headers.Get("x-foo"); value != "0, a, b, c" {
			t.Fatalf("got %q", value)
		}
	}
}

// A failed yield has already cleaned up the scope when Go runs defers.
func TestProducerCleansUpAfterItemBehindError(t *testing.T) {
	release := make(chan struct{})
	host := NewHost(context.Background(), HostOptions{})
	var cancelled error
	stream, err := NewStream(&host.Scope, StreamOptions{}, func(_ context.Context, scope *Scope, yield Yield[int]) error {
		call := scope.Run(blocked(t, release), Record{}, nil)
		defer func() { cancelled = scope.Cancel(call) }()
		yield.Err(errRefused)
		yield.Ok(1)
		t.Error("the producer went on")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	reader := openOn(t, host, stream)
	if item, _, err := reader.Next(); item.Err != errRefused || err != nil {
		t.Errorf("got %v %v", item, err)
	}
	_, _, err = reader.Next()
	wantError(t, err, "Stream yielded a value after terminal Err")
	wantError(t, cancelled, "Cannot call cancel on an exited or closed scope")
	close(release)
	if err := host.Close(); err != nil {
		t.Error(err)
	}
	host.DrainBackground()
}

func treeSize(n *cancelNode) int {
	n.host.tree.Lock()
	defer n.host.tree.Unlock()
	size := 0
	var count func(*cancelNode)
	count = func(n *cancelNode) {
		for _, child := range n.children {
			size++
			count(child)
		}
	}
	count(n)
	return size
}

// Only active leases and Done listeners keep finished calls in the tree.
func TestFinishedCallsLeaveTheCancelTree(t *testing.T) {
	pass := MustStep(StepDef{Name: "pass", Execute: func(_ context.Context, req Record, scope *StepScope) (Record, error) {
		return scope.Next(req).Wait()
	}})
	reason := errors.New("client left")
	for name, test := range map[string]struct {
		use    func(ctx context.Context, scope *StageScope) any
		linked int
	}{
		"unused":  {func(context.Context, *StageScope) any { return nil }, 0},
		"polled":  {func(ctx context.Context, _ *StageScope) any { return ctx.Err() }, 0},
		"watched": {func(ctx context.Context, _ *StageScope) any { return ctx.Done() }, 3},
		"stream":  {func(_ context.Context, scope *StageScope) any { return counting(t, scope, 1) }, 3},
	} {
		t.Run(name, func(t *testing.T) {
			external, abort := context.WithCancelCause(context.Background())
			host := NewHost(external, HostOptions{})
			var inner context.Context
			call := host.Run(compileTerminal(t, func(ctx context.Context, _ Record, scope *StageScope) (Record, error) {
				inner = ctx
				return NewRecord(anyKey.Of(test.use(ctx, scope))), nil
			}, pass, pass), Record{}, nil)
			res, err := call.Wait()
			if err != nil {
				t.Fatal(err)
			}
			if got := treeSize(host.state.node); got != test.linked {
				t.Errorf("%d nodes, want %d", got, test.linked)
			}
			if stream, ok := AsStream[int](anyKey.Get(res)); ok {
				if err := host.Discard(stream); err != nil {
					t.Error(err)
				}
				if got := treeSize(host.state.node); got != 0 {
					t.Errorf("%d nodes after the stream was discarded", got)
				}
			}
			if inner.Err() != nil {
				t.Errorf("the context of a completed call ended: %v", inner.Err())
			}
			late, stop := context.WithCancel(inner) // watches from now on
			defer stop()
			abort(reason)
			if name == "unused" || name == "stream" {
				if inner.Err() != nil || late.Err() != nil {
					t.Error("unused continuation inherited an abort after release")
				}
			} else {
				<-late.Done()
				if context.Cause(inner) != reason || context.Cause(late) != reason {
					t.Errorf("causes %v and %v", context.Cause(inner), context.Cause(late))
				}
			}
			if err := errors.Join(host.Cancel(call), host.Close()); err != nil {
				t.Error(err)
			}
			if got := treeSize(host.state.node); got != 0 {
				t.Errorf("%d nodes after Close", got)
			}
		})
	}
}

func TestReleasedContinuationSignal(t *testing.T) {
	pass := MustStep(StepDef{Name: "pass", Execute: func(_ context.Context, req Record, scope *StepScope) (Record, error) {
		return scope.Next(req).Wait()
	}})
	for _, withStream := range []bool{false, true} {
		for _, observed := range []bool{false, true} {
			host := NewHost(context.Background(), HostOptions{})
			var saved *StageScope
			call := host.Run(compileTerminal(t, func(_ context.Context, _ Record, scope *StageScope) (Record, error) {
				saved = scope
				if observed {
					scope.Context()
				}
				if withStream {
					return NewRecord(anyKey.Of(counting(t, scope, 1))), nil
				}
				return Record{}, nil
			}, pass), Record{}, nil)
			res, err := call.Wait()
			if err != nil {
				t.Fatal(err)
			}
			if withStream {
				if err := host.Discard(anyKey.Get(res).(Stream[int])); err != nil {
					t.Fatal(err)
				}
			}
			if err := errors.Join(host.Cancel(call), host.Close()); err != nil {
				t.Error(err)
			}
			var want error
			if observed {
				want = ErrAborted
			}
			if cause := context.Cause(saved.Context()); cause != want {
				t.Errorf("with stream %t, observed %t: cause %v, want %v", withStream, observed, cause, want)
			}
		}
	}
}

func TestRefusedCallsNeedNoCancel(t *testing.T) {
	var ran atomic.Int32
	const refusal = `Undeclared key "bad" introduced during handoff at stage "s" next()`
	retry := MustStep(StepDef{Name: "s", Execute: func(_ context.Context, req Record, scope *StepScope) (Record, error) {
		refused := scope.Next(req.With(Field{"bad", 1}))
		_, err := refused.Wait()
		wantError(t, err, refusal)
		wantError(t, refused.StartErr(), refusal)
		if ran.Load() != 0 {
			t.Error("the refused call ran")
		}
		return scope.Next(req).Wait()
	}})
	host := NewHost(context.Background(), HostOptions{Assertions: AssertAlways})
	compiled := compileTerminal(t, func(context.Context, Record, *StageScope) (Record, error) {
		ran.Add(1)
		return Record{}, nil
	}, retry)
	call := host.Run(compiled, Record{}, nil)
	if _, err := call.Wait(); err != nil {
		t.Error(err)
	}
	if err := host.Cancel(call); err != nil {
		t.Error(err)
	}

	refused := host.Run(nil, Record{}, nil)
	_, err := refused.Wait()
	wantError(t, err, "run() expects a CompiledPipeline created by compile")
	if err := host.Cancel(refused); err != nil {
		t.Errorf("Cancel: %v", err)
	}
	_, err = NewStream(&host.Scope, StreamOptions{MoveCalls: []*Call{refused}}, func(context.Context, *Scope, Yield[int]) error { return nil })
	wantError(t, err, "Invalid or already-cancelled call passed to createScopedResource moveCalls")

	// The resources of a refused request stay with the caller.
	stream := counting(t, &host.Scope, 1)
	_, err = host.Run(compiled, NewRecord(anyKey.Of(stream), Field{"bad", 1}), nil).Wait()
	if err == nil || !strings.HasPrefix(err.Error(), `Undeclared key "bad"`) {
		t.Errorf("got %v", err)
	}
	if err := errors.Join(host.Discard(stream), host.Close()); err != nil {
		t.Error(err)
	}
}

func TestHeaderFinalSigma(t *testing.T) {
	t.Parallel()
	for _, gap := range []string{strings.Repeat("'", 31), strings.Repeat("\u0301", 80), strings.Repeat("’", 90)} {
		for _, test := range []struct{ name, lower string }{
			{"AΣ" + gap + "B", "aσ" + gap + "b"},
			{"AΣ" + gap + "1", "aς" + gap + "1"},
			{"A" + gap + "Σ", "a" + gap + "ς"},
			{"Σ" + gap + "Σ", "σ" + gap + "ς"},
		} {
			headers := Headers{Plain(test.name, "a")}
			if !headers.Has(test.lower) {
				t.Errorf("%q does not match %q", test.name, test.lower)
			}
		}
	}
}
