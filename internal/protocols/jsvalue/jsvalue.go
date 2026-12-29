// Package jsvalue reproduces how JavaScript treats wire values of an unexpected
// type, for places where the result reaches clients or upstreams.
package jsvalue

import (
	"math"
	"strconv"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// Truthy reports whether value counts as true in a condition. That includes
// every raw number, because the reference keeps them in objects.
func Truthy(value jsonx.Value) bool {
	switch value := value.(type) {
	case nil:
		return false
	case bool:
		return value
	case string:
		return value != ""
	case jsonx.Number:
		return value.IsRaw() || value.Float64() != 0 && !math.IsNaN(value.Float64())
	}
	return value != jsonx.Undefined
}

// OwnProperties returns the members that enumerating value yields. The elements
// of arrays and the code units of strings are members named by their position. ok
// is false for null and missing values, which cannot be enumerated.
func OwnProperties(value jsonx.Value) (members *jsonx.Object, ok bool) {
	if object, ok := value.(*jsonx.Object); ok {
		return object, true
	}
	members = jsonx.NewObject()
	switch value := value.(type) {
	case *jsonx.Array:
		for i, item := range value.All() {
			members.Set(strconv.Itoa(i), item)
		}
	case string:
		for i, unit := range jsonx.UTF16Units(value) {
			members.Set(strconv.Itoa(i), jsonx.FromUTF16([]uint16{unit}))
		}
	case jsonx.Number:
		if value.IsRaw() {
			members.Set("rawJSON", value.String())
		}
	}
	return members, value != nil && value != jsonx.Undefined
}
