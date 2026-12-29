package common

import (
	"maps"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// CaptureExtras accumulates the members of a stream chunk that the caller does
// not handle itself into a single object, so that unknown extensions survive
// reassembly. Strings are concatenated, arrays of objects merged by their
// "index", objects merged shallowly, and other values replaced; null is
// ignored. A string that every chunk repeats must therefore be listed in
// knownKeys.
//
// source is not modified, but into may share values with it.
func CaptureExtras(source *jsonx.Object, knownKeys []string, into *jsonx.Object) {
	for key, value := range source.All() {
		if !slices.Contains(knownKeys, key) {
			accumulate(into, key, value)
		}
	}
}

func accumulate(into *jsonx.Object, key string, value jsonx.Value) {
	if value == nil || value == jsonx.Undefined {
		return
	}
	existing, _ := into.Get(key)
	if items, ok := objectArray(value); ok {
		if merged, ok := objectArray(existing); ok {
			if len(items) > 0 {
				into.Set(key, mergeObjectArrays(merged, items))
			}
			return
		}
	}
	into.Set(key, mergeValues(existing, value))
}

// mergeValues joins two strings or two objects, and otherwise returns incoming.
func mergeValues(existing, incoming jsonx.Value) jsonx.Value {
	switch incoming := incoming.(type) {
	case string:
		if existing, ok := existing.(string); ok {
			return jsonx.Concat(existing, incoming)
		}
	case *jsonx.Object:
		if existing, ok := existing.(*jsonx.Object); ok {
			merged := existing.ShallowCopy()
			merged.Assign(incoming)
			return merged
		}
	}
	return incoming
}

// objectArray returns the elements of an array that contains only objects.
func objectArray(value jsonx.Value) ([]*jsonx.Object, bool) {
	array, ok := value.(*jsonx.Array)
	if !ok {
		return nil, false
	}
	items := make([]*jsonx.Object, array.Len())
	for i, item := range array.All() {
		if items[i], ok = item.(*jsonx.Object); !ok {
			return nil, false
		}
	}
	return items, true
}

// mergeObjectArrays merges elements with equal "index" and returns them in
// order of index, followed by those without one in order of arrival.
func mergeObjectArrays(existing, incoming []*jsonx.Object) *jsonx.Array {
	indexed := map[int64]*jsonx.Object{}
	var unindexed []jsonx.Value
	for _, item := range slices.Concat(existing, incoming) {
		index, ok := jsonx.ReadSafeInteger(item.Field("index"))
		switch {
		case !ok || index < 0:
			unindexed = append(unindexed, item.ShallowCopy())
		case indexed[index] == nil:
			indexed[index] = item.ShallowCopy()
		default:
			mergeObjectEntry(indexed[index], item)
		}
	}
	merged := jsonx.NewArray()
	for _, index := range slices.Sorted(maps.Keys(indexed)) {
		merged.Append(indexed[index])
	}
	merged.Append(unindexed...)
	return merged
}

func mergeObjectEntry(target, incoming *jsonx.Object) {
	for key, value := range incoming.All() {
		if key != "index" && value != nil && value != jsonx.Undefined {
			target.Set(key, mergeValues(target.Field(key), value))
		}
	}
}
