package host

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"sync"
	"time"
	"weak"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	js "modernc.org/quickjs"
	"modernc.org/quickjs/intl"
)

type realm struct {
	origin   time.Time
	mu       sync.Mutex
	vm       *js.VM
	dispatch js.Value
	sources  map[string]string
	serial   int
	pending  map[int]chan outcome
	funcs    map[int]callback
	imports  map[reflect.Value]int
	handles  map[int]any

	refs     map[int]weak.Pointer[Reference]
	released []int
	current  context.Context

	routeRequests uint64
}
type outcome struct {
	value any
	err   error
}
type callback func(context.Context, []any) (any, error)

func newRealm() (*realm, error) {
	vm, err := js.NewVM()
	if err != nil {
		return nil, err
	}
	r := &realm{origin: time.Now(), vm: vm, sources: map[string]string{}, pending: map[int]chan outcome{}, funcs: map[int]callback{}, handles: map[int]any{}, refs: map[int]weak.Pointer[Reference]{}}
	vm.SetWTF8(true)
	// QuickJS counts TLS stack slots, with more than one slot per JS call.
	// The Node fixtures recurse past 5000 calls before stack exhaustion.
	vm.SetMaxStackSize(16384)
	vm.SetModuleLoader(func(_ *js.VM, name string) (string, error) {
		s, ok := r.sources[name]
		if !ok {
			return "", fmt.Errorf("Cannot find module '%s'", name)
		}
		r.sources[name] = ""
		return "import.meta.url=" + jsonx.Quote(name) + ";" + s, nil
	}, nil)
	if err = intl.Register(vm); err == nil {
		err = vm.RegisterHostFunc("__floway", r.receive)
	}
	if err == nil {
		r.dispatch, err = vm.EvalValue(bridgeSource+platformSource+webSource+officialHonoSource+officialZodSource+modulesSource+nodeSource+languageSource+entrySource, js.EvalGlobal)
	}
	if err != nil {
		vm.Close()
		return nil, err
	}
	return r, nil
}
func (r *realm) close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dispatch.Free()
	err := r.vm.Close()
	r.vm = nil
	return err
}

func (r *realm) next() int { r.serial++; return r.serial }

// The lock protects a turn, not the lifetime of a promise. IO and timers
// settle on subsequent turns, allowing another call to enter the same realm.
func (r *realm) run(ctx context.Context, op string, args ...any) (any, error) {
	var id int
	ch := make(chan outcome, 1)
	err := func() error {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.vm == nil {
			return errors.New("QuickJS realm closed")
		}
		id = r.next()
		r.pending[id] = ch
		err := r.turn(ctx, id, op, args)
		if err != nil {
			delete(r.pending, id)
		}
		return err
	}()
	if err != nil {
		return nil, err
	}
	select {
	case result := <-ch:
		return result.value, result.err
	case <-ctx.Done():
		r.mu.Lock()
		delete(r.pending, id)
		r.mu.Unlock()
		return nil, context.Cause(ctx)
	}
}

func rejection(err error) []byte {
	return []byte(`["a",false,["error","Error",` + jsonx.Quote(err.Error()) + `]]`)
}

// The caller holds the realm lock. Handles allocated before an encoding
// failure never reach JS, so its finalizers cannot release them.
func (r *realm) encodeArgs(args any) (data []byte, err error) {
	first := r.serial + 1
	defer func() {
		if cause := recover(); cause != nil {
			err = fmt.Errorf("%v", cause)
		}
		if err != nil {
			for id := first; id <= r.serial; id++ {
				delete(r.handles, id)
				delete(r.funcs, id)
			}
			for key, id := range r.imports {
				if id >= first {
					delete(r.imports, key)
				}
			}
		}
	}()
	return jsonx.Encode(r.encode(args))
}

func (r *realm) turn(ctx context.Context, id int, op string, args any) error {
	r.current = ctx
	defer func() { r.current = nil }()
	encoded, err := r.encodeArgs(args)
	if err != nil {
		if op != "resolve" {
			return err
		}
		// Reject only the JS promise that owns this callback result.
		encoded = rejection(err)
	}
	// Request callbacks can take several collections to release. Bound the gap
	// between collections at request boundaries, never on each streamed chunk.
	// QuickJS restores its adaptive threshold after the next collection.
	if op == "request" || op == "modelsCatalog" {
		r.routeRequests++
		if r.routeRequests%128 == 0 {
			r.vm.SetGCThreshold(0)
		}
	}
	dead := r.released
	r.released = nil
	_, err = r.dispatch.Call(js.UndefinedValue, id, op, string(encoded), dead)
	if err == nil {
		for {
			if _, err = r.vm.ExecutePendingJobs(); err != nil {
				break
			}
			var tick any
			tick, err = r.dispatch.Call(js.UndefinedValue, 0, "ticks", "[]", nil)
			if err != nil || tick != true {
				break
			}
		}
	}
	if e, ok := err.(*js.Error); ok {
		return &Exception{Name: e.Name, Message: e.Message, Stack: e.Stack}
	}
	return err
}

func (r *realm) receive(args []any) (any, error) {
	action, id := args[0].(string), args[1].(int)
	if action == "init" {
		b, e := jsonx.Encode(r.encode(bindings(r.origin)))
		return string(b), e
	}
	if action == "release" {
		delete(r.funcs, id)
		delete(r.handles, id)
		return nil, nil
	}
	raw, err := jsonx.Parse(args[2].(string))
	if err != nil {
		return nil, err
	}
	v := r.decode(raw)
	switch action {
	case "ok", "throw":
		if ch := r.pending[id]; ch != nil {
			delete(r.pending, id)
			if action == "ok" {
				ch <- outcome{value: v}
			} else {
				ch <- outcome{err: asError(v)}
			}
		}
		return nil, nil
	case "call", "async":
		fn := r.funcs[id]
		ctx := r.current
		params := v.(*jsonx.Array).Items()
		if action == "async" {
			token := args[3].(int)
			go func() {
				result, err := invoke(ctx, fn, params)
				r.mu.Lock()
				defer r.mu.Unlock()
				if r.vm != nil {
					if turnErr := r.turn(ctx, token, "resolve", []any{err == nil, returned(result, err)}); turnErr != nil {
						for id, ch := range r.pending {
							delete(r.pending, id)
							ch <- outcome{err: turnErr}
						}
					}
				}
			}()
			return nil, nil
		}
		result, err := invoke(&callbackContext{ctx, r}, fn, params)
		b, encodeErr := r.encodeArgs([]any{err == nil, returned(result, err)})
		if encodeErr != nil {
			b = rejection(encodeErr)
		}
		return string(b), nil
	}
	return nil, errors.New("Unknown bridge action")
}

// A synchronous bridge callback can call another JS function before the
// current VM turn ends. Only that callback owns this context.
type callbackContext struct {
	context.Context
	realm *realm
}

func (r *realm) direct(args ...any) (any, error) {
	encoded, err := r.encodeArgs(args)
	if err != nil {
		return nil, err
	}
	result, err := r.dispatch.Call(js.UndefinedValue, 0, "direct", string(encoded), nil)
	if err != nil {
		return nil, err
	}
	data, err := jsonx.Parse(str(result))
	if err != nil {
		return nil, err
	}
	pair := asArray(data)
	v := r.decode(pair.At(1))
	if pair.At(0) != true {
		return nil, asError(v)
	}
	return v, nil
}

// A host panic escaping RegisterHostFunc permanently invalidates the VM.
// Convert malformed JS arguments and host validation panics at this boundary.
func invoke(ctx context.Context, fn callback, args []any) (value any, err error) {
	defer func() {
		if p := recover(); p != nil {
			switch e := p.(type) {
			case runtime.Error:
				err = jsonx.TypeErrorf("%s", e.Error())
			case error:
				err = e
			default:
				err = fmt.Errorf("%v", e)
			}
		}
	}()
	return fn(ctx, args)
}

func returned(v any, err error) any {
	if err != nil {
		return err
	}
	return v
}
func asError(v any) error {
	if e, ok := v.(error); ok {
		return e
	}
	return &pipeline.Thrown{Value: v}
}

func (r *realm) ref(id int) *Reference {
	if ref := r.refs[id].Value(); ref != nil {
		return ref
	}
	ref := &Reference{r, id}
	w := weak.Make(ref)
	r.refs[id] = w
	runtime.AddCleanup(ref, func(id int) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.refs[id] == w {
			delete(r.refs, id)
			r.released = append(r.released, id)
		}
	}, id)
	return ref
}
