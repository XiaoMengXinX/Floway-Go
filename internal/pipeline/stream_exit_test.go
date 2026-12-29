package pipeline

import (
	"context"
	"errors"
	"testing"
)

func TestProducerCallLeakRetainsSignal(t *testing.T) {
	t.Parallel()
	pass := MustStep(StepDef{Name: "pass", Execute: func(_ context.Context, req Record, scope *StepScope) (Record, error) {
		return scope.Next(req).Wait()
	}})
	for _, pending := range []bool{true, false} {
		host := NewHost(t.Context(), HostOptions{})
		gate := make(chan struct{})
		child := blocked(t, gate)
		var terminal, producer *StageScope
		compiled := compileTerminal(t, func(_ context.Context, _ Record, s *StageScope) (Record, error) {
			terminal = s
			stream, err := NewStream(s, StreamOptions{}, func(_ context.Context, p *StageScope, _ Yield[int]) error {
				producer = p
				call := p.Run(child, Record{}, nil)
				if !pending {
					close(gate)
					_, err := call.Wait()
					return err
				}
				return nil
			})
			return NewRecord(anyKey.Of(stream)), err
		}, pass)
		call := host.Run(compiled, Record{}, nil)
		res, err := call.Wait()
		if err != nil {
			t.Fatal(err)
		}
		reader := openOn(t, host, anyKey.Get(res).(Stream[int]))
		_, _, err = reader.Next()
		wantError(t, err, "Resource scope exited with 1 uncancelled child call(s)")
		if err := host.Cancel(call); err != nil {
			t.Error(err)
		}
		if pending {
			close(gate)
		}
		for _, s := range []*StageScope{producer, terminal} {
			if got := context.Cause(s.Context()); got != ErrAborted {
				t.Errorf("pending %t: cause %v", pending, got)
			}
		}
		if err := host.Close(); err != nil {
			t.Error(err)
		}
		host.DrainBackground()
	}
}

func TestStreamAssertionCleanupRefusal(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"ok", "err", "emit", "fail"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			offers := 0
			host := NewHost(t.Context(), HostOptions{Assertions: AssertAlways, WaitUntil: func(*Task) error {
				offers++
				return errRefused
			}})
			a := counting(t, &host.Scope, 1)
			gate := make(chan struct{})
			defer close(gate)
			child := blocked(t, gate)
			var stream Stream[Stream[int]]
			var err error
			switch mode {
			case "ok", "err":
				stream, err = NewStream(&host.Scope, StreamOptions{}, func(_ context.Context, scope *Scope, yield Yield[Stream[int]]) error {
					scope.Run(child, Record{}, nil)
					if mode == "ok" {
						yield.Ok(a)
					} else {
						yield.Err(&Thrown{a})
					}
					return nil
				})
			default:
				stream, err = TransformStream(host, counting(t, &host.Scope, 1), func(_ int, out *Emitter[Stream[int]]) error {
					if mode == "emit" {
						out.Emit(a)
					} else {
						out.Fail(&Thrown{a})
					}
					return nil
				})
			}
			if err != nil {
				t.Fatal(err)
			}
			reader := openOn(t, host, stream)
			if _, _, err := reader.Next(); err != errRefused {
				t.Errorf("read: %v", err)
			}
			_, _, err = reader.Next()
			wantError(t, err, "Stream has already panicked")
			wantError(t, errors.Unwrap(err), "Undeclared resource discovered inside value")
			if err := host.Discard(a); err != nil {
				t.Error(err)
			}
			err = host.Close()
			if mode == "ok" || mode == "emit" {
				wantError(t, err, "Host closed with unfulfilled resource custody")
			} else if err != nil {
				t.Error(err)
			}
			if offers != 1 {
				t.Errorf("WaitUntil called %d times", offers)
			}
		})
	}
}

func TestScopeLogIdentity(t *testing.T) {
	t.Parallel()
	if NewLogger("a", nil) != NewLogger("b", nil) {
		t.Error("different silent loggers")
	}
	host := NewHost(t.Context(), HostOptions{OnLog: func(LogEntry) {}})
	call := host.Run(compileTerminal(t, func(_ context.Context, _ Record, s *StageScope) (Record, error) {
		stream, err := NewStream(s, StreamOptions{}, func(_ context.Context, p *StageScope, _ Yield[int]) error {
			if p.Log() == s.Log() || p.Log() != p.Log() {
				t.Error("expected one logger per scope")
			}
			return nil
		})
		return NewRecord(anyKey.Of(stream)), err
	}), Record{}, nil)
	res, err := call.Wait()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := openOn(t, host, anyKey.Get(res).(Stream[int])).Next(); err != nil {
		t.Error(err)
	}
	if err := errors.Join(host.Cancel(call), host.Close()); err != nil {
		t.Error(err)
	}
}

func TestRejectedDrainOnInvalidYield(t *testing.T) {
	t.Parallel()
	for _, afterErr := range []bool{true, false} {
		offers := 0
		host := NewHost(t.Context(), HostOptions{Assertions: AssertAlways, WaitUntil: func(*Task) error {
			offers++
			return errRefused
		}})
		stream, err := NewStream(&host.Scope, StreamOptions{}, func(_ context.Context, s *Scope, yield Yield[any]) error {
			reader := openOn(t, s, counting(t, s, 1))
			defer reader.Discard()
			if _, _, err := reader.Next(); err != nil {
				return err
			}
			if afterErr {
				yield.Err(errors.New("terminal"))
				yield.Ok(1)
			} else {
				yield.Ok(counting(t, s, 1))
			}
			t.Error("continued after invalid yield")
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		reader := openOn(t, host, stream)
		want := "Undeclared resource discovered inside value"
		if afterErr {
			want = "Stream yielded a value after terminal Err"
			if item, ok, err := reader.Next(); err != nil || !ok || item.OK() {
				t.Fatalf("first read %v, %t, %v", item, ok, err)
			}
		}
		if _, _, err := reader.Next(); err != errRefused {
			t.Errorf("invalid yield: %v", err)
		}
		_, _, err = reader.Next()
		wantError(t, err, "Stream has already panicked")
		wantError(t, errors.Unwrap(err), want)
		err = host.Close()
		if !afterErr {
			wantError(t, err, "Host closed with unfulfilled resource custody")
		} else if err != nil {
			t.Error(err)
		}
		if offers != 1 {
			t.Errorf("WaitUntil called %d times", offers)
		}
	}
}

func TestMissingCallbacks(t *testing.T) {
	t.Parallel()
	check := func(err error, name string) {
		t.Helper()
		if _, ok := err.(*TypeError); !ok || err.Error() != name+" is not a function" {
			t.Errorf("%s: %T %v", name, err, err)
		}
	}
	var workerErr error
	host := NewHost(t.Context(), HostOptions{OnBackgroundError: func(err error, source BackgroundErrorSource) error {
		if source != SourceDetachedWorker {
			t.Errorf("unexpected source %s", source)
		}
		workerErr = err
		return nil
	}})
	stream, err := NewStream[int](&host.Scope, StreamOptions{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = openOn(t, host, stream).Next()
	check(err, "factory")
	for _, n := range []int{0, 1} {
		stream, err := TransformStream[int, int](host, counting(t, &host.Scope, n), nil)
		if err != nil {
			t.Fatal(err)
		}
		_, _, err = openOn(t, host, stream).Next()
		if n == 1 {
			check(err, "transform")
		} else if err != nil {
			t.Error(err)
		}
	}
	call := host.Run(compileTerminal(t, func(_ context.Context, _ Record, s *StageScope) (Record, error) {
		return Record{}, s.Detach(nil)
	}), Record{}, nil)
	_, err = call.Wait()
	if err := errors.Join(err, host.Cancel(call), host.Close()); err != nil {
		t.Error(err)
	}
	host.DrainBackground()
	check(workerErr, "worker")
}

func TestStreamQueuedFailure(t *testing.T) {
	h := NewHost(t.Context(), HostOptions{})
	gate := make(chan struct{})
	cause := errors.New("producer failed")
	stream, err := NewStream(&h.Scope, StreamOptions{}, func(_ context.Context, _ *Scope, yield Yield[int]) error {
		<-gate
		yield.Ok(42)
		return cause
	})
	if err != nil {
		t.Fatal(err)
	}
	r := openOn(t, h, stream)
	first, second, third := r.Start(), r.Start(), r.Start()
	close(gate)
	if item, ok, err := first.Wait(); err != nil || !ok || item.Value != 42 {
		t.Fatalf("first read: %v %v %v", item, ok, err)
	}
	if _, ok, err := second.Wait(); ok || err != cause {
		t.Fatalf("second read: %v %v", ok, err)
	}
	if _, ok, err := third.Wait(); ok || errors.Unwrap(err) != cause {
		t.Fatalf("third read: %v %v", ok, err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
}
