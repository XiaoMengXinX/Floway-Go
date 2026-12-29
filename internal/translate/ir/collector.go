package ir

import (
	"math"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

// Collector accumulates records into the document that they describe and
// rejects records that do not fit it. It never modifies values it is given, so
// several collectors may receive the same records.
type Collector struct {
	state     *jsonx.Object
	lifecycle *lifecycle
	// owned holds the containers of state that did not come from a record and may
	// therefore be modified in place.
	owned map[jsonx.Value]bool
	// texts holds the append targets, by path, so that appending does not copy
	// what is already there.
	texts map[string]*common.TextAccumulator
}

// NewCollector returns a collector whose document is {"choices": []}.
func NewCollector() *Collector {
	choices := jsonx.NewArray()
	state := jsonx.NewObject(jsonx.M("choices", choices))
	return &Collector{
		state: state, lifecycle: newLifecycle(),
		owned: map[jsonx.Value]bool{state: true, choices: true},
		texts: map[string]*common.TextAccumulator{},
	}
}

// State returns the document. The object stays the same while its content
// changes.
func (c *Collector) State() *jsonx.Object { return c.state }

// Value returns the current value at path, or jsonx.Undefined.
func (c *Collector) Value(path Path) jsonx.Value { return ValueAt(c.state, path) }

// ValueOrAbsent is [Collector.Value], except that a call_id still missing when
// its item has ended is [Absent].
func (c *Collector) ValueOrAbsent(path Path) jsonx.Value {
	value := c.Value(path)
	if value != jsonx.Undefined {
		return value
	}
	node, units, ok := resolvePath(path, c.state)
	if ok && node.absent && len(units) > 0 && c.lifecycle.isClosed(units[len(units)-1].Path) {
		return Absent
	}
	return jsonx.Undefined
}

// IsOpen reports whether path is that of a unit that has begun and not ended.
func (c *Collector) IsOpen(path Path) bool { return c.lifecycle.isOpen(path) }

// Apply processes a record. changed is false for a write without effect.
func (c *Collector) Apply(record Record) (changed bool, err error) {
	if write, ok := record.(Write); ok {
		return c.applyWrite(write)
	}
	return true, c.applyEvent(record)
}

func (c *Collector) applyWrite(write Write) (changed bool, err error) {
	path := write.Path
	if isUndefined(write.Value) {
		return false, jsonx.TypeErrorf("output IR writes cannot carry undefined")
	}
	node, units, resolved := resolvePath(path, c.state)
	if err := c.lifecycle.requireWritable(units, path); err != nil {
		return false, err
	}
	if len(path) == 0 {
		return false, jsonx.TypeErrorf("output IR writes require a property path")
	}
	parentPath, key := path[:len(path)-1], path[len(path)-1]
	parent := c.Value(parentPath)
	current := member(parent, key)
	switch container := parent.(type) {
	case *jsonx.Object:
		if write.Kind == Initialize && current != jsonx.Undefined {
			return false, errInitialized()
		}
	case *jsonx.Array:
		if write.Kind == Initialize && current != jsonx.Undefined {
			return false, errInitialized()
		}
		if index, ok := key.(int); !ok || index < 0 || index > container.Len() {
			return false, jsonx.TypeErrorf("output IR array write requires a contiguous nonnegative index")
		}
	default:
		if parent == jsonx.Undefined {
			return false, jsonx.TypeErrorf("Missing output IR path: %s", parentPath.Key())
		}
		return false, jsonx.TypeErrorf("output IR write parent must be an object or array")
	}

	if write.Kind == Append {
		if !resolved || !node.append {
			return false, jsonx.TypeErrorf("output IR append requires an append-target path: %s", path.Key())
		}
		existing, ok := current.(string)
		if !ok {
			return false, jsonx.TypeErrorf("output IR append requires a string target")
		}
		text, ok := write.Value.(string)
		if !ok {
			return false, jsonx.TypeErrorf("output IR append requires a string value")
		}
		if text == "" {
			return false, nil
		}
		c.set(parentPath, key, c.appendText(path, existing, text))
		return true, nil
	}

	if !resolved {
		return false, jsonx.TypeErrorf("output IR path is not part of the output IR schema: %s", path.Key())
	}
	if write.Kind == Initialize {
		if err := validateValue(path.Join(), node, write.Value, true, requireEmptyAppendTargets); err != nil {
			return false, err
		}
		c.set(parentPath, key, write.Value)
		if node.unit != "" {
			c.lifecycle.openUnit(units)
		}
		return true, nil
	}
	if write.Value == Absent {
		if !node.absent {
			return false, errAbsent(path)
		}
		if current != jsonx.Undefined {
			return false, jsonx.TypeErrorf("IRAbsent may only be assigned to an absent target")
		}
	} else if err := validateValue(path.Join(), node, write.Value, false, rejectAppendTargets); err != nil {
		return false, err
	}
	if identical(current, write.Value) {
		return false, nil
	}
	c.set(parentPath, key, write.Value)
	return true, nil
}

func errInitialized() error {
	return jsonx.TypeErrorf("output IR initialize requires an absent target")
}

func requireEmptyAppendTargets(path Path, node *schemaNode, value jsonx.Value) error {
	if node.append && value != any("") {
		return jsonx.TypeErrorf("output IR append target must initialize to an empty string: %s", path.Key())
	}
	return nil
}

func rejectAppendTargets(path Path, node *schemaNode, _ jsonx.Value) error {
	if node.append {
		return jsonx.TypeErrorf("output IR append target cannot be assigned: %s", path.Key())
	}
	return nil
}

// identical is JavaScript's Object.is.
func identical(a, b jsonx.Value) bool {
	left, ok1 := a.(jsonx.Number)
	right, ok2 := b.(jsonx.Number)
	if !ok1 || !ok2 {
		return a == b
	}
	if left.IsRaw() || right.IsRaw() {
		// Raw numbers are objects and only occur in opaque values.
		return false
	}
	x, y := left.Float64(), right.Float64()
	return math.IsNaN(x) && math.IsNaN(y) || x == y && math.Signbit(x) == math.Signbit(y)
}

func (c *Collector) appendText(path Path, existing, text string) string {
	key := path.Key()
	target := c.texts[key]
	if target == nil || target.String() != existing {
		target = &common.TextAccumulator{}
		target.Append(existing)
		c.texts[key] = target
	}
	target.Append(text)
	return target.String()
}

// set stores a value in the container at parentPath, after replacing every
// container on the way that came from a record by a copy.
func (c *Collector) set(parentPath Path, key any, value jsonx.Value) {
	var container jsonx.Value = c.state
	for _, step := range parentPath {
		child := member(container, step)
		if !c.owned[child] {
			child = shallowCopy(child)
			c.owned[child] = true
			setMember(container, step, child)
		}
		container = child
	}
	setMember(container, key, value)
}

func shallowCopy(container jsonx.Value) jsonx.Value {
	if array, ok := container.(*jsonx.Array); ok {
		return array.ShallowCopy()
	}
	return container.(*jsonx.Object).ShallowCopy()
}

func setMember(container jsonx.Value, key any, value jsonx.Value) {
	array, ok := container.(*jsonx.Array)
	if !ok {
		container.(*jsonx.Object).Set(key.(string), value)
		return
	}
	if index := key.(int); index < array.Len() {
		array.Set(index, value)
		return
	}
	array.Append(value)
}

func (c *Collector) applyEvent(event Record) error {
	if _, ok := event.(Finish); ok {
		return c.lifecycle.requireFinishable()
	}
	unit, ok := EndedUnit(event)
	if !ok {
		return nil
	}
	value := c.Value(unit.Path)
	if value == jsonx.Undefined {
		return jsonx.TypeErrorf("output IR %s does not exist: %s", unit.Kind, unit.Path.Key())
	}
	node, units, resolved := resolvePath(unit.Path, c.state)
	if !resolved || len(units) == 0 {
		return jsonx.TypeErrorf("output IR %s does not exist: %s", unit.Kind, unit.Path.Key())
	}
	if err := c.lifecycle.closeUnit(units); err != nil {
		return err
	}
	return validateComplete(unit.Path, node, value)
}
