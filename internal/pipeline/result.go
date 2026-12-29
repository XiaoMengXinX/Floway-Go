package pipeline

import (
	"errors"
	"fmt"
	"reflect"
	"runtime/debug"
	"strings"
	"sync"
)

func nilPointer(value any) bool {
	v := reflect.ValueOf(value)
	return v.Kind() == reflect.Pointer && v.IsNil()
}

// Result is the outcome of something that may fail in an expected way. It
// failed if and only if Err is not nil; consumers tell failures apart by the
// type of Err. Declare nested resources on the result with [CarryResources].
// Each call to [Ok] or [Err] creates a distinct result. Copies share declarations.
// Compare Value and Err when checking the outcome.
type Result[T any] struct {
	Value   T
	Err     error
	carried *resultState
}

// Copies of a result, including subsequent waits on the same read, share
// identity and see the same declarations.
type resultState struct {
	mu    sync.Mutex
	carry Carry
}

// Ok returns a successful Result.
func Ok[T any](value T) Result[T] { return Result[T]{Value: value, carried: new(resultState)} }

// OkCarrying declares the resources of a response container on its new result.
// Use it again when replacing a stream in the response.
func OkCarrying[T Carrier](value T) Result[T] {
	r := Ok(value)
	r.carried.carry.addResources(ResourcesIn(value))
	return r
}

// Err returns a failed Result. A nil argument represents a thrown null.
func Err[T any](err error) Result[T] {
	if err == nil {
		err = &Thrown{Value: nil}
	}
	return Result[T]{Err: err, carried: new(resultState)}
}

// OK reports whether r is successful.
func (r Result[T]) OK() bool { return r.Err == nil }

// CarriedResources returns the resources declared on this result.
func (r Result[T]) CarriedResources() []Resource {
	if r.carried == nil {
		return nil
	}
	r.carried.mu.Lock()
	defer r.carried.mu.Unlock()
	return r.carried.carry.CarriedResources()
}

func (r *Result[T]) addResultResources(resources []Resource) {
	if r.carried == nil {
		r.carried = new(resultState)
	}
	r.carried.mu.Lock()
	defer r.carried.mu.Unlock()
	r.carried.carry.addResources(resources)
}

// anyResult is a Result of any type.
type anyResult interface{ untyped() Result[any] }

func (r Result[T]) untyped() Result[any] {
	return Result[any]{Value: r.Value, Err: r.Err, carried: r.carried}
}

// An embedded Result promotes untyped but keeps its own declarations.
func isResultType(t reflect.Type) bool {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct || !t.Implements(reflect.TypeFor[anyResult]()) {
		return false
	}
	field, ok := t.FieldByName("carried")
	return ok && len(field.Index) == 1 && field.Type == reflect.TypeFor[*resultState]()
}

// IsResult reports whether a dynamic value is a Result, either of this package
// or an object whose member "ok" is true next to a "value", or false next to an
// "error".
func IsResult(v any) bool {
	if nilPointer(v) {
		return false
	}
	if _, ok := v.(anyResult); ok && isResultType(reflect.TypeOf(v)) {
		return true
	}
	flag, present := resultMember(v, "ok")
	b := reflect.ValueOf(flag)
	if !present || b.Kind() != reflect.Bool {
		return false
	}
	member := "error"
	if b.Bool() {
		member = "value"
	}
	_, present = resultMember(v, member)
	return present
}

func resultMember(v any, name string) (any, bool) {
	if object, ok := v.(interface{ Get(string) (any, bool) }); ok {
		return object.Get(name)
	}
	object := reflect.Indirect(reflect.ValueOf(v))
	switch object.Kind() {
	case reflect.Map:
		key := object.Type().Key()
		if key.Kind() == reflect.String {
			if field := object.MapIndex(reflect.ValueOf(name).Convert(key)); field.IsValid() {
				return field.Interface(), true
			}
		}
	case reflect.Struct:
		for _, field := range reflect.VisibleFields(object.Type()) {
			tag, _, _ := strings.Cut(field.Tag.Get("json"), ",")
			if !field.IsExported() || tag != name {
				continue
			}
			parent := object.Type()
			for _, i := range field.Index[:len(field.Index)-1] {
				outer := parent.Field(i)
				if tag, _, _ := strings.Cut(outer.Tag.Get("json"), ","); tag != "" {
					return nil, false
				}
				parent = outer.Type
				if parent.Kind() == reflect.Pointer {
					parent = parent.Elem()
				}
			}
			if value, err := object.FieldByIndexErr(field.Index); err == nil {
				return value.Interface(), true
			}
		}
	}
	return nil, false
}

// ErrNotResult is the failure of a plugin producer that yields a value for which
// [IsResult] is false.
var ErrNotResult = errors.New("Stream must yield Result values created with ok() or err()")

// ErrAborted is the reason of an abort that states none. Hosts should also use
// it as the cancellation cause when a client disconnects.
var ErrAborted error = abortError{}

type abortError struct{}

func (abortError) Error() string     { return "This operation was aborted" }
func (abortError) ErrorName() string { return "AbortError" }

// TypeError is an error that the reference reports as a JavaScript TypeError.
type TypeError struct{ Message string }

func (e *TypeError) Error() string     { return e.Message }
func (e *TypeError) ErrorName() string { return "TypeError" }

// Thrown carries an arbitrary plugin value where Go needs an error: something a
// plugin threw, the reason of an abort, or the failure in a Result.
type Thrown struct{ Value any }

func (e *Thrown) Error() string { return fmt.Sprint(e.Value) }

// PanicError is a Go panic in a stage, producer, hook or worker.
type PanicError struct {
	// Value is what was passed to panic. It is nil if the goroutine was ended
	// with runtime.Goexit.
	Value any
	Stack []byte
}

// newPanicError must be called while the panic unwinds, to capture its stack.
func newPanicError(value any) *PanicError { return &PanicError{value, debug.Stack()} }

func (e *PanicError) Error() string {
	if e.Value == nil {
		return "goroutine exited"
	}
	return fmt.Sprint(e.Value)
}

// Unwrap returns the panic value if it is an error.
func (e *PanicError) Unwrap() error {
	err, _ := e.Value.(error)
	return err
}

// guard calls work and then done with its error. A panic counts as an error, and
// done runs even if work ends the goroutine.
func guard(work func() error, done func(error)) {
	var err error
	returned := false
	defer func() {
		if !returned {
			err = newPanicError(recover())
		}
		done(err)
	}()
	err = work()
	returned = true
}
