package pipeline

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// object is a JavaScript object of a program. It can carry resources.
type object struct {
	Carry
	*jsonx.Object
}

func newObject(members ...jsonx.Member) *object { return &object{Object: jsonx.NewObject(members...)} }

func objectOf(record Record) *object {
	o := newObject()
	for key, value := range record.All() {
		o.Set(key, value)
	}
	return o
}

func recordOf(value any) Record {
	var fields []Field
	if o, ok := value.(*object); ok {
		for key, member := range o.All() {
			fields = append(fields, Field{key, member})
		}
	}
	return NewRecord(fields...)
}

func objectOfResult(r Result[any]) *object {
	if r.Err != nil {
		var failure any = r.Err
		if t, ok := r.Err.(*Thrown); ok {
			failure = t.Value
		}
		return newObject(jsonx.M("ok", false), jsonx.M("error", failure))
	}
	return newObject(jsonx.M("ok", true), jsonx.M("value", r.Value))
}

// variables are visible to nested bodies, which may run concurrently.
type variables struct {
	parent *variables
	mu     sync.Mutex
	values map[string]any
}

func (v *variables) get(name string) any {
	for ; v != nil; v = v.parent {
		v.mu.Lock()
		value, ok := v.values[name]
		v.mu.Unlock()
		if ok {
			return value
		}
	}
	return jsonx.Undefined
}

func (v *variables) set(name any, value any) {
	if name, ok := name.(string); ok {
		v.mu.Lock()
		defer v.mu.Unlock()
		v.values[name] = value
	}
}

type interpreterScope interface {
	Holder
	Context() context.Context
	Run(*Compiled, Record, any) *Call
	Cancel(*Call) error
	Discard(Resource) error
}

// body executes the program of one lane.
type body struct {
	s     *scenario
	lane  string
	scope interpreterScope
	vars  *variables

	yield   Yield[any]    // in a producer
	emitter *Emitter[any] // in a transform
	suspend func()        // called before waiting, if set
}

func (b *body) nested(lane string, scope interpreterScope) *body {
	return &body{s: b.s, lane: lane, scope: scope, vars: &variables{parent: b.vars, values: map[string]any{}}}
}

// completion is how a list of operations ended, other than by an error.
type completion struct {
	kind  string // "", "break" or "return"
	value any
}

func (b *body) log(tag string, values ...any) { b.s.record(b.lane, tag, values...) }

func (b *body) exec(ops *jsonx.Array) (completion, error) {
	for _, op := range ops.All() {
		done, err := b.do(op.(*jsonx.Array))
		if err != nil || done.kind != "" {
			return done, err
		}
	}
	return completion{}, nil
}

// do executes one operation. Errors are what the program would throw.
func (b *body) do(op *jsonx.Array) (completion, error) {
	arg := func(i int) any {
		if i < op.Len() {
			return op.At(i)
		}
		return jsonx.Undefined
	}
	ops := func(i int) *jsonx.Array { list, _ := arg(i).(*jsonx.Array); return list }
	next := func(err error) (completion, error) { return completion{}, err }

	switch name := arg(0).(string); name {
	case "log":
		if op.Len() == 2 {
			b.log(arg(1).(string))
			return next(nil)
		}
		value, err := b.eval(arg(2))
		if err == nil {
			b.log(arg(1).(string), value)
		}
		return next(err)
	case "let":
		value, err := b.eval(arg(2))
		if err == nil {
			b.vars.set(arg(1), value)
		}
		return next(err)
	case "throw":
		value, err := b.eval(arg(1))
		if err != nil {
			return next(err)
		}
		return next(thrown(value))
	case "return":
		value, err := b.eval(arg(1))
		return completion{"return", value}, err
	case "break":
		return completion{kind: "break"}, nil
	case "yield":
		return next(b.doYield(arg(1)))

	case "next", "to", "run":
		return next(b.start(name, op))
	case "await":
		response, err := b.vars.get(arg(2).(string)).(*Call).Wait()
		if err == nil {
			b.vars.set(arg(1), objectOf(response))
		}
		return next(err)
	case "settle":
		b.settle(arg(1).(string))
		return next(nil)
	case "cancel":
		return next(b.scope.Cancel(b.call(arg(1))))
	case "discard":
		value, err := b.eval(arg(1))
		if err != nil {
			return next(err)
		}
		handle, _ := value.(Resource)
		return next(b.scope.Discard(handle))
	case "open":
		value, err := b.eval(arg(2))
		if err != nil {
			return next(err)
		}
		opened, err := b.open(value)
		if err == nil {
			b.vars.set(arg(1), opened)
		}
		return next(err)

	case "read":
		item, ok, err := b.vars.get(arg(1).(string)).(*Reader[any]).Next()
		if err != nil {
			return next(err)
		}
		b.log("read", iteration(item, ok))
		b.vars.set(arg(2), objectOfResult(item))
		return next(nil)
	case "pull":
		b.vars.set(arg(1), b.vars.get(arg(2).(string)).(*Reader[any]).Start())
		return next(nil)
	case "each":
		for item, err := range b.vars.get(arg(1).(string)).(*Reader[any]).All() {
			if err != nil {
				return next(err)
			}
			b.vars.set(arg(2), objectOfResult(item))
			done, err := b.exec(ops(3))
			if err != nil || done.kind == "return" {
				return done, err
			}
			if done.kind == "break" {
				break
			}
		}
		return next(nil)
	case "readerDiscard":
		switch handle := b.vars.get(arg(1).(string)).(type) {
		case *Reader[any]:
			return next(handle.Discard())
		case *resource:
			return next(handle.discard())
		}
	case "readerReturn":
		// What a JavaScript loop calls when it is left early; leaving a loop over
		// Reader.All has no counterpart.
		b.log("readerReturn", newObject(jsonx.M("done", true)))
		return next(nil)

	case "stream":
		return next(b.newStream(arg(1).(string), arg(2).(*jsonx.Object)))
	case "transform":
		return next(b.newTransform(arg(1).(string), arg(2), ops(3)))
	case "resource":
		return next(b.newResource(arg(1).(string), arg(2).(*jsonx.Object)))
	case "control":
		b.s.mu.Lock()
		r := b.s.resources[arg(1).(string)]
		b.s.mu.Unlock()
		switch arg(2) {
		case "finish":
			return next(r.finish())
		case "fail":
			r.fail()
			return next(nil)
		case "settle":
			r.settle()
			return next(nil)
		}

	case "detach":
		lane := b.s.numbered("detach:" + b.lane)
		return next(b.scope.(interface{ Detach(Worker) error }).Detach(func(_ context.Context, services any, _ *Logger) error {
			worker := b.nested(lane, b.scope)
			worker.vars.set("services", services)
			_, err := worker.exec(ops(1))
			return err
		}))
	case "stageLog":
		return next(b.stageLog(op))
	case "onAbort":
		tag, ctx := arg(1).(string), b.scope.Context()
		b.s.mu.Lock()
		b.s.signals[tag] = append(b.s.signals[tag], ctx)
		b.s.mu.Unlock()
		context.AfterFunc(ctx, func() {
			b.s.record("abort:"+b.lane, tag, reason(ctx))
		})
		return next(nil)

	case "gate", "release":
		value, err := b.eval(arg(1))
		if err != nil {
			return next(err)
		}
		gate := b.s.gate(fmt.Sprint(value))
		if name == "release" {
			close(gate)
			return next(nil)
		}
		if b.suspend != nil {
			b.suspend()
		}
		<-gate
		return next(nil)
	case "abort":
		if op.Len() == 1 {
			b.s.abort(ErrAborted)
			return next(nil)
		}
		value, err := b.eval(arg(1))
		if err == nil {
			b.s.abort(thrown(value))
		}
		return next(err)
	case "close":
		return next(b.s.host.Close())
	case "drain":
		b.s.host.DrainBackground()
		return next(nil)

	case "throws":
		if _, err := b.do(ops(1)); err != nil {
			b.log("threw", err)
		} else {
			b.log("noThrow")
		}
		return next(nil)
	case "try":
		done, err := b.exec(ops(1))
		if handler := ops(3); err != nil && handler != nil {
			b.vars.set(arg(2), err)
			done, err = b.exec(handler)
		}
		if final, finalErr := b.exec(ops(4)); finalErr != nil || final.kind != "" {
			return final, finalErr
		}
		return done, err
	case "if":
		condition, err := b.eval(arg(1))
		if err != nil {
			return next(err)
		}
		if condition == true {
			return b.exec(ops(2))
		}
		return b.exec(ops(3))

	case "emit":
		value, err := b.eval(arg(1))
		if err != nil {
			return next(err)
		}
		return next(catch(func() { b.emitter.Emit(value) }))
	case "fail":
		value, err := b.eval(arg(1))
		if err != nil {
			return next(err)
		}
		return next(catch(func() { b.emitter.Fail(thrown(value)) }))
	case "end":
		return next(catch(b.emitter.End))
	}
	b.s.c.Errorf("invalid vector: operation %v", op.Items())
	return completion{}, errors.New("invalid operation")
}

// catch returns the error that f panics with.
func catch(f func()) (err error) {
	defer func() {
		if value := recover(); value != nil {
			err = value.(error)
		}
	}()
	f()
	return nil
}

func (b *body) call(name any) *Call {
	call, _ := b.vars.get(name.(string)).(*Call)
	return call
}

// start begins a call. JavaScript throws where Go returns a refused call.
func (b *body) start(kind string, op *jsonx.Array) error {
	operands := op.Items()[2:]
	target := ""
	if kind != "next" {
		target, operands = operands[0].(string), operands[1:]
	}
	request, err := b.eval(operands[0])
	if err != nil {
		return err
	}
	var call *Call
	switch kind {
	case "next":
		call = b.scope.(*StepScope).Next(recordOf(request))
	case "to":
		call = b.scope.(*BranchScope).To(target, recordOf(request))
	case "run":
		var services any
		if len(operands) > 1 {
			if services, err = b.eval(operands[1]); err != nil {
				return err
			}
		}
		call = b.scope.Run(b.s.compiled[target], recordOf(request), services)
	}
	if err := call.StartErr(); err != nil {
		return err
	}
	b.vars.set(op.At(1), call)
	return nil
}

// settle waits for a call or a read.
func (b *body) settle(name string) {
	var value any
	var err error
	switch pending := b.vars.get(name).(type) {
	case *Call:
		var response Record
		response, err = pending.Wait()
		value = objectOf(response)
	case *PendingRead[any]:
		item, ok, readErr := pending.Wait()
		value, err = iteration(item, ok), readErr
	default:
		value = pending
	}
	if err != nil {
		b.log("rejected:"+name, err)
	} else {
		b.log("settled:"+name, value)
	}
}

func iteration(item Result[any], ok bool) *object {
	if !ok {
		return newObject(jsonx.M("done", true))
	}
	return newObject(jsonx.M("value", objectOfResult(item)), jsonx.M("done", false))
}

func (b *body) open(value any) (any, error) {
	if stream, ok := AsStream[any](value); ok {
		return stream.Open(b.scope)
	}
	return openResource(b.scope.holder(), resourceOf(value))
}

func (b *body) doYield(raw any) error {
	value, err := b.eval(raw)
	if err != nil {
		return err
	}
	if !IsResult(value) {
		return ErrNotResult
	}
	result := value.(*object)
	if result.Field("ok") == true {
		b.yield.Ok(result.Field("value"))
	} else {
		b.yield.Err(thrown(result.Field("error")))
	}
	return nil
}

func (b *body) moved(options *jsonx.Object) (resources []Resource, calls []*Call, err error) {
	rawResources, _ := options.Array("moveResources")
	for _, raw := range rawResources.All() {
		value, err := b.eval(raw)
		if err != nil {
			return nil, nil, err
		}
		handle, _ := value.(Resource)
		resources = append(resources, handle)
	}
	rawCalls, _ := options.Array("moveCalls")
	for _, name := range rawCalls.All() {
		calls = append(calls, b.call(name))
	}
	return resources, calls, nil
}

func (b *body) newStream(name string, raw *jsonx.Object) error {
	resources, calls, err := b.moved(raw)
	if err != nil {
		return err
	}
	options := StreamOptions{MoveResources: resources, MoveCalls: calls}
	if hook, ok := raw.Object("onDisposeUnopened"); ok {
		options.OnDisposeUnopened = b.hook("unopened:"+name, hook)
	}
	produce := func(scope interpreterScope, yield Yield[any]) error {
		producer := b.nested("stream:"+name, scope)
		producer.yield = yield
		producer.log("factory")
		if failure, ok := raw.Get("factoryThrow"); ok {
			return must(producer.eval(failure)).(error)
		}
		program, _ := raw.Array("producer")
		_, err := producer.exec(program)
		return err
	}
	var stream Stream[any]
	switch scope := b.scope.(type) {
	case *Scope:
		stream, err = NewStream(scope, options, func(_ context.Context, scope *Scope, yield Yield[any]) error { return produce(scope, yield) })
	case *StageScope:
		stream, err = NewStream(scope, options, func(_ context.Context, scope *StageScope, yield Yield[any]) error { return produce(scope, yield) })
	case *StepScope:
		stream, err = NewStream(scope, options, func(_ context.Context, scope *StepScope, yield Yield[any]) error { return produce(scope, yield) })
	case *BranchScope:
		stream, err = NewStream(scope, options, func(_ context.Context, scope *BranchScope, yield Yield[any]) error { return produce(scope, yield) })
	}
	if err != nil {
		return err
	}
	b.name(name, stream.r)
	b.vars.set(name, stream)
	return nil
}

func (b *body) newTransform(name string, rawSource any, rules *jsonx.Array) error {
	value, err := b.eval(rawSource)
	if err != nil {
		return err
	}
	source, _ := AsStream[any](value)
	stream, err := TransformStream(b.scope, source, func(value any, out *Emitter[any]) error {
		transform := b.nested("transform:"+name, nil)
		transform.emitter = out
		transform.vars.set("$value", value)
		transform.log("transform", value)
		for _, item := range rules.All() {
			rule := item.(*jsonx.Object)
			if when, conditional := rule.Get("when"); !conditional || sameValue(when, value) {
				program, _ := rule.Array("do")
				_, err := transform.exec(program)
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	b.name(name, stream.r)
	b.vars.set(name, stream)
	return nil
}

func (b *body) newResource(name string, raw *jsonx.Object) error {
	resources, calls, err := b.moved(raw)
	if err != nil {
		return err
	}
	r, err := createScopedResource(b.scope.holder(), resources, calls, func(r *resource) (resourceHooks, error) {
		b.name(name, r)
		if program, ok := raw.Array("setup"); ok {
			if _, err := b.nested("setup:"+name, &Scope{r.child}).exec(program); err != nil {
				return resourceHooks{}, err
			}
		}
		dispose := func() (func() error, error) {
			b.s.record("dispose:"+name, "dispose")
			return nil, nil
		}
		if raw, ok := raw.Object("dispose"); ok {
			hook := b.hook("dispose:"+name, raw)
			dispose = func() (func() error, error) { return hook(), nil }
		}
		return resourceHooks{
			open: func() (any, error) {
				b.s.record("open:"+name, "open")
				if failure, ok := raw.Get("openThrow"); ok {
					return nil, must(b.eval(failure)).(error)
				}
				return r, nil
			},
			dispose: dispose,
		}, nil
	})
	if err == nil {
		b.vars.set(name, r)
	}
	return err
}

func (b *body) name(name string, r *resource) {
	b.s.mu.Lock()
	defer b.s.mu.Unlock()
	b.s.names[r] = name
	b.s.resources[name] = r
}

// hook converts {"sync": ops} or {"async": ops}. An asynchronous JavaScript
// function runs up to its first wait before it returns to the caller.
func (b *body) hook(lane string, raw *jsonx.Object) func() func() error {
	return func() func() error {
		program := b.nested(lane, nil)
		if ops, ok := raw.Array("sync"); ok {
			if _, err := program.exec(ops); err != nil {
				panic(err)
			}
			return nil
		}
		ops, _ := raw.Array("async")
		suspended, finished := make(chan struct{}), make(chan struct{})
		program.suspend = sync.OnceFunc(func() { close(suspended) })
		var err error
		go func() {
			defer close(finished)
			_, err = program.exec(ops)
		}()
		select {
		case <-suspended:
		case <-finished:
		}
		return func() error {
			<-finished
			return err
		}
	}
}

func (b *body) stageLog(op *jsonx.Array) error {
	args := []any{nil, nil}
	for i, raw := range op.Items()[3:] {
		value, err := b.eval(raw)
		if err != nil {
			return err
		}
		args[i] = value
	}
	fields := func(v any) Fields {
		if o, ok := v.(*object); ok {
			return goValue(o.Object).(Fields)
		}
		return nil
	}
	logger, message := b.scope.(interface{ Log() *Logger }).Log(), op.At(2).(string)
	switch op.At(1) {
	case "debug":
		logger.Debug(message, fields(args[0])...)
	case "info":
		logger.Info(message, fields(args[0])...)
	case "warn":
		logger.Warn(message, fields(args[0])...)
	case "error":
		logger.Error(message, args[0].(error), fields(args[1])...)
	}
	return nil
}

func reason(ctx context.Context) any { return context.Cause(ctx) }

// eval evaluates an expression.
func (b *body) eval(raw any) (any, error) {
	switch raw := raw.(type) {
	case *jsonx.Array:
		items := make([]any, 0, raw.Len())
		for _, item := range raw.All() {
			value, err := b.eval(item)
			if err != nil {
				return nil, err
			}
			items = append(items, value)
		}
		return items, nil
	case *jsonx.Object:
		for key, operand := range raw.All() {
			if strings.HasPrefix(key, "$") {
				return b.evalOperator(key, operand)
			}
		}
		o := newObject()
		for key, member := range raw.All() {
			value, err := b.eval(member)
			if err != nil {
				return nil, err
			}
			o.Set(key, value)
		}
		return o, nil
	}
	return raw, nil
}

func (b *body) evalOperator(operator string, raw any) (any, error) {
	switch operator {
	case "$undefined":
		return jsonx.Undefined, nil
	case "$value":
		return b.vars.get("$value"), nil
	case "$error":
		b.s.mu.Lock()
		defer b.s.mu.Unlock()
		return b.s.errorCalled(raw.(string)), nil
	case "$signal":
		ctx := b.scope.Context()
		if raw == "aborted" {
			return ctx.Err() != nil, nil
		}
		return reason(ctx), nil
	case "$":
		name, path, nested := strings.Cut(raw.(string), "/")
		value := b.vars.get(name)
		for nested {
			var key string
			key, path, nested = strings.Cut(path, "/")
			value = value.(*object).Field(key)
		}
		return value, nil
	}

	operand, err := b.eval(raw)
	if err != nil {
		return nil, err
	}
	switch operator {
	case "$ok":
		return newObject(jsonx.M("ok", true), jsonx.M("value", operand)), nil
	case "$err":
		return newObject(jsonx.M("ok", false), jsonx.M("error", operand)), nil
	case "$isStream":
		return IsStream(operand), nil
	case "$isResource":
		return IsResource(operand), nil
	case "$is":
		pair := operand.([]any)
		return sameValue(pair[0], pair[1]), nil
	case "$merge":
		merged := newObject()
		for _, part := range operand.([]any) {
			merged.Assign(part.(*object).Object)
		}
		return merged, nil
	case "$carry":
		pair := operand.([]any)
		items, ok := pair[1].([]any)
		if !ok {
			items = pair[1:]
		}
		for i, item := range items {
			if item == jsonx.Undefined {
				items[i] = nil
			}
		}
		return pair[0], CarryResources(pair[0], items)
	}
	return nil, fmt.Errorf("unknown operator %s", operator)
}
