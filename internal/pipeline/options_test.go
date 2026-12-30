package pipeline

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestServiceDeclarations(t *testing.T) {
	for _, tc := range []struct {
		raw  any
		want string
	}{
		{Service(), ""}, {ServiceSpec{}, ""}, {jsonx.NewObject(jsonx.M("provides", jsonx.Undefined)), ""},
		{(*jsonx.Object)(nil), "Invalid services marker"}, {[]any{}, "Invalid services marker"}, {true, "Invalid services marker"},
		{map[string]any{"other": Service()}, "Unknown key"}, {map[string]any{"needs": nil}, "Invalid services.needs marker"},
		{ServiceSpec{Provides: struct{}{}}, "Invalid services.provides marker"},
	} {
		_, a := DefineStep(StepDef{Name: "s", Services: tc.raw})
		_, b := DefineBranch(BranchDef{Name: "s", Services: tc.raw, Dynamic: &BranchEdge{}})
		for _, err := range []error{a, b} {
			if tc.want == "" {
				if err != nil {
					t.Error(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), `"s".services`) {
				t.Errorf("%#v: %v", tc.raw, err)
			}
		}
	}
}

func TestLocalServices(t *testing.T) {
	for _, dynamic := range []bool{false, true} {
		type services struct {
			ID, Path string
			Shared   *int
		}
		original := &services{"parent", "base", new(int)}
		declaration := ServiceSpec{Needs: Service(), Provides: Service()}
		step := MustStep(StepDef{Name: "step", Services: declaration, Execute: func(_ context.Context, r Record, s *StepScope) (Record, error) {
			first := s.NextWithOptions(r, CallOptions{Services: map[string]any{"ID": "child"}})
			if _, err := first.Wait(); err != nil {
				return Record{}, err
			}
			if err := s.Cancel(first); err != nil {
				return Record{}, err
			}
			if s.Services() != original || original.ID != "parent" {
				t.Error("parent services changed")
			}
			return s.Next(r).Wait()
		}})
		seen := []string{}
		leaf := compileTerminal(t, func(_ context.Context, _ Record, s *StageScope) (Record, error) {
			v := ServicesOf[*services](s)
			if v.Path != "branch" || v.Shared != original.Shared {
				t.Errorf("leaf services %+v", v)
			}
			seen = append(seen, v.ID)
			return Record{}, nil
		}).root
		def := BranchDef{Name: "branch", Services: declaration, Edges: []BranchEdge{{Name: "target"}}, Execute: func(_ context.Context, r Record, b *BranchScope) (Record, error) {
			res, err := b.ToWithOptions("target", r, CallOptions{Services: map[string]any{"Path": "branch"}}).Wait()
			if ServicesOf[*services](b).Path != "base" {
				t.Error("branch services changed")
			}
			return res, err
		}}
		if dynamic {
			def.Edges = nil
			def.Dynamic = &BranchEdge{}
		}
		branch := MustBranch(def).MustBind(Targets{{Key: "target", Pipeline: leaf}})
		compiled, err := Compile(MustCompose(PipelineDef{Name: "outer", Spaces: []*Space{DefineSpace()}, Request: leaf.request, Response: leaf.response, Stages: []Stage{step, branch}}))
		if err != nil {
			t.Fatal(err)
		}
		h := NewHost(t.Context(), HostOptions{})
		c := h.Run(compiled, Record{}, original)
		_, err = c.Wait()
		if err = errors.Join(err, h.Cancel(c), h.Close()); err != nil {
			t.Fatal(err)
		}
		if strings.Join(seen, ",") != "child,parent" {
			t.Error(seen)
		}
	}
}

func TestIndependentSignal(t *testing.T) {
	parent, abort := context.WithCancelCause(t.Context())
	signal, stop := context.WithCancelCause(t.Context())
	defer stop(nil)
	h := NewHost(parent, HostOptions{})
	var leaf context.Context
	compiled := compileTerminal(t, func(ctx context.Context, _ Record, _ *StageScope) (Record, error) {
		leaf = ctx
		_ = ctx.Done()
		return Record{}, nil
	}, MustStep(StepDef{Name: "pass", Execute: func(_ context.Context, r Record, s *StepScope) (Record, error) {
		err := s.NextWithOptions(r, CallOptions{Services: map[string]any{}}).StartErr()
		if err == nil || !strings.Contains(err.Error(), "cannot override services without declaring services.provides") {
			t.Errorf("override: %v", err)
		}
		return s.Next(r).Wait()
	}}))
	abort(errors.New("client disconnected"))
	for _, preCancelled := range []bool{false, true} {
		reason := errors.New("external")
		if preCancelled {
			stop(reason)
		}
		c := h.RunWithOptions(compiled, Record{}, nil, RunCallOptions{Signal: signal})
		if _, err := c.Wait(); err != nil {
			t.Fatal(err)
		}
		if !preCancelled && leaf.Err() != nil {
			t.Error(leaf.Err())
		}
		if err := h.Cancel(c); err != nil {
			t.Fatal(err)
		}
		if preCancelled {
			if context.Cause(leaf) != reason {
				t.Error(context.Cause(leaf))
			}
		} else if context.Cause(leaf) != ErrAborted || signal.Err() != nil {
			t.Error(signal.Err())
		}
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestExternalContinuationListener(t *testing.T) {

	signal, stop := context.WithCancelCause(t.Context())
	h := NewHost(t.Context(), HostOptions{})
	var saved context.Context
	step := MustStep(StepDef{Name: "pass", Execute: func(_ context.Context, r Record, s *StepScope) (Record, error) {
		return s.NextWithOptions(r, CallOptions{Signal: signal}).Wait()
	}})
	c := h.Run(compileTerminal(t, func(_ context.Context, _ Record, s *StageScope) (Record, error) {
		saved = s.Context()
		return Record{}, nil
	}, step), Record{}, nil)
	if _, err := c.Wait(); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(h.Cancel(c), h.Close()); err != nil {
		t.Fatal(err)
	}
	reason := errors.New("later")
	stop(reason)
	if context.Cause(saved) != reason {
		t.Error(context.Cause(saved))
	}
}

// Expose listener registration through the context.AfterFunc protocol.
type listenerContext struct {
	context.Context
	listeners atomic.Int32
}

func (*listenerContext) Value(any) any { return nil }
func (s *listenerContext) AfterFunc(f func()) func() bool {
	s.listeners.Add(1)
	stop := context.AfterFunc(s.Context, f)
	return func() bool {
		s.listeners.Add(-1)
		return stop()
	}
}

func TestExternalListenerCleanup(t *testing.T) {
	for _, continuation := range []bool{false, true} {
		h := NewHost(t.Context(), HostOptions{})
		source := &listenerContext{Context: t.Context()}
		step := MustStep(StepDef{Name: "step", ShortCircuit: Spec{}, Execute: func(_ context.Context, r Record, s *StepScope) (Record, error) {
			c := s.NextWithOptions(r, CallOptions{Signal: source})
			res, err := c.Wait()
			if got := source.listeners.Load(); got != 1 {
				t.Errorf("%d listeners during call", got)
			}
			if !continuation {
				err = errors.Join(err, s.Cancel(c))
			}
			return res, err
		}})
		c := h.Run(compileTerminal(t, func(context.Context, Record, *StageScope) (Record, error) { return Record{}, nil }, step), Record{}, nil)
		_, err := c.Wait()
		if err = errors.Join(err, h.Cancel(c), h.Close()); err != nil {
			t.Fatal(err)
		}
		if got := source.listeners.Load(); got != 0 {
			t.Errorf("%d listeners after release", got)
		}
	}
}
