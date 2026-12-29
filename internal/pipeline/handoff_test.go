package pipeline

import (
	"context"
	"errors"
	"net/http"
	"testing"
)

func TestRescanMapAtHandoff(t *testing.T) {
	for _, nested := range []bool{false, true} {
		host := NewHost(t.Context(), HostOptions{Assertions: AssertAlways})
		stream := counting(t, &host.Scope, 1)
		items := map[string]any{}
		var value any = items
		if nested {
			value = &struct{ Items map[string]any }{items}
		}
		step := MustStep(StepDef{Name: "mutate", Execute: func(_ context.Context, req Record, scope *StepScope) (Record, error) {
			items["body"] = stream
			return scope.Next(req).Wait()
		}})
		compiled := compileTerminal(t, func(context.Context, Record, *StageScope) (Record, error) {
			t.Error("downstream received an undeclared stream")
			return Record{}, nil
		}, step)
		call := host.Run(compiled, NewRecord(anyKey.Of(value)), nil)
		_, err := call.Wait()
		wantError(t, err, `Undeclared resource discovered inside value at key "r"`)
		if err := errors.Join(host.Cancel(call), host.Discard(stream), host.Close()); err != nil {
			t.Error(err)
		}
	}
}

func TestResultRequiresResourceDeclaration(t *testing.T) {
	host := NewHost(t.Context(), HostOptions{Assertions: AssertAlways})
	compiled := compileTerminal(t, func(_ context.Context, _ Record, scope *StageScope) (Record, error) {
		return NewRecord(anyKey.Of(Ok(counting(t, scope, 1)))), nil
	})
	call := host.Run(compiled, Record{}, nil)
	_, err := call.Wait()
	wantError(t, err, `Undeclared resource discovered inside value at key "r"`)
	if err := errors.Join(host.Cancel(call), host.Close()); err != nil {
		t.Error(err)
	}
}

func TestSecretKeepsStreamWithOwner(t *testing.T) {
	host := NewHost(t.Context(), HostOptions{Assertions: AssertAlways})
	stream := counting(t, &host.Scope, 1)
	compiled := compileTerminal(t, func(context.Context, Record, *StageScope) (Record, error) {
		return NewRecord(anyKey.Of(NewSecret(stream))), nil
	})
	call := host.Run(compiled, Record{}, nil)
	response, err := call.Wait()
	if err != nil {
		t.Fatal(err)
	}
	if UnwrapSecret(anyKey.Get(response)) != stream {
		t.Error("stream identity changed")
	}
	if err := errors.Join(host.Cancel(call), host.Discard(stream), host.Close()); err != nil {
		t.Error(err)
	}
}

func TestArrayIndexKeyOrder(t *testing.T) {
	for _, required := range []bool{true, false} {
		var spec Spec
		var req Record
		if required {
			spec = Spec{{"z", Required}, {"10", Required}, {"2", Required}}
		} else {
			req = NewRecord(Field{"z", 1}, Field{"10", 1}).With(Field{"2", 1})
		}
		compiled, err := Compile(MustCompose(PipelineDef{
			Name: "p", Spaces: []*Space{DefineSpace()}, Request: spec,
			Stages: []Stage{MustTerminal(TerminalDef{Response: Spec{}})},
		}))
		if err != nil {
			t.Fatal(err)
		}
		host := NewHost(t.Context(), HostOptions{Assertions: AssertAlways})
		call := host.Run(compiled, req, nil)
		if required {
			wantError(t, call.StartErr(), `Missing required key "2" at pipeline "p" request`)
		} else {
			wantError(t, call.StartErr(), `Undeclared key "2" at pipeline "p" request`)
		}
		if err := host.Close(); err != nil {
			t.Error(err)
		}
	}
}

func TestHandoffEmptySliceIdentity(t *testing.T) {
	in := NewRecord(Field{"x", make([]int, 0, 1)})
	if err := assertHandoff(in.With(), in, nil, nil, "step"); err != nil {
		t.Fatal(err)
	}
	out := in.With(Field{"x", make([]int, 0, 1)})
	wantError(t, assertHandoff(out, in, nil, nil, "step"), `Open-set key "x" was not preserved across handoff at step`)
}

func TestCompileHandlesAndPrototypeTarget(t *testing.T) {
	_, err := Compile(new(Pipeline))
	wantError(t, err, "compile expects a Pipeline created by compose")
	branch := MustBranch(BranchDef{Name: "b", Dynamic: &BranchEdge{}})
	target := MustCompose(PipelineDef{Name: "t", Spaces: []*Space{DefineSpace()}, Stages: []Stage{MustTerminal(TerminalDef{Response: Spec{}})}})
	bound := branch.MustBind(Targets{{Key: "__proto__", Pipeline: target}})
	_, err = Compile(MustCompose(PipelineDef{Name: "p", Spaces: []*Space{DefineSpace()}, Stages: []Stage{bound}}))
	wantError(t, err, `Dynamic branch "b" in pipeline "p" has no targets and no shortCircuit declaration`)
}

func TestHeadersJoinCookies(t *testing.T) {
	headers := HeadersFromHTTP(http.Header{"Cookie": {" a=1", "b=2 "}})
	if value, _, _ := headers.Get("cookie"); value != "a=1; b=2" {
		t.Errorf("got %q", value)
	}
}

type streamBox struct{ stream *Stream[int] }

func (b streamBox) CarriedResources() []Resource { return []Resource{nil, b.stream} }

func TestCarrierDeclarationsStayWithTheContainer(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"nil", "box", "result", "declared", "promoted"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			host := NewHost(t.Context(), HostOptions{Assertions: AssertAlways})
			call := host.Run(compileTerminal(t, func(_ context.Context, _ Record, scope *StageScope) (Record, error) {
				if kind == "promoted" {
					return NewRecord(anyKey.Of(struct{ Carrier }{})), nil
				}
				if kind == "nil" {
					return NewRecord(anyKey.Of(streamBox{})), nil
				}
				stream := counting(t, scope, 1)
				box := streamBox{&stream}
				if kind == "box" {
					return NewRecord(anyKey.Of(box)), nil
				}
				result := Ok(box)
				if kind == "declared" {
					if err := CarryResources(&result, stream); err != nil {
						return Record{}, err
					}
				}
				return NewRecord(anyKey.Of(result)), nil
			}), Record{}, nil)
			_, err := call.Wait()
			if kind == "promoted" {
				var failure *PanicError
				if !errors.As(err, &failure) {
					t.Errorf("carrier error: %v", err)
				}
			} else if kind == "result" {
				wantError(t, err, `Undeclared resource discovered inside value at key "r"`)
			} else if err != nil {
				t.Error(err)
			}
			if err := errors.Join(host.Cancel(call), host.Close()); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestProjectPrototypeKey(t *testing.T) {
	t.Parallel()
	spec := Spec{{"__proto__", Required}}
	inner := MustCompose(PipelineDef{Name: "inner", Spaces: []*Space{DefineSpace()}, Request: spec, Stages: []Stage{
		MustTerminal(TerminalDef{Response: Spec{}, Execute: func(_ context.Context, req Record, _ *StageScope) (Record, error) {
			if req.Len() != 0 {
				t.Errorf("projected record %v", req)
			}
			return Record{}, nil
		}}),
	}})
	outer := MustCompose(PipelineDef{Name: "outer", Spaces: []*Space{DefineSpace()}, Request: spec, Stages: []Stage{inner}})
	compiled, err := Compile(outer)
	if err != nil {
		t.Fatal(err)
	}
	host := NewHost(t.Context(), HostOptions{})
	call := host.Run(compiled, NewRecord(Field{"__proto__", 1}), nil)
	if _, err := call.Wait(); err != nil {
		t.Error(err)
	}
	if err := errors.Join(host.Cancel(call), host.Close()); err != nil {
		t.Error(err)
	}
}

func TestStreamResultCustody(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"ok", "err", "emit", "forward", "replace"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			host := NewHost(t.Context(), HostOptions{Assertions: AssertNever})
			resource := counting(t, &host.Scope, 1)
			item := Ok(1)
			if mode == "err" || mode == "forward" {
				item = Err[int](errors.New("failed"))
			}
			if err := CarryResources(&item, resource); err != nil {
				t.Fatal(err)
			}
			ResourcesIn(item)[0] = nil
			stream, err := NewStream(&host.Scope, StreamOptions{}, func(_ context.Context, _ *Scope, yield Yield[int]) error {
				yield(item)
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if mode == "emit" || mode == "forward" || mode == "replace" {
				stream, err = TransformStream(host, stream, func(value int, out *Emitter[int]) error {
					if mode == "replace" {
						value++
					}
					out.Emit(value)
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			dynamic, _ := AsStream[any](stream)
			reader := openOn(t, host, dynamic)
			got, ok, err := reader.Next()
			if err != nil || !ok {
				t.Fatalf("read %v, %v", ok, err)
			}
			if got.Err != item.Err || got.Err != nil && got.Value != nil {
				t.Errorf("unexpected result value %v, error %v", got.Value, got.Err)
			}
			if err := reader.Discard(); err != nil {
				t.Error(err)
			}
			if mode == "replace" {
				if len(ResourcesIn(got)) != 0 {
					t.Error("replacement inherited the input declaration")
				}
				if err := host.Discard(resource); err != nil {
					t.Error(err)
				}
			} else {
				call := host.Run(compileTerminal(t, func(_ context.Context, _ Record, scope *StageScope) (Record, error) {
					return Record{}, scope.Discard(resource)
				}), NewRecord(anyKey.Of(got)), nil)
				_, err = call.Wait()
				if err := errors.Join(err, host.Cancel(call)); err != nil {
					t.Error(err)
				}
			}
			if err := host.Close(); err != nil {
				t.Error(err)
			}
			host.DrainBackground()
		})
	}
}

func TestStaleDeclarationWithCall(t *testing.T) {
	t.Parallel()
	host := NewHost(t.Context(), HostOptions{Assertions: AssertAlways})
	other := host.Run(compileTerminal(t, func(context.Context, Record, *StageScope) (Record, error) {
		return Record{}, nil
	}), Record{}, nil)
	if _, err := other.Wait(); err != nil {
		t.Fatal(err)
	}
	call := host.Run(compileTerminal(t, func(_ context.Context, _ Record, scope *StageScope) (Record, error) {
		box := &struct {
			Carry
			Call *Call
		}{Call: other}
		if err := CarryResources(box, counting(t, scope, 1)); err != nil {
			return Record{}, err
		}
		ResourcesIn(box)[0] = nil
		return NewRecord(anyKey.Of(box)), nil
	}), Record{}, nil)
	_, err := call.Wait()
	wantError(t, err, `Carried resource not found inside value at key "r"`)
	if err := errors.Join(host.Cancel(other), host.Cancel(call), host.Close()); err != nil {
		t.Error(err)
	}
}

func TestSecretHandleRecognition(t *testing.T) {
	t.Parallel()
	var empty *Secret[int]
	if IsSecret(empty) || UnwrapSecret(empty) != nil {
		t.Error("nil Secret should be null")
	}
	host := NewHost(t.Context(), HostOptions{Assertions: AssertAlways})
	call := host.Run(compileTerminal(t, func(_ context.Context, _ Record, scope *StageScope) (Record, error) {
		box := &struct {
			Secret[int]
			Body Stream[int]
		}{NewSecret(1), counting(t, scope, 1)}
		if IsSecret(box) || UnwrapSecret(box) != box {
			t.Error("wrapper recognized as a Secret")
		}
		return NewRecord(anyKey.Of(box)), nil
	}), Record{}, nil)
	_, err := call.Wait()
	wantError(t, err, `Undeclared resource discovered inside value at key "r"`)
	if err := errors.Join(host.Cancel(call), host.Close()); err != nil {
		t.Error(err)
	}
}

func TestFactoryPrototypeTarget(t *testing.T) {
	t.Parallel()
	branch := MustBranch(BranchDef{Name: "b", Dynamic: &BranchEdge{}, Execute: func(_ context.Context, req Record, scope *BranchScope) (Record, error) {
		if keys := scope.TargetKeys(); len(keys) != 0 {
			t.Errorf("keys %q", keys)
		}
		return scope.To("__proto__", req).Wait()
	}})
	target := MustCompose(PipelineDef{Name: "t", Spaces: []*Space{DefineSpace()}, Stages: []Stage{
		MustTerminal(TerminalDef{Response: Spec{}, Execute: func(context.Context, Record, *StageScope) (Record, error) {
			return Record{}, nil
		}}),
	}})
	bound := branch.MustBindFactory(func() Targets { return Targets{{Key: "__proto__", Pipeline: target}} })
	compiled, err := Compile(MustCompose(PipelineDef{Name: "p", Spaces: []*Space{DefineSpace()}, Stages: []Stage{bound}}))
	if err != nil {
		t.Fatal(err)
	}
	host := NewHost(t.Context(), HostOptions{})
	call := host.Run(compiled, Record{}, nil)
	_, err = call.Wait()
	if err := errors.Join(err, host.Cancel(call), host.Close()); err != nil {
		t.Error(err)
	}
}

func TestNilProducerScope(t *testing.T) {
	t.Parallel()
	_, err := NewStream[int]((*Scope)(nil), StreamOptions{}, nil)
	wantError(t, err, "Invalid Scope passed to createScopedResource")
}

func TestResultMap(t *testing.T) {
	t.Parallel()
	if !IsResult(map[string]any{"ok": true, "value": 1}) || !IsResult(map[string]any{"ok": false, "error": nil}) ||
		IsResult(map[string]any{"ok": true, "error": nil}) || IsResult(map[string]any{"ok": 1, "value": 1}) {
		t.Error("incorrect Result shape check")
	}
}

func TestUnicodeHeaderNames(t *testing.T) {
	t.Parallel()
	headers := Headers{Plain("İ", "value")}
	if headers.Has("i") || !headers.Has("i\u0307") {
		t.Error("incorrect lowercase mapping for İ")
	}
}
