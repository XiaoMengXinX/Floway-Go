package ir

import (
	"strconv"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// Path leads from the root of the document to a value. Its elements are strings
// for object members and ints for array elements.
type Path []any

// Key returns the path as compact JSON, for use as a map key and in messages.
func (p Path) Key() string {
	key := make([]byte, 0, 64)
	key = append(key, '[')
	for i, element := range p {
		if i > 0 {
			key = append(key, ',')
		}
		if index, ok := element.(int); ok {
			key = strconv.AppendInt(key, int64(index), 10)
			continue
		}
		key = append(key, '"')
		key = jsonx.AppendEscaped(key, element.(string))
		key = append(key, '"')
	}
	return string(append(key, ']'))
}

// Join returns a new path with elements added.
func (p Path) Join(elements ...any) Path {
	joined := make(Path, 0, len(p)+len(elements))
	return append(append(joined, p...), elements...)
}

// UnitKind is the kind of a part of the document with a life cycle.
type UnitKind string

const (
	ChoiceUnit UnitKind = "choice"
	ItemUnit   UnitKind = "item"
	PartUnit   UnitKind = "part"
)

// Unit is a unit and where it is.
type Unit struct {
	Kind UnitKind
	Path Path
}

// unitMembers are the arrays that hold the units of each nesting level.
var unitMembers = []struct {
	kind   UnitKind
	member string
}{{ChoiceUnit, "choices"}, {ItemUnit, "items"}, {PartUnit, "content"}}

// UnitPath returns the path of the unit with the given indexes, one for every
// nesting level.
func UnitPath(kind UnitKind, indexes ...int) (Path, error) {
	for i, level := range unitMembers {
		if level.kind != kind {
			continue
		}
		if len(indexes) != i+1 {
			return nil, jsonx.TypeErrorf("output IR %s paths take %d indices, got %d", kind, i+1, len(indexes))
		}
		return unitPath(indexes...), nil
	}
	return nil, jsonx.TypeErrorf("The output IR schema has no %s unit", kind)
}

func unitPath(indexes ...int) Path {
	path := make(Path, 0, 2*len(indexes))
	for i, index := range indexes {
		path = append(path, unitMembers[i].member, index)
	}
	return path
}

// ChoicePath returns the path of a choice.
func ChoicePath(choice int) Path { return unitPath(choice) }

// ItemPath returns the path of an item.
func ItemPath(choice, item int) Path { return unitPath(choice, item) }

// PartPath returns the path of a content part.
func PartPath(choice, item, part int) Path { return unitPath(choice, item, part) }

// ValueAt returns the value at path below root, or jsonx.Undefined.
func ValueAt(root jsonx.Value, path Path) jsonx.Value {
	for _, key := range path {
		root = member(root, key)
	}
	return root
}

// member returns an own property of a container, or jsonx.Undefined.
func member(container jsonx.Value, key any) jsonx.Value {
	switch container := container.(type) {
	case *jsonx.Object:
		if index, ok := key.(int); ok {
			key = strconv.Itoa(index)
		}
		return container.Field(key.(string))
	case *jsonx.Array:
		if key == "length" {
			return jsonx.Int(int64(container.Len()))
		}
		index, ok := key.(int)
		if text, isText := key.(string); isText {
			var err error
			index, err = strconv.Atoi(text)
			ok = err == nil && strconv.Itoa(index) == text
		}
		if ok && index >= 0 && index < container.Len() {
			return container.At(index)
		}
	}
	return jsonx.Undefined
}

// IsItemPath reports whether path is exactly that of an item. root is the
// document.
func IsItemPath(path Path, root *jsonx.Object) bool { return isUnitPath(path, root, ItemUnit) }

// IsPartPath reports whether path is exactly that of a content part. root is
// the document.
func IsPartPath(path Path, root *jsonx.Object) bool { return isUnitPath(path, root, PartUnit) }

func isUnitPath(path Path, root *jsonx.Object, kind UnitKind) bool {
	node, _, ok := resolvePath(path, root)
	return ok && node.unit == kind
}

// EndedUnit returns the unit that a record ends, if any.
func EndedUnit(record Record) (unit Unit, ok bool) {
	switch record := record.(type) {
	case PartEnd:
		return Unit{PartUnit, PartPath(record.Choice, record.Item, record.Part)}, true
	case ItemEnd:
		return Unit{ItemUnit, ItemPath(record.Choice, record.Item)}, true
	case ChoiceEnd:
		return Unit{ChoiceUnit, ChoicePath(record.Choice)}, true
	}
	return Unit{}, false
}

// recordOwnerPaths returns the paths of the units that a record concerns, from
// the inside out: those around a write, or the one that is ended.
func recordOwnerPaths(record Record, root *jsonx.Object) []Path {
	if unit, ok := EndedUnit(record); ok {
		return []Path{unit.Path}
	}
	write, ok := record.(Write)
	if !ok {
		return nil
	}
	_, units, _ := resolvePath(write.Path, root)
	paths := make([]Path, 0, len(units))
	for i := len(units) - 1; i >= 0; i-- {
		paths = append(paths, units[i].Path)
	}
	return paths
}
