package pipeline

import (
	"reflect"
	"runtime"
	"sync"
	"weak"
)

// A resource can itself capture the target through its producer. Keep both
// ends weak here. The owner scope keeps the resource alive throughout custody.
type declarationKey struct {
	typ reflect.Type
	ptr weak.Pointer[byte]
}

var declarations = struct {
	sync.RWMutex
	byObject map[declarationKey][]weak.Pointer[Resource]
}{byObject: make(map[declarationKey][]weak.Pointer[Resource])}

func declarationTarget(target any) *byte {
	v := reflect.ValueOf(target)
	switch v.Kind() {
	case reflect.Slice:
		if v.Cap() == 0 || v.Type().Elem().Size() == 0 {
			return nil
		}
	case reflect.Pointer:
		if v.Type().Elem().Size() == 0 {
			return nil
		}
	case reflect.Map:
	default:
		return nil
	}
	return (*byte)(v.UnsafePointer())
}

func forgetDeclarations(key declarationKey) {
	declarations.Lock()
	delete(declarations.byObject, key)
	declarations.Unlock()
}

func declareOnObject(target any, resources []Resource) bool {
	ptr := declarationTarget(target)
	if ptr == nil {
		return false
	}
	defer runtime.KeepAlive(target)
	key := declarationKey{reflect.TypeOf(target), weak.Make(ptr)}
	declarations.Lock()
	defer declarations.Unlock()
	refs, exists := declarations.byObject[key]
	if !exists {
		runtime.AddCleanup(ptr, forgetDeclarations, key)
	}
next:
	for _, item := range resources {
		r := resourceOf(item)
		for _, ref := range refs {
			if old := ref.Value(); old != nil && resourceOf(*old) == r {
				continue next
			}
		}
		refs = append(refs, r.weakHandle(item))
	}
	declarations.byObject[key] = refs
	return true
}

// Preserve the concrete Stream type when retrieving a declaration. The
// resource owns its boxed handles, shared across all declaring objects.
func (r *resource) weakHandle(item Resource) weak.Pointer[Resource] {
	for _, h := range r.handles {
		if *h == item {
			return weak.Make(h)
		}
	}
	r.handles = append(r.handles, &item)
	return weak.Make(&item)
}

func objectResources(target any) []Resource {
	ptr := declarationTarget(target)
	if ptr == nil {
		return nil
	}
	defer runtime.KeepAlive(target)
	declarations.RLock()
	defer declarations.RUnlock()
	if len(declarations.byObject) == 0 {
		return nil
	}
	key := declarationKey{reflect.TypeOf(target), weak.Make(ptr)}
	var items []Resource
	for _, ref := range declarations.byObject[key] {
		if h := ref.Value(); h != nil {
			items = append(items, *h)
		}
	}
	return items
}
