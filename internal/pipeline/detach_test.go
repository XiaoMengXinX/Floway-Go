package pipeline

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestDetachPendingCall(t *testing.T) {
	release := make(chan struct{})
	var payload string
	var saved *DetachedScope
	leaf := compileTerminal(t, func(ctx context.Context, _ Record, s *StageScope) (Record, error) {
		<-release
		if ctx.Err() != nil {
			t.Errorf("independent call: %v", ctx.Err())
		}
		stream, err := NewStream(s, StreamOptions{}, func(_ context.Context, _ *StageScope, y Yield[string]) error { y.Ok("moved-payload"); return nil })
		return NewRecord(anyKey.Of(stream)), err
	})
	outer := compileTerminal(t, func(_ context.Context, _ Record, s *StageScope) (Record, error) {
		call := s.RunWithOptions(leaf, Record{}, nil, RunCallOptions{Signal: context.Background()})
		log := s.Log()
		err := s.DetachWithOptions(DetachOptions{MoveCalls: []*Call{call}}, func(_ context.Context, services any, l *Logger, d *DetachedScope) error {
			saved = d
			if services != "local" || l != log {
				t.Error("lost worker bindings")
			}
			res, err := call.Wait()
			if err != nil {
				return err
			}
			reader, err := anyKey.Get(res).(Stream[string]).Open(d)
			if err != nil {
				return err
			}
			for item, err := range reader.All() {
				if err != nil {
					return err
				}
				payload += item.Value
			}
			return d.Cancel(call)
		})
		if s.Cancel(call) == nil {
			t.Error("caller retained custody")
		}
		return Record{}, err
	})
	h := NewHost(t.Context(), HostOptions{OnBackgroundError: func(err error, source BackgroundErrorSource) error { t.Errorf("%s: %v", source, err); return nil }})
	c := h.Run(outer, Record{}, "local")
	_, err := c.Wait()
	if err = errors.Join(err, h.Cancel(c), h.Close()); err != nil {
		t.Fatal(err)
	}
	close(release)
	h.DrainBackground()
	if payload != "moved-payload" {
		t.Error(payload)
	}
	wantError(t, saved.Cancel(nil), "Cannot call cancel on an exited or closed scope")
}

func TestDetachedWorkerExit(t *testing.T) {
	for _, mode := range []string{"panic", "call", "resource"} {
		t.Run(mode, func(t *testing.T) {
			var reports []string
			h := NewHost(t.Context(), HostOptions{OnBackgroundError: func(err error, source BackgroundErrorSource) error {
				if source != SourceDetachedWorker {
					t.Error(source)
				}
				reports = append(reports, err.Error())
				return nil
			}})
			var disposed bool
			var signal context.Context
			leaf := compileTerminal(t, func(ctx context.Context, _ Record, s *StageScope) (Record, error) {
				signal = s.Context()
				return Record{}, nil
			})
			outer := compileTerminal(t, func(_ context.Context, _ Record, s *StageScope) (Record, error) {
				c := s.RunWithOptions(leaf, Record{}, nil, RunCallOptions{Signal: context.Background()})
				if _, err := c.Wait(); err != nil {
					return Record{}, err
				}
				resource := unopened(t, s, func() func() error {
					if signal.Err() == nil {
						t.Error("discard before cancel")
					}
					disposed = true
					return nil
				})
				if s.DetachWithOptions(DetachOptions{MoveResources: []Resource{resource}, MoveCalls: []*Call{c, c}}, nil) == nil {
					t.Error("duplicate move succeeded")
				}
				return Record{}, s.DetachWithOptions(DetachOptions{MoveResources: []Resource{resource}, MoveCalls: []*Call{c}}, func(_ context.Context, _ any, _ *Logger, d *DetachedScope) error {
					switch mode {
					case "panic":
						panic(errors.New("worker failure"))
					case "resource":
						return d.Cancel(c)
					}
					return nil
				})
			})
			c := h.Run(outer, Record{}, nil)
			_, err := c.Wait()
			if err = errors.Join(err, h.Cancel(c), h.Close()); err != nil {
				t.Fatal(err)
			}
			h.DrainBackground()
			want := map[string]string{"panic": "worker failure", "call": "Detached worker exited with 1 uncancelled child call(s)", "resource": "Detached worker exited with unfulfilled resource custody"}[mode]
			if !disposed || len(reports) != 1 || !strings.Contains(reports[0], want) {
				t.Errorf("disposed=%t reports=%v", disposed, reports)
			}
		})
	}
}

func TestUnopenedScopeHook(t *testing.T) {
	for _, mode := range []string{"consume", "leak", "panic", "reject"} {
		t.Run(mode, func(t *testing.T) {
			var reports []string
			h := NewHost(t.Context(), HostOptions{OnBackgroundError: func(err error, source BackgroundErrorSource) error {
				if source != SourceResourceDispose {
					t.Error(source)
				}
				reports = append(reports, err.Error())
				return nil
			}})
			source, err := NewStream(&h.Scope, StreamOptions{}, func(_ context.Context, _ *Scope, y Yield[string]) error { y.Ok("a"); y.Ok("b"); return nil })
			if err != nil {
				t.Fatal(err)
			}
			var disposed bool
			other := unopened(t, &h.Scope, func() func() error { disposed = true; return nil })
			var got string
			outer, err := NewStream(&h.Scope, StreamOptions{MoveResources: []Resource{source, other}, OnDisposeUnopenedScope: func(s *Scope) error {
				reader, err := source.Open(s)
				if err != nil {
					return err
				}
				switch mode {
				case "leak":
					return nil
				case "panic":
					panic(errors.New("hook failure"))
				case "reject":
					return errors.New("hook failure")
				}
				for item, err := range reader.All() {
					if err != nil {
						return err
					}
					got += item.Value
				}
				return nil
			}}, func(context.Context, *Scope, Yield[int]) error { t.Error("outer factory ran"); return nil })
			if err != nil {
				t.Fatal(err)
			}
			if err := openOn(t, h, outer).Discard(); err != nil {
				t.Fatal(err)
			}
			if err := h.Close(); err != nil {
				t.Fatal(err)
			}
			h.DrainBackground()
			if !disposed {
				t.Error("unused stream retained")
			}
			if mode == "consume" {
				if got != "ab" || len(reports) != 0 {
					t.Errorf("got %q, reports=%v", got, reports)
				}
			} else {
				want := "hook failure"
				if mode == "leak" {
					want = "Resource scope exited with unfulfilled resource custody"
				}
				if len(reports) != 1 || !strings.Contains(reports[0], want) {
					t.Error(reports)
				}
			}
		})
	}
}

func TestDetachRefusalKeepsReturnedStream(t *testing.T) {
	offers := 0
	h := NewHost(t.Context(), HostOptions{WaitUntil: func(*Task) error { offers++; return errRefused }})
	leaf := compileTerminal(t, func(_ context.Context, _ Record, s *StageScope) (Record, error) {
		return NewRecord(anyKey.Of(counting(t, s, 1))), nil
	})
	outer := compileTerminal(t, func(_ context.Context, _ Record, s *StageScope) (Record, error) {
		c := s.Run(leaf, Record{}, nil)
		res, err := c.Wait()
		if err != nil {
			return Record{}, err
		}
		body := anyKey.Get(res).(Stream[int])
		options := DetachOptions{MoveCalls: []*Call{c}, MoveResources: []Resource{body}}
		worker := func(context.Context, any, *Logger, *DetachedScope) error { t.Error("refused worker ran"); return nil }
		if s.DetachWithOptions(options, worker) == nil || offers != 0 {
			t.Error("accepted overlapping custody")
		}
		options.MoveResources = nil
		if err := s.DetachWithOptions(options, worker); err != errRefused {
			t.Errorf("detach: %v", err)
		}
		reader, err := body.Open(s)
		if err != nil {
			return Record{}, err
		}
		for _, err := range reader.All() {
			if err != nil {
				return Record{}, err
			}
		}
		return Record{}, s.Cancel(c)
	})
	c := h.Run(outer, Record{}, nil)
	_, err := c.Wait()
	if err = errors.Join(err, h.Cancel(c), h.Close()); err != nil {
		t.Fatal(err)
	}
	h.DrainBackground()
	if offers != 1 {
		t.Errorf("offers: %d", offers)
	}
}
