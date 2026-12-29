package ir

import (
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// visitor sees every described value before its type is checked.
type visitor func(path Path, node *schemaNode, value jsonx.Value) error

// validateValue checks a value about to be written against its schema. Missing
// members are not an error, since they may follow until the unit ends.
func validateValue(path Path, node *schemaNode, value jsonx.Value, allowAbsent bool, visit visitor) error {
	if isUndefined(value) {
		return errUndefined(path)
	}
	if node.kind == nullableNode {
		if value == nil {
			return visit(path, node, value)
		}
		node = node.of
	}
	if err := visit(path, node, value); err != nil {
		return err
	}
	switch node.kind {
	case stringNode:
		if value == Absent {
			if !allowAbsent {
				return jsonx.TypeErrorf("IRAbsent must be assigned directly to call_id")
			}
			if !node.absent {
				return errAbsent(path)
			}
			return nil
		}
		if _, ok := value.(string); !ok {
			return jsonx.TypeErrorf("output IR value must be a string: %s", path.Key())
		}
	case numberNode:
		if !jsonx.IsNumber(value) || jsonx.IsRawNumber(value) {
			return jsonx.TypeErrorf("output IR value must be a number: %s", path.Key())
		}
	case arrayNode:
		items, ok := value.(*jsonx.Array)
		if !ok {
			return jsonx.TypeErrorf("output IR value must be an array: %s", path.Key())
		}
		for i, item := range items.All() {
			if err := validateValue(append(path, i), node.of, item, allowAbsent, visit); err != nil {
				return err
			}
		}
	case objectNode, unionNode:
		members, ok := value.(*jsonx.Object)
		if !ok {
			return jsonx.TypeErrorf("output IR value must be an object: %s", path.Key())
		}
		if node.variant(value) == nil {
			return jsonx.TypeErrorf("output IR value has an unknown variant: %s", path.Key())
		}
		for key, item := range members.All() {
			child := node.child(key, value)
			if child == nil {
				return jsonx.TypeErrorf("output IR value has no field %s: %s", key, path.Key())
			}
			if err := validateValue(append(path, key), child, item, allowAbsent, visit); err != nil {
				return err
			}
		}
	case opaqueNode:
		return validatePlain(path, value)
	}
	return nil
}

// validatePlain requires JSON at every depth.
func validatePlain(path Path, value jsonx.Value) error {
	switch value := value.(type) {
	case *jsonx.Array:
		for i, item := range value.All() {
			if err := validatePlain(append(path, i), item); err != nil {
				return err
			}
		}
	case *jsonx.Object:
		for key, item := range value.All() {
			if err := validatePlain(append(path, key), item); err != nil {
				return err
			}
		}
	default:
		if isUndefined(value) {
			return errUndefined(path)
		}
		if value == Absent {
			return errAbsent(path)
		}
	}
	return nil
}

// validateComplete requires every member that an ended unit must have.
func validateComplete(path Path, node *schemaNode, value jsonx.Value) error {
	node = node.variant(value)
	if node == nil {
		return nil
	}
	switch value := value.(type) {
	case *jsonx.Array:
		if node.kind != arrayNode {
			return nil
		}
		for i, item := range value.All() {
			if err := validateComplete(append(path, i), node.of, item); err != nil {
				return err
			}
		}
	case *jsonx.Object:
		if node.kind != objectNode {
			return nil
		}
		if !hasAny(value, node.requiresAnyOf) {
			return jsonx.TypeErrorf("output IR value requires one of %s: %s", strings.Join(node.requiresAnyOf, ", "), path.Key())
		}
		for _, field := range node.fields {
			item, ok := value.Get(field.name)
			if !ok {
				if !field.optional {
					return jsonx.TypeErrorf("output IR value requires field %s: %s", field.name, path.Key())
				}
				continue
			}
			if err := validateComplete(append(path, field.name), field.node, item); err != nil {
				return err
			}
		}
	}
	return nil
}

// hasAny reports whether object has one of the keys, or none are listed.
func hasAny(object *jsonx.Object, keys []string) bool {
	for _, key := range keys {
		if object.Has(key) {
			return true
		}
	}
	return len(keys) == 0
}

func errUndefined(path Path) error {
	return jsonx.TypeErrorf("output IR values cannot contain undefined: %s", path.Key())
}

func errAbsent(path Path) error {
	return jsonx.TypeErrorf("IRAbsent is not allowed at %s", path.Key())
}
