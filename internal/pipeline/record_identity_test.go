package pipeline

import (
	"context"
	"errors"
	"math"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestHandoffValueIdentity(t *testing.T) {
	t.Parallel()
	raw := func() jsonx.Number {
		n, err := jsonx.RawNumber("1.0")
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	type box struct{ N int }
	factory := func(n int) func() int { return func() int { return n } }
	r := Ok(1)
	secret := NewSecret("private")
	blob := jsonx.BlobChunk(jsonx.BlobRef{FileKey: "test"})
	lazy := jsonx.NewText(blob)
	ptr := &box{1}
	for _, test := range []struct {
		name          string
		before, after any
		same          bool
	}{
		{"result", r, Ok(1), false},
		{"same result", r, r, true},
		{"result pointer", r, &r, true},
		{"secret pointer", &secret, secret, true},
		{"distinct empty secrets", NewSecret(struct{}{}), NewSecret(struct{}{}), false},
		{"lazy", lazy, lazy, true},
		{"new lazy", lazy, jsonx.NewText(blob), false},
		{"service", Service(), Service(), true},
		{"raw", raw(), raw(), false},
		{"empty slice", []int{}, []int{}, false},
		{"empty array", [0]int{}, [0]int{}, false},
		{"value", box{1}, box{1}, false},
		{"pointer", ptr, ptr, true},
		{"closure", factory(1), factory(1), false},
		{"double", 1, 1.0, true},
		{"number", jsonx.Int(1), 1, true},
		{"negative zero", jsonx.Float(math.Copysign(0, -1)), 0, false},
		{"nan", math.NaN(), jsonx.Float(math.NaN()), true},
		{"null", (*Secret[int])(nil), nil, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			host := NewHost(t.Context(), HostOptions{Assertions: AssertAlways})
			step := MustStep(StepDef{Name: "s", Execute: func(_ context.Context, req Record, s *StepScope) (Record, error) {
				original := req.With(F("extra", 1)).Without(NewKey[int]("extra")).Project(Spec{anyKey.Optional()})
				pass := s.Next(original)
				if _, err := pass.Wait(); err != nil {
					return Record{}, err
				}
				if err := s.Cancel(pass); err != nil {
					return Record{}, err
				}
				return s.Next(req.With(anyKey.Of(test.after))).Wait()
			}})
			compiled := compileTerminal(t, func(context.Context, Record, *StageScope) (Record, error) {
				return Record{}, nil
			}, step)
			call := host.Run(compiled, NewRecord(anyKey.Of(test.before)), nil)
			_, err := call.Wait()
			if test.same {
				if err != nil {
					t.Error(err)
				}
			} else {
				wantError(t, err, `Open-set key "r" was not preserved across handoff at stage "s" next()`)
			}
			if err := errors.Join(host.Cancel(call), host.Close()); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestTransformValueCopy(t *testing.T) {
	t.Parallel()
	type box struct{ A Stream[int] }
	host := NewHost(t.Context(), HostOptions{Assertions: AssertNever})
	a := counting(t, &host.Scope, 1)
	item := Ok(box{a})
	if err := CarryResources(&item, a); err != nil {
		t.Fatal(err)
	}
	source, err := NewStream(&host.Scope, StreamOptions{}, func(_ context.Context, _ *Scope, yield Yield[box]) error {
		yield(item)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	stream, err := TransformStream(host, source, func(value box, out *Emitter[box]) error {
		out.Emit(box{value.A})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	reader := openOn(t, host, stream)
	result, ok, err := reader.Next()
	if err != nil || !ok || len(ResourcesIn(result)) != 0 {
		t.Errorf("copy: %v, %t, %v", ResourcesIn(result), ok, err)
	}
	if err := errors.Join(reader.Discard(), host.Discard(a), host.Close()); err != nil {
		t.Error(err)
	}
	host.DrainBackground()
}

func TestProjectedPrototypeHandoff(t *testing.T) {
	t.Parallel()
	spec := Spec{{"__proto__", Optional}}
	step := MustStep(StepDef{Name: "s", Execute: func(_ context.Context, req Record, s *StepScope) (Record, error) {
		return s.Next(req).Wait()
	}})
	terminal := MustTerminal(TerminalDef{Response: Spec{}, Execute: func(context.Context, Record, *StageScope) (Record, error) {
		return Record{}, nil
	}})
	inner := MustCompose(PipelineDef{Name: "inner", Spaces: []*Space{DefineSpace()}, Request: spec, Stages: []Stage{step, terminal}})
	compiled, err := Compile(MustCompose(PipelineDef{Name: "outer", Spaces: []*Space{DefineSpace()}, Request: spec, Stages: []Stage{inner}}))
	if err != nil {
		t.Fatal(err)
	}
	host := NewHost(t.Context(), HostOptions{Assertions: AssertAlways})
	for _, value := range []any{nil, 1, jsonx.NewObject(jsonx.M("k", 1))} {
		call := host.Run(compiled, NewRecord(F("__proto__", value)), nil)
		_, err := call.Wait()
		if _, object := value.(*jsonx.Object); object {
			wantError(t, err, `Expected plain object at stage "s" next()`)
		} else if err != nil {
			t.Error(err)
		}
		if err := host.Cancel(call); err != nil {
			t.Error(err)
		}
	}
	if err := host.Close(); err != nil {
		t.Error(err)
	}
}

func TestMissingExecute(t *testing.T) {
	t.Parallel()
	for _, stages := range [][]Stage{nil, {MustStep(StepDef{Name: "s"})}} {
		host := NewHost(t.Context(), HostOptions{})
		call := host.Run(compileTerminal(t, nil, stages...), Record{}, nil)
		_, err := call.Wait()
		if _, ok := err.(*TypeError); !ok || err.Error() != "stage.execute is not a function" {
			t.Errorf("missing execute: %T %v", err, err)
		}
		if err := errors.Join(host.Cancel(call), host.Close()); err != nil {
			t.Error(err)
		}
	}
}

func TestGenericHandoff(t *testing.T) {
	t.Parallel()
	host := NewHost(t.Context(), HostOptions{Assertions: AssertAlways})
	item := Ok(1)
	stream, err := NewStream(&host.Scope, StreamOptions{}, func(_ context.Context, _ *Scope, yield Yield[int]) error {
		yield(item)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	key := NewKey[any]("item")
	step := MustStep(StepDef{Name: "s", Execute: func(_ context.Context, req Record, s *StepScope) (Record, error) {
		view, _ := AsStream[any](anyKey.Get(req))
		return s.Next(req.With(anyKey.Of(view))).Wait()
	}})
	terminal := compileTerminal(t, func(_ context.Context, req Record, s *StageScope) (Record, error) {
		reader, err := anyKey.Get(req).(Stream[any]).Open(s)
		if err != nil {
			return Record{}, err
		}
		defer reader.Discard()
		got, _, err := reader.Next()
		return NewRecord(anyKey.Of(got)), err
	}, step)
	call := host.Run(terminal, NewRecord(anyKey.Of(stream)), nil)
	response, err := call.Wait()
	if err != nil {
		t.Fatal(err)
	}
	if err := assertHandoff(NewRecord(key.Of(anyKey.Get(response))), NewRecord(key.Of(item)), nil, nil, "item"); err != nil {
		t.Error(err)
	}
	if err := errors.Join(host.Cancel(call), host.Close()); err != nil {
		t.Error(err)
	}
	host.DrainBackground()
}

func TestTransformStreamView(t *testing.T) {
	t.Parallel()
	host := NewHost(t.Context(), HostOptions{Assertions: AssertNever})
	a := counting(t, &host.Scope, 1)
	item := Ok(a)
	if err := CarryResources(&item, a); err != nil {
		t.Fatal(err)
	}
	source, err := NewStream(&host.Scope, StreamOptions{}, func(_ context.Context, _ *Scope, yield Yield[Stream[int]]) error {
		yield(item)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	stream, err := TransformStream(host, source, func(value Stream[int], out *Emitter[Stream[any]]) error {
		view, _ := AsStream[any](value)
		out.Emit(view)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	reader := openOn(t, host, stream)
	got, ok, err := reader.Next()
	if resources := ResourcesIn(got); err != nil || !ok || len(resources) != 1 || resources[0] != a {
		t.Errorf("resources %v, ok %t, err %v", resources, ok, err)
	}
	if err := errors.Join(reader.Discard(), host.Discard(a), host.Close()); err != nil {
		t.Error(err)
	}
	host.DrainBackground()
}

func TestUndefinedServices(t *testing.T) {
	t.Parallel()
	if _, err := DefineStep(StepDef{Name: "s", Services: jsonx.Undefined}); err != nil {
		t.Error(err)
	}
	_, err := DefineTerminal(TerminalDef{Name: "s", Services: jsonx.Undefined})
	wantError(t, err, `Terminal "s" must declare response`)
	_, err = DefineBranch(BranchDef{Name: "s", Services: jsonx.Undefined})
	wantError(t, err, `Branch "s" must declare to edges`)
}

func TestNullishRecord(t *testing.T) {
	for _, v := range []jsonx.Value{jsonx.Undefined, nil} {
		r := NullishRecord(v)
		if got, ok := r.NullishValue(); !ok || got != v || r.Len() != 0 {
			t.Fatal(got, ok, r.Len())
		}
		if err := assertExactSpec(r, nil, "request"); err == nil || err.Error() != "Expected plain object at request" {
			t.Fatal(err)
		}
	}
	if _, ok := NewRecord(F("", nil)).NullishValue(); ok {
		t.Fatal("empty key must remain a field")
	}
}
