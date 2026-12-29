package pipeline

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"sync"
	"testing"
	"weak"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestSharedResultDeclarations(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"direct", "emit", "forward", "replace"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			host := NewHost(t.Context(), HostOptions{Assertions: AssertNever})
			a, b := counting(t, &host.Scope, 1), counting(t, &host.Scope, 1)
			type pair struct{ A, B Stream[int] }
			original := Ok[any](&pair{a, b})
			if mode == "forward" {
				original = Err[any](&Thrown{&pair{a, b}})
			}
			if err := CarryResources(&original, []Stream[int]{a, a}); err != nil {
				t.Fatal(err)
			}
			stream, err := NewStream(&host.Scope, StreamOptions{}, func(_ context.Context, _ *Scope, yield Yield[any]) error {
				yield(original)
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if mode != "direct" {
				stream, err = TransformStream(host, stream, func(v any, out *Emitter[any]) error {
					if mode == "replace" {
						v = &pair{a, b}
					}
					out.Emit(v)
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			reader := openOn(t, host, stream)
			pending := reader.Start()
			item, ok, err := pending.Wait()
			if err != nil || !ok {
				t.Fatalf("read: %t, %v", ok, err)
			}
			if err := CarryResources(&item, []any{b, 1}); err == nil || slices.Contains(ResourcesIn(item), Resource(b)) {
				t.Error("accepted part of an invalid list")
			}
			if err := CarryResources(&item, nil, jsonx.Undefined, [1]Stream[int]{b}); err != nil {
				t.Fatal(err)
			}
			again, _, err := pending.Wait()
			if err != nil {
				t.Fatal(err)
			}
			want := []Resource{a, b}
			if mode == "replace" {
				if !slices.Equal(ResourcesIn(original), []Resource{a}) {
					t.Error("original changed on replacement")
				}
				want = []Resource{b}
			} else if !slices.Equal(ResourcesIn(original), want) {
				t.Error("declaration missing on original result")
			}
			if !slices.Equal(ResourcesIn(item), want) || !slices.Equal(ResourcesIn(again), want) {
				t.Error("waits disagree on declarations")
			}
			if err := errors.Join(reader.Discard(), host.Discard(a), host.Discard(b), host.Close()); err != nil {
				t.Error(err)
			}
			host.DrainBackground()
		})
	}
}

func TestEmbeddedResult(t *testing.T) {
	t.Parallel()
	type wrapper struct {
		Result[any] `json:"nested"`
		Extra       int `json:"extra"`
	}
	host := NewHost(t.Context(), HostOptions{Assertions: AssertAlways})
	call := host.Run(compileTerminal(t, func(_ context.Context, _ Record, scope *StageScope) (Record, error) {
		a := counting(t, scope, 1)
		nested := Ok[any](a)
		if err := CarryResources(&nested, a); err != nil {
			return Record{}, err
		}
		w := wrapper{nested, 3}
		for _, value := range []any{w, &w} {
			if IsResult(value) || len(ResourcesIn(value)) != 0 {
				t.Error("wrapper promoted the nested declaration")
			}
			if got := stringify(sanitizeValue(value, nil)); got != `{"nested":{"ok":true,"value":{}},"extra":3}` {
				t.Errorf("wrapper: %s", got)
			}
		}
		return NewRecord(anyKey.Of(w)), nil
	}), Record{}, nil)
	_, err := call.Wait()
	wantError(t, err, `Undeclared resource discovered inside value at key "r"`)
	if err := errors.Join(host.Cancel(call), host.Close()); err != nil {
		t.Error(err)
	}
}

func TestResourcesBesideMutex(t *testing.T) {
	t.Parallel()
	for _, declare := range []bool{true, false} {
		host := NewHost(t.Context(), HostOptions{Assertions: AssertAlways})
		call := host.Run(compileTerminal(t, func(_ context.Context, _ Record, s *StageScope) (Record, error) {
			stream := counting(t, s, 1)
			box := &struct {
				Carry
				Mu   sync.Mutex
				Body Stream[int]
			}{Body: stream}
			if declare {
				if err := CarryResources(box, stream); err != nil {
					return Record{}, err
				}
			}
			return NewRecord(anyKey.Of(box)), nil
		}), Record{}, nil)
		_, err := call.Wait()
		if declare {
			if err != nil {
				t.Error(err)
			}
		} else {
			wantError(t, err, `Undeclared resource discovered inside value at key "r"`)
		}
		if err := errors.Join(host.Cancel(call), host.Close()); err != nil {
			t.Error(err)
		}
	}
}

func TestConcurrentReadDeclarations(t *testing.T) {
	t.Parallel()
	host := NewHost(t.Context(), HostOptions{Assertions: AssertNever})
	a, b := counting(t, &host.Scope, 1), counting(t, &host.Scope, 1)
	source, err := NewStream(&host.Scope, StreamOptions{}, func(_ context.Context, _ *Scope, yield Yield[int]) error {
		yield(Result[int]{Value: 1})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	reader := openOn(t, host, source)
	pending := reader.Start()
	var group sync.WaitGroup
	for _, resource := range []Stream[int]{a, b} {
		group.Go(func() {
			item, ok, err := pending.Wait()
			if !ok || err != nil {
				t.Errorf("read: %t, %v", ok, err)
				return
			}
			if err := CarryResources(&item, resource); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	item, _, err := pending.Wait()
	if got := ResourcesIn(item); err != nil || len(got) != 2 || !slices.Contains(got, Resource(a)) || !slices.Contains(got, Resource(b)) {
		t.Errorf("read declarations: %v, %v", got, err)
	}
	if err := errors.Join(reader.Discard(), host.Discard(a), host.Discard(b), host.Close()); err != nil {
		t.Error(err)
	}
	host.DrainBackground()
}

type outerReply struct {
	Result[int] `json:"nested"`
	Body        Stream[int]
}

func (r outerReply) CarriedResources() []Resource {
	view, _ := AsStream[any](r.Body)
	return []Resource{r.Body, view, r.Body}
}

func TestOuterResultCarrier(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"method", "pointer", "carry", "ok carrying"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			host := NewHost(t.Context(), HostOptions{Assertions: AssertAlways})
			var body Stream[int]
			call := host.Run(compileTerminal(t, func(_ context.Context, _ Record, s *StageScope) (Record, error) {
				body = counting(t, s, 1)
				reply := outerReply{Ok(1), body}
				var value any = reply
				switch mode {
				case "pointer":
					value = &reply
				case "carry":
					type nested struct{ Result[int] }
					box := &struct {
						Carry
						nested
						Body Stream[int]
					}{nested: nested{reply.Result}, Body: body}
					if err := CarryResources(box, body); err != nil {
						return Record{}, err
					}
					value = box
				case "ok carrying":
					value = OkCarrying(reply)
				}
				if len(ResourcesIn(reply.Result)) != 0 {
					t.Error("declaration attached to nested Result")
				}
				return NewRecord(anyKey.Of(value)), nil
			}), Record{}, nil)
			res, err := call.Wait()
			if err != nil {
				t.Fatal(err)
			}
			if mode == "ok carrying" || mode == "carry" {
				if got := ResourcesIn(anyKey.Get(res)); !slices.Equal(got, []Resource{body}) {
					t.Errorf("declarations %v", got)
				}
			}
			if err := errors.Join(host.Discard(body), host.Cancel(call), host.Close()); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestStructuralResult(t *testing.T) {
	t.Parallel()
	type flag bool
	type failed struct {
		OK  flag `json:"ok"`
		Err any  `json:"error,omitempty"`
	}
	type embedded struct {
		Record
		Result[int] `json:"nested"`
	}
	for _, value := range []any{
		map[string]flag{"ok": true, "value": false},
		failed{}, &failed{},
		embedded{NewRecord(F("ok", true), F("value", false)), Ok(1)},
	} {
		if !IsResult(value) {
			t.Errorf("unrecognized %T", value)
		}
	}
	if IsResult(struct {
		failed `json:"nested"`
	}{}) || IsResult(failed{OK: true}) {
		t.Error("accepted an object without the required members")
	}
}

func TestNullFailure(t *testing.T) {
	item := Err[int](nil)
	thrown, ok := item.Err.(*Thrown)
	if item.OK() || !ok || thrown.Value != nil {
		t.Fatalf("unexpected result %#v", item)
	}
}

func TestObjectDeclarations(t *testing.T) {
	host := NewHost(t.Context(), HostOptions{})
	a, b := counting(t, &host.Scope, 1), counting(t, &host.Scope, 1)
	obj := map[string]any{"a": a, "b": b}
	for _, target := range []any{obj, &struct{ A, B Stream[int] }{a, b}, []any{a, b}} {
		if err := CarryResources(target, a, a); err != nil {
			t.Fatal(err)
		}
		if err := CarryResources(target, b, 1); err == nil || !slices.Equal(ResourcesIn(target), []Resource{a}) {
			t.Fatal("invalid declaration changed resources")
		}
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				if err := CarryResources(target, b, a); err != nil {
					t.Error(err)
				}
				if !slices.Equal(ResourcesIn(target), []Resource{a, b}) {
					t.Error("unexpected declarations")
				}
			})
		}
		wg.Wait()
		if err := verifyOutbound(NewRecord(NewKey[any]("body").Of(target)), Record{}); err != nil {
			t.Fatal(err)
		}
	}
	if len(obj) != 2 || len(ResourcesIn(map[string]any{"a": a, "b": b})) != 0 {
		t.Fatal("unexpected object mutation or identity")
	}
	for _, r := range []Resource{a, b} {
		if err := host.Discard(r); err != nil {
			t.Fatal(err)
		}
	}
	if err := host.Close(); err != nil {
		t.Fatal(err)
	}
	host.DrainBackground()
}

func TestObjectDeclarationCycle(t *testing.T) {
	type box struct{ R Resource }
	target, handle := func() (weak.Pointer[box], weak.Pointer[resource]) {
		obj := new(box)
		r := &resource{hooks: resourceHooks{open: func() (any, error) { return obj, nil }}}
		obj.R = r
		if err := CarryResources(obj, r); err != nil {
			t.Fatal(err)
		}
		return weak.Make(obj), weak.Make(r)
	}()
	runtime.GC()
	if target.Value() != nil || handle.Value() != nil {
		t.Fatal("declaration retained unreachable cycle")
	}
}
