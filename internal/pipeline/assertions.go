package pipeline

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
)

func (r Record) assertPlainObject(context string) error {
	if r.shape != plainRecordShape {
		return fmt.Errorf("Expected plain object at %s", context)
	}
	return nil
}

// assertExactSpec checks that a record has every required key of spec and no key
// outside it.
func assertExactSpec(record Record, spec Spec, context string) error {
	if err := record.assertPlainObject(context); err != nil {
		return err
	}
	for _, slot := range spec {
		if _, ok := record.Get(slot.Key); slot.Presence == Required && !ok {
			return fmt.Errorf(`Missing required key "%s" at %s`, slot.Key, context)
		}
	}
	for key := range record.All() {
		if !spec.get(key).valid() {
			return fmt.Errorf(`Undeclared key "%s" at %s`, key, context)
		}
	}
	return nil
}

// assertHandoff checks that out differs from in only as declared.
func assertHandoff(out, in Record, provides Spec, consumes []string, context string) error {
	if err := out.assertPlainObject(context); err != nil {
		return err
	}
	for _, key := range consumes {
		if _, present := out.Get(key); present && !provides.get(key).valid() {
			return fmt.Errorf(`Consumed key "%s" must be absent after handoff at %s`, key, context)
		}
	}
	for _, slot := range provides {
		if _, present := out.Get(slot.Key); slot.Presence == Required && !present {
			return fmt.Errorf(`Required provided key "%s" missing at %s`, slot.Key, context)
		}
	}
	for _, before := range in.fields {
		key := before.Name
		if slices.Contains(consumes, key) {
			continue
		}
		i := out.index(key)
		if i < 0 {
			return fmt.Errorf(`Non-consumed key "%s" was dropped across handoff at %s`, key, context)
		}
		if after := out.fields[i]; before != after && !provides.get(key).valid() && !sameValue(before.Value, after.Value) {
			return fmt.Errorf(`Open-set key "%s" was not preserved across handoff at %s`, key, context)
		}
	}
	for key := range out.All() {
		if _, known := in.Get(key); !known && !provides.get(key).valid() {
			return fmt.Errorf(`Undeclared key "%s" introduced during handoff at %s`, key, context)
		}
	}
	return nil
}

// verifyOutbound checks that the resources each value contains are those it
// declares. A map anywhere in a shared value can change between handoffs.
func verifyOutbound(record, _ Record) error {
	for key, value := range record.All() {
		inside := findResources(value)
		declared := map[*resource]bool{}
		for _, item := range ResourcesIn(value) {
			if r := resourceOf(item); r != nil {
				declared[r] = true
			}
		}
		for r := range inside.found {
			if !declared[r] {
				return fmt.Errorf(`Undeclared resource discovered inside value at key "%s"`, key)
			}
		}
		if len(inside.found) < len(declared) {
			return fmt.Errorf(`Carried resource not found inside value at key "%s"`, key)
		}
	}
	return nil
}

// findResources looks for resources anywhere inside value. Exchanged values are
// immutable, so reading them without synchronization is safe; the race detector
// reports a stage that breaks this rule.
func findResources(value any) *resourceFinder {
	f := &resourceFinder{found: map[*resource]bool{}, seen: map[visited]bool{}}
	f.walk(reflect.ValueOf(value))
	return f
}

type resourceFinder struct {
	found map[*resource]bool
	seen  map[visited]bool
}

type visited struct {
	pointer uintptr
	length  int
	kind    reflect.Type
}

func (f *resourceFinder) walk(v reflect.Value) {
	if !v.IsValid() || !mayHoldResource(v.Type()) {
		return
	}
	switch v.Kind() {
	case reflect.Interface:
		f.walk(v.Elem())
	case reflect.Pointer:
		if v.IsNil() {
			return
		}
		if v.Type() == reflect.TypeFor[*resource]() {
			f.found[(*resource)(v.UnsafePointer())] = true
			return
		}
		if f.enter(v, 1) {
			f.walk(v.Elem())
		}
	case reflect.Struct:
		if v.Type() == reflect.TypeFor[Carry]() || isSecretType(v.Type()) {
			return // declarations and secret contents are outside the visible graph
		}
		if isStandard(v.Type()) && reflect.PointerTo(v.Type()).Implements(errorType) {
			f.walkWrapped(v)
			return
		}
		if isOpaque(v.Type()) {
			return
		}
		for i := range v.NumField() {
			f.walk(v.Field(i))
		}
	case reflect.Map:
		if f.enter(v, v.Len()) {
			for entries := v.MapRange(); entries.Next(); {
				f.walk(entries.Key())
				f.walk(entries.Value())
			}
		}
	case reflect.Slice:
		if v.Len() > 0 && f.enter(v, v.Len()) {
			for i := range v.Len() {
				f.walk(v.Index(i))
			}
		}
	case reflect.Array:
		for i := range v.Len() {
			f.walk(v.Index(i))
		}
	}
}

// walkWrapped looks into the errors that an error of the standard library wraps.
// Errors are immutable, unlike other values of the standard library.
func (f *resourceFinder) walkWrapped(v reflect.Value) {
	for i := range v.NumField() {
		if t := v.Field(i).Type(); t == errorType || t == reflect.SliceOf(errorType) {
			f.walk(v.Field(i))
		}
	}
}

var errorType = reflect.TypeFor[error]()

func (f *resourceFinder) enter(v reflect.Value, length int) bool {
	key := visited{v.Pointer(), length, v.Type()}
	if f.seen[key] {
		return false
	}
	f.seen[key] = true
	return true
}

// The standard library's synchronization primitives and live pipeline
// objects have private, mutable internals. Their containers are still visible.
func isOpaque(t reflect.Type) bool {
	switch t {
	case reflect.TypeFor[Call](), reflect.TypeFor[scopeState](), reflect.TypeFor[Pipeline](), reflect.TypeFor[Compiled](),
		reflect.TypeFor[resultState](), reflect.TypeFor[cancelNode](), reflect.TypeFor[streamState](), reflect.TypeFor[hostState]():
		return true
	}
	return isStandard(t)
}

// isStandard reports whether t is declared by the standard library.
func isStandard(t reflect.Type) bool {
	root, _, _ := strings.Cut(t.PkgPath(), "/")
	return root != "" && root != "main" && !strings.Contains(root, ".")
}

var resourceTypes sync.Map // reflect.Type → bool

// mayHoldResource excludes types such as strings and byte slices, whose values
// need no visit.
func mayHoldResource(t reflect.Type) bool {
	if may, ok := resourceTypes.Load(t); ok {
		return may.(bool)
	}
	may := reachesInterfaceOrResource(t, map[reflect.Type]bool{})
	resourceTypes.Store(t, may)
	return may
}

func reachesInterfaceOrResource(t reflect.Type, visiting map[reflect.Type]bool) bool {
	if visiting[t] {
		return false // decided by the other parts of the recursive type
	}
	visiting[t] = true
	switch t.Kind() {
	case reflect.Interface:
		return true
	case reflect.Pointer, reflect.Slice, reflect.Array:
		return t == reflect.TypeFor[*resource]() || reachesInterfaceOrResource(t.Elem(), visiting)
	case reflect.Map:
		return reachesInterfaceOrResource(t.Key(), visiting) || reachesInterfaceOrResource(t.Elem(), visiting)
	case reflect.Struct:
		for i := range t.NumField() {
			if reachesInterfaceOrResource(t.Field(i).Type, visiting) {
				return true
			}
		}
	}
	return false
}
