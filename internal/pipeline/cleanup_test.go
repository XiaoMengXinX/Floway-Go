package pipeline

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
)

func TestInvalidHandlesLeaveHostUsable(t *testing.T) {
	host := NewHost(context.Background(), HostOptions{})
	var stream *Stream[int]
	wantError(t, host.Discard(stream), "Invalid Resource passed to discard")
	wrapped := struct{ Resource }{}
	wantError(t, host.Discard(wrapped), "Invalid Resource passed to discard")
	if IsResource(wrapped) || IsStream(wrapped) {
		t.Error("recognized a promoted handle")
	}
	if IsResource(stream) || IsStream(stream) || ResourcesIn(stream) != nil {
		t.Error("recognized a nil stream")
	}
	_, err := NewStream(&host.Scope, StreamOptions{MoveResources: []Resource{stream}}, func(context.Context, *Scope, Yield[int]) error { return nil })
	wantError(t, err, "Invalid Resource passed to createScopedResource moveResources")
	var carrier Carry
	if err := CarryResources(&carrier, stream, []any{stream}, []Resource{stream}); err != nil || len(carrier.CarriedResources()) != 0 {
		t.Errorf("nil entries: %v, %v", carrier.CarriedResources(), err)
	}
	call := host.Run(new(Compiled), Record{}, nil)
	wantError(t, call.StartErr(), "run() expects a CompiledPipeline created by compile")
	if err := host.Close(); err != nil {
		t.Error(err)
	}
	host.DrainBackground()
}

func unopened[S ProducerScope[S]](t *testing.T, scope S, hook func() func() error) Stream[int] {
	t.Helper()
	stream, err := NewStream(scope, StreamOptions{OnDisposeUnopened: hook}, func(context.Context, S, Yield[int]) error {
		t.Error("unopened producer ran")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return stream
}

func TestCloseStopsAtRefusedCancellation(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, abort := context.WithCancelCause(context.Background())
		defer abort(nil)
		var offers int
		host := NewHost(ctx, HostOptions{WaitUntil: func(*Task) error {
			offers++
			return errRefused
		}})
		gate := make(chan struct{})
		defer close(gate)
		started := make(chan context.Context)
		terminal := compileTerminal(t, func(ctx context.Context, _ Record, _ *StageScope) (Record, error) {
			started <- ctx
			<-gate
			return Record{}, nil
		})
		host.Run(terminal, Record{}, nil)
		first := <-started
		host.Run(terminal, Record{}, nil)
		second := <-started
		unopened(t, &host.Scope, func() func() error {
			t.Error("disposed a stream after refusal")
			return nil
		})
		if err := host.Close(); err != errRefused {
			t.Errorf("Close: %v", err)
		}
		host.DrainBackground()
		if offers != 1 || context.Cause(first) != ErrAborted || second.Err() != nil {
			t.Errorf("offers %d, causes %v and %v", offers, context.Cause(first), context.Cause(second))
		}
		reason := errors.New("external")
		abort(reason)
		if cause := context.Cause(second); cause != reason {
			t.Errorf("second call: %v", cause)
		}
	})
}

func TestCleanupStopsAtRefusedDisposal(t *testing.T) {
	t.Parallel()
	for _, stage := range []bool{false, true} {
		host := NewHost(context.Background(), HostOptions{WaitUntil: refuseAll})
		var hooks []int
		create := func(scope *Scope) {
			for i := range 2 {
				unopened(t, scope, func() func() error {
					hooks = append(hooks, i)
					return func() error { return nil }
				})
			}
		}
		var err error
		if stage {
			call := host.Run(compileTerminal(t, func(_ context.Context, _ Record, scope *StageScope) (Record, error) {
				create(&scope.Scope)
				return Record{}, errors.New("stage-boom")
			}), Record{}, nil)
			_, err = call.Wait()
			if cleanup := errors.Join(host.Cancel(call), host.Close()); cleanup != nil {
				t.Error(cleanup)
			}
		} else {
			create(&host.Scope)
			err = host.Close()
		}
		if err != errRefused || !slices.Equal(hooks, []int{0}) {
			t.Errorf("stage %t: error %v, hooks %v", stage, err, hooks)
		}
	}
}

func TestCloseDisposesEachResponseBeforeCancellingNextRun(t *testing.T) {
	t.Parallel()
	var events []string
	host := NewHost(context.Background(), HostOptions{WaitUntil: func(*Task) error {
		events = append(events, "offer")
		return nil
	}})
	var later context.Context
	first := host.Run(compileTerminal(t, func(_ context.Context, _ Record, scope *StageScope) (Record, error) {
		return NewRecord(anyKey.Of(unopened(t, scope, func() func() error {
			if later.Err() != nil {
				t.Error("later run was already cancelled")
			}
			events = append(events, "dispose")
			return nil
		}))), nil
	}), Record{}, nil)
	if _, err := first.Wait(); err != nil {
		t.Fatal(err)
	}
	started := make(chan context.Context)
	gate := make(chan struct{})
	host.Run(compileTerminal(t, func(ctx context.Context, _ Record, _ *StageScope) (Record, error) {
		started <- ctx
		<-gate
		return Record{}, nil
	}), Record{}, nil)
	later = <-started
	wantError(t, host.Close(), "Host closed with 2 uncancelled run(s)")
	close(gate)
	host.DrainBackground()
	if !slices.Equal(events, []string{"dispose", "offer"}) {
		t.Errorf("events %q", events)
	}
}

func TestProducerCleanupRefusal(t *testing.T) {
	t.Parallel()
	gate := make(chan struct{})
	defer close(gate)
	broken := errors.New("broken")
	host := NewHost(context.Background(), HostOptions{WaitUntil: refuseAll})
	child := blocked(t, gate)
	stream, err := NewStream(&host.Scope, StreamOptions{}, func(_ context.Context, scope *Scope, _ Yield[int]) error {
		scope.Run(child, Record{}, nil)
		return broken
	})
	if err != nil {
		t.Fatal(err)
	}
	reader := openOn(t, host, stream)
	if _, _, err := reader.Next(); err != errRefused {
		t.Errorf("first read: %v", err)
	}
	_, _, err = reader.Next()
	wantError(t, err, "Stream has already panicked")
	if errors.Unwrap(err) != broken {
		t.Errorf("cause: %v", errors.Unwrap(err))
	}
	wantError(t, host.Close(), "Host closed with unfulfilled resource custody")
}

func TestTransformCallStreamDrain(t *testing.T) {
	broken := errors.New("broken transform")
	for _, tc := range []struct {
		name      string
		transform func(int, *Emitter[int]) error
		cause     error
	}{
		{"error", func(int, *Emitter[int]) error { return broken }, ErrAborted},
		{"panic", func(int, *Emitter[int]) error { panic(broken) }, ErrAborted},
		{"end", func(_ int, out *Emitter[int]) error { out.End(); return nil }, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := NewHost(context.Background(), HostOptions{})
			call := host.Run(compileTerminal(t, func(_ context.Context, _ Record, scope *StageScope) (Record, error) {
				source, err := NewStream(scope, StreamOptions{}, func(ctx context.Context, _ *StageScope, yield Yield[int]) error {
					yield.Ok(1)
					if cause := context.Cause(ctx); cause != tc.cause {
						t.Errorf("drain cause = %v, want %v", cause, tc.cause)
					}
					return nil
				})
				return NewRecord(anyKey.Of(source)), err
			}), Record{}, nil)
			res, err := call.Wait()
			if err != nil {
				t.Fatal(err)
			}
			stream, err := TransformCallStream(host, call, anyKey.Get(res).(Stream[int]), tc.transform)
			if err != nil {
				t.Fatal(err)
			}
			_, ok, err := openOn(t, host, stream).Next()
			if ok || (tc.cause == nil && err != nil) || (tc.cause != nil && !errors.Is(err, broken)) {
				t.Errorf("Next returned ok=%v, err=%v", ok, err)
			}
			host.DrainBackground()
			if err := errors.Join(host.Cancel(call), host.Close()); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestTransformRefusalOverridesFailure(t *testing.T) {
	t.Parallel()
	for _, panics := range []bool{false, true} {
		host := NewHost(context.Background(), HostOptions{WaitUntil: refuseAll})
		stream, err := TransformStream(host, counting(t, &host.Scope, 2), func(int, *Emitter[int]) error {
			if panics {
				panic("transform-boom")
			}
			return errors.New("transform-boom")
		})
		if err != nil {
			t.Fatal(err)
		}
		reader := openOn(t, host, stream)
		if _, _, err := reader.Next(); err != errRefused {
			t.Errorf("first read: %v", err)
		}
		if _, _, err := reader.Next(); errors.Unwrap(err) != errRefused {
			t.Errorf("second read: %v, cause %v", err, errors.Unwrap(err))
		}
		if err := host.Close(); err != nil {
			t.Error(err)
		}
	}
}

func TestTransformReusesEmitter(t *testing.T) {
	t.Parallel()
	host := NewHost(context.Background(), HostOptions{})
	var saved *Emitter[int]
	stream, err := TransformStream(host, counting(t, &host.Scope, 2), func(value int, out *Emitter[int]) error {
		if saved == nil {
			saved = out
		}
		saved.Emit(value)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var got []int
	for item, err := range openOn(t, host, stream).All() {
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, item.Value)
	}
	if !slices.Equal(got, []int{1, 2}) {
		t.Errorf("got %v", got)
	}
	if err := host.Close(); err != nil {
		t.Error(err)
	}
}

func TestDrainDuringDisposeRegistration(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		host := NewHost(context.Background(), HostOptions{})
		started, hook, work := make(chan struct{}), make(chan struct{}), make(chan struct{})
		stream := unopened(t, &host.Scope, func() func() error {
			close(started)
			<-hook
			return func() error { <-work; return nil }
		})
		go func() {
			if err := host.Discard(stream); err != nil {
				t.Error(err)
			}
		}()
		<-started
		if err := host.Close(); err != nil {
			t.Error(err)
		}
		drained := make(chan struct{})
		go func() {
			host.DrainBackground()
			close(drained)
		}()
		for _, gate := range []chan struct{}{hook, work} {
			synctest.Wait()
			select {
			case <-drained:
				t.Error("drain returned before disposal completed")
			default:
			}
			close(gate)
		}
		<-drained
	})
}

func TestRefusedDetachSettlesTask(t *testing.T) {
	t.Parallel()
	var offered *Task
	host := NewHost(context.Background(), HostOptions{WaitUntil: func(task *Task) error {
		offered = task
		return errRefused
	}})
	call := host.Run(compileTerminal(t, func(_ context.Context, _ Record, scope *StageScope) (Record, error) {
		return Record{}, scope.Detach(func(context.Context, any, *Logger) error {
			t.Error("refused worker ran")
			return nil
		})
	}), Record{}, nil)
	if _, err := call.Wait(); err != errRefused {
		t.Errorf("call: %v", err)
	}
	if err := errors.Join(host.Cancel(call), host.Close()); err != nil {
		t.Error(err)
	}
	host.DrainBackground()
	select {
	case <-offered.Done():
		if err := offered.Err(); err != nil {
			t.Error(err)
		}
	default:
		t.Error("task did not settle")
	}
}

func TestCancelledCallStaysPendingOnRefusedLateDisposal(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		gate := make(chan struct{})
		var offers int
		var reported error
		var cancellation *Task
		host := NewHost(context.Background(), HostOptions{
			WaitUntil: func(task *Task) error {
				offers++
				if offers == 1 {
					cancellation = task
				}
				if offers == 2 {
					return errRefused
				}
				return nil
			},
			OnBackgroundError: func(err error, source BackgroundErrorSource) error {
				if source != SourceCancelledCall {
					t.Errorf("source: %v", source)
				}
				reported = err
				return nil
			},
		})
		call := host.Run(compileTerminal(t, func(_ context.Context, _ Record, scope *StageScope) (Record, error) {
			<-gate
			stream := unopened(t, scope, func() func() error {
				return func() error { return nil }
			})
			return NewRecord(anyKey.Of(stream)), nil
		}), Record{}, nil)
		if err := errors.Join(host.Cancel(call), host.Close()); err != nil {
			t.Error(err)
		}
		close(gate)
		synctest.Wait()
		select {
		case <-call.Done():
			t.Error("call settled")
		case <-cancellation.Done():
			t.Error("cancellation settled")
		default:
		}
		if pending := host.state.host.pending; pending != 1 {
			t.Errorf("accepted tasks remaining: %d", pending)
		}
		if offers != 2 || reported != nil {
			t.Errorf("offers %d, reported %v", offers, reported)
		}
	})
}

func TestDrainDuringResourceSetup(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		host := NewHost(context.Background(), HostOptions{})
		moved, setup, work := make(chan struct{}), make(chan struct{}), make(chan struct{})
		stream := unopened(t, &host.Scope, func() func() error {
			return func() error { <-work; return nil }
		})
		go func() {
			_, err := createScopedResource(host.state, []Resource{stream}, nil, func(*resource) (resourceHooks, error) {
				close(moved)
				<-setup
				return resourceHooks{}, nil
			})
			wantError(t, err, "Cannot call createScopedResource on an exited or closed scope")
		}()
		<-moved
		wantError(t, host.Close(), "Host closed with unfulfilled resource custody")
		drained := make(chan struct{})
		go func() { host.DrainBackground(); close(drained) }()
		for _, gate := range []chan struct{}{setup, work} {
			synctest.Wait()
			select {
			case <-drained:
				t.Error("drain returned while custody was outstanding")
			default:
			}
			close(gate)
		}
		<-drained
	})
}

func TestInterruptedChildCleanup(t *testing.T) {
	t.Parallel()
	for _, unopenedStream := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			gate := make(chan struct{})
			defer close(gate)
			child := blocked(t, gate)
			first, second := errors.New("refused1"), errors.New("refused2")
			offers := 0
			host := NewHost(context.Background(), HostOptions{
				WaitUntil: func(*Task) error {
					offers++
					if offers == 1 {
						return first
					}
					return second
				},
				OnBackgroundError: func(err error, source BackgroundErrorSource) error {
					t.Errorf("unexpected background error %s: %v", source, err)
					return nil
				},
			})
			var calls []*Call
			start := func(scope *Scope) {
				calls = []*Call{scope.Run(child, Record{}, nil), scope.Run(child, Record{}, nil)}
			}
			if unopenedStream {
				start(&host.Scope)
			}
			stream, err := NewStream(&host.Scope, StreamOptions{MoveCalls: calls}, func(_ context.Context, scope *Scope, _ Yield[int]) error {
				start(scope)
				return errors.New("broken")
			})
			if err != nil {
				t.Fatal(err)
			}
			want := 1
			if unopenedStream {
				if err := host.Discard(stream); err != second {
					t.Errorf("discard: %v", err)
				}
				if err := host.Close(); err != nil {
					t.Error(err)
				}
				want = 2
			} else {
				if _, _, err := openOn(t, host, stream).Next(); err != first {
					t.Errorf("read: %v", err)
				}
				wantError(t, host.Close(), "Host closed with unfulfilled resource custody")
			}
			synctest.Wait()
			if offers != want || !calls[0].cancelled || calls[1].cancelled != unopenedStream {
				t.Errorf("unopened %t, offers %d, cancelled %t, %t", unopenedStream, offers, calls[0].cancelled, calls[1].cancelled)
			}
		})
	}
}

func TestSettledBeforeLeakedResource(t *testing.T) {
	t.Parallel()
	var child context.Context
	var aborted []bool
	first, second := errors.New("refused1"), errors.New("refused2")
	host := NewHost(context.Background(), HostOptions{
		Assertions: AssertNever,
		WaitUntil: func(*Task) error {
			aborted = append(aborted, child.Err() != nil)
			if len(aborted) == 1 {
				return first
			}
			return second
		},
	})
	disposed := false
	step := MustStep(StepDef{Name: "read", Execute: func(_ context.Context, req Record, scope *StepScope) (Record, error) {
		res, err := scope.Next(req).Wait()
		if err != nil {
			return Record{}, err
		}
		reader := openOn(t, scope, anyKey.Get(res).(Stream[int]))
		if item, _, err := reader.Next(); err != nil || item.Err == nil {
			t.Errorf("terminal item %v, %v", item, err)
		}
		unopened(t, scope, func() func() error {
			disposed = true
			return func() error { return nil }
		})
		return Record{}, nil
	}})
	call := host.Run(compileTerminal(t, func(ctx context.Context, _ Record, scope *StageScope) (Record, error) {
		child = ctx
		stream, err := NewStream(scope, StreamOptions{}, func(_ context.Context, _ *StageScope, y Yield[int]) error {
			y.Err(errors.New("terminal"))
			return nil
		})
		return NewRecord(anyKey.Of(stream)), err
	}, step), Record{}, nil)
	if _, err := call.Wait(); err != second || !disposed || !slices.Equal(aborted, []bool{false, true}) {
		t.Errorf("error %v, disposed %t, cancellation %v", err, disposed, aborted)
	}
	if err := errors.Join(host.Cancel(call), host.Close()); err != nil {
		t.Error(err)
	}
}

func TestLateResponseDisposesInRecordOrder(t *testing.T) {
	t.Parallel()
	host := NewHost(context.Background(), HostOptions{Assertions: AssertNever})
	gate := make(chan struct{})
	var order []string
	call := host.Run(compileTerminal(t, func(_ context.Context, _ Record, scope *StageScope) (Record, error) {
		<-gate
		makeStream := func(name string) Stream[int] {
			return unopened(t, scope, func() func() error { order = append(order, name); return nil })
		}
		a, b := makeStream("a"), makeStream("b")
		return NewRecord(Field{"b", b}, Field{"a", a}), nil
	}), Record{}, nil)
	if err := host.Cancel(call); err != nil {
		t.Error(err)
	}
	close(gate)
	if _, err := call.Wait(); err != nil {
		t.Error(err)
	}
	if err := host.Close(); err != nil {
		t.Error(err)
	}
	host.DrainBackground()
	if !slices.Equal(order, []string{"b", "a"}) {
		t.Errorf("order %v", order)
	}
}

func TestTransformEmitsBetweenReads(t *testing.T) {
	t.Parallel()
	host := NewHost(context.Background(), HostOptions{})
	var saved *Emitter[int]
	stream, err := TransformStream(host, counting(t, &host.Scope, 1), func(v int, out *Emitter[int]) error {
		saved = out
		out.Emit(v)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	reader := openOn(t, host, stream)
	if item, ok, err := reader.Next(); err != nil || !ok || !item.OK() || item.Value != 1 || len(ResourcesIn(item)) != 0 {
		t.Fatalf("first item %v, %t, %v", item, ok, err)
	}
	failure := errors.New("fail")
	saved.Emit(9)
	saved.Fail(failure)
	for _, want := range []Result[int]{Ok(9), Err[int](failure)} {
		if item, ok, err := reader.Next(); err != nil || !ok || item.Value != want.Value || item.Err != want.Err || len(ResourcesIn(item)) != 0 {
			t.Errorf("got %v, %t, %v, want %v", item, ok, err, want)
		}
	}
	if _, ok, err := reader.Next(); ok || err != nil {
		t.Errorf("EOF: %t, %v", ok, err)
	}
	if err := host.Close(); err != nil {
		t.Error(err)
	}
	host.DrainBackground()
}

func TestResourceHookFailurePriority(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"setup", "open", "async"} {
		t.Run(phase, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				gate := make(chan struct{})
				defer close(gate)
				var reported error
				offers := 0
				host := NewHost(context.Background(), HostOptions{
					WaitUntil: func(*Task) error {
						offers++
						if phase == "async" && offers == 1 {
							return nil
						}
						return errRefused
					},
					OnBackgroundError: func(err error, source BackgroundErrorSource) error {
						if source != SourceResourceDispose {
							t.Errorf("source %s", source)
						}
						reported = err
						return nil
					},
				})
				var moved []*Call
				if phase != "open" {
					moved = []*Call{host.Run(blocked(t, gate), Record{}, nil)}
				}
				r, err := createScopedResource(host.state, nil, moved, func(*resource) (resourceHooks, error) {
					if phase == "setup" {
						panic("setup-boom")
					}
					return resourceHooks{
						open:    func() (any, error) { panic("open-boom") },
						dispose: func() (func() error, error) { return func() error { return nil }, nil },
					}, nil
				})
				switch phase {
				case "open":
					if err != nil {
						t.Fatal(err)
					}
					_, err = openResource(host.state, r)
				case "async":
					if err != nil {
						t.Fatal(err)
					}
					if err = host.Discard(r); err != nil {
						t.Error(err)
					}
					host.DrainBackground()
					err = reported
				}
				if err != errRefused {
					t.Errorf("got %v", err)
				}
				if err := host.Close(); err != nil {
					t.Error(err)
				}
			})
		})
	}
}

func TestDetachRegistrationSpansStageExit(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"before offer", "during offer"} {
		t.Run(phase, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				attempt, offered := make(chan struct{}), make(chan struct{})
				accept, finish := make(chan struct{}), make(chan struct{})
				host := NewHost(t.Context(), HostOptions{WaitUntil: func(*Task) error {
					close(offered)
					<-accept
					return nil
				}})
				registered := make(chan error, 1)
				call := host.Run(compileTerminal(t, func(_ context.Context, _ Record, scope *StageScope) (Record, error) {
					go func() {
						close(attempt)
						registered <- scope.Detach(func(context.Context, any, *Logger) error {
							<-finish
							return nil
						})
					}()
					<-attempt
					if phase == "during offer" {
						<-offered
					}
					return Record{}, nil
				}), Record{}, nil)
				_, err := call.Wait()
				if err := errors.Join(err, host.Cancel(call), host.Close()); err != nil {
					t.Error(err)
				}
				drained := make(chan struct{})
				go func() { host.DrainBackground(); close(drained) }()
				synctest.Wait()
				close(accept)
				if err := <-registered; err != nil {
					wantError(t, err, "Cannot call detach on an exited or closed scope")
				} else {
					synctest.Wait()
					select {
					case <-drained:
						t.Error("drain returned before the detached worker finished")
					default:
					}
				}
				close(finish)
				<-drained
			})
		})
	}
}

func TestContinuationAbortBeforeRelease(t *testing.T) {
	t.Parallel()
	pass := MustStep(StepDef{Name: "pass", Execute: func(_ context.Context, req Record, scope *StepScope) (Record, error) {
		return scope.Next(req).Wait()
	}})
	for _, phase := range []string{"terminal", "before discard", "sync hook", "async hook"} {
		t.Run(phase, func(t *testing.T) {
			t.Parallel()
			ctx, abort := context.WithCancelCause(t.Context())
			defer abort(nil)
			host := NewHost(ctx, HostOptions{})
			var saved *StageScope
			var call *Call
			reason := errors.New("external")
			entered, release := make(chan struct{}), make(chan struct{})
			terminal := compileTerminal(t, func(_ context.Context, _ Record, scope *StageScope) (Record, error) {
				saved = scope
				if phase == "terminal" {
					abort(reason)
					return Record{}, nil
				}
				stream := unopened(t, scope, func() func() error {
					switch phase {
					case "sync hook":
						if err := host.Cancel(call); err != nil {
							t.Error(err)
						}
					case "async hook":
						return func() error {
							close(entered)
							<-release
							return nil
						}
					}
					return nil
				})
				return NewRecord(anyKey.Of(stream)), nil
			}, pass)
			call = host.Run(terminal, Record{}, nil)
			response, err := call.Wait()
			if err != nil {
				t.Fatal(err)
			}
			if phase == "before discard" {
				abort(reason)
			}
			if phase != "terminal" {
				if err := host.Discard(anyKey.Get(response).(Stream[int])); err != nil {
					t.Fatal(err)
				}
			}
			if phase == "async hook" {
				<-entered
			}
			if phase != "sync hook" {
				if err := host.Cancel(call); err != nil {
					t.Error(err)
				}
			}
			close(release)
			host.DrainBackground()
			if err := host.Close(); err != nil {
				t.Error(err)
			}
			var want error = reason
			if phase == "sync hook" || phase == "async hook" {
				want = ErrAborted
			}
			if cause := context.Cause(saved.Context()); cause != want {
				t.Errorf("cause %v, want %v", cause, want)
			}
		})
	}
}

func TestDiscardDuringProducerCleanup(t *testing.T) {
	t.Parallel()
	for _, failure := range []error{errors.New("fail"), nil} {
		var reader *Reader[int]
		offers := 0
		host := NewHost(t.Context(), HostOptions{WaitUntil: func(*Task) error {
			offers++
			if offers == 1 {
				return reader.Discard()
			}
			return nil
		}})
		gate := make(chan struct{})
		child := blocked(t, gate)
		stream, err := NewStream(&host.Scope, StreamOptions{}, func(_ context.Context, scope *Scope, _ Yield[int]) error {
			scope.Run(child, Record{}, nil)
			return failure
		})
		if err != nil {
			t.Fatal(err)
		}
		reader = openOn(t, host, stream)
		_, _, err = reader.Next()
		close(gate)
		if failure == nil {
			wantError(t, err, "Resource scope exited with 1 uncancelled child call(s)")
		} else if err != failure {
			t.Errorf("read error %v", err)
		}
		if err := host.Close(); err != nil {
			t.Error(err)
		}
		host.DrainBackground()
		if offers != 1 {
			t.Errorf("WaitUntil called %d times", offers)
		}
	}
}
