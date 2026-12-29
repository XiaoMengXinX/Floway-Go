package ir

import "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"

// UnitQueue is a FIFO in which a writer keeps units that it cannot open yet, so
// that they are opened in the order of the document. The zero value is empty.
type UnitQueue[T any] struct{ units []T }

// Enqueue adds a unit at the end.
func (q *UnitQueue[T]) Enqueue(unit T) { q.units = append(q.units, unit) }

// Head returns the first unit; ok is false if the queue is empty.
func (q *UnitQueue[T]) Head() (unit T, ok bool) {
	if len(q.units) == 0 {
		return unit, false
	}
	return q.units[0], true
}

// DropHead removes the first unit of a queue that is not empty.
func (q *UnitQueue[T]) DropHead() {
	clear(q.units[:1])
	q.units = q.units[1:]
}

// UnitIndexAllocator numbers the native units, such as content blocks, that
// represent units of the document in a stream. The zero value is ready to use.
type UnitIndexAllocator struct {
	open map[string]int
	next int
}

// Open assigns the next index, counting from 0, to the unit at path. Indexes are
// not reused.
func (a *UnitIndexAllocator) Open(path Path) (int, error) {
	key := path.Key()
	if _, ok := a.open[key]; ok {
		return 0, jsonx.TypeErrorf("output IR unit is already open: %s", key)
	}
	if a.open == nil {
		a.open = map[string]int{}
	}
	index := a.next
	a.open[key] = index
	a.next++
	return index, nil
}

// Get returns the index of an open unit.
func (a *UnitIndexAllocator) Get(path Path) (int, error) {
	key := path.Key()
	index, ok := a.open[key]
	if !ok {
		return 0, jsonx.TypeErrorf("Unknown open output IR unit: %s", key)
	}
	return index, nil
}

// Close forgets an open unit. The same path may be opened again.
func (a *UnitIndexAllocator) Close(path Path) error {
	if _, err := a.Get(path); err != nil {
		return err
	}
	delete(a.open, path.Key())
	return nil
}

// UnitRegistry associates paths with whatever a writer keeps for them. The zero
// value is empty.
type UnitRegistry[T any] struct{ units map[string]T }

// Set stores the value for path.
func (r *UnitRegistry[T]) Set(path Path, unit T) {
	if r.units == nil {
		r.units = map[string]T{}
	}
	r.units[path.Key()] = unit
}

// Get returns the value for path.
func (r *UnitRegistry[T]) Get(path Path) (unit T, ok bool) {
	unit, ok = r.units[path.Key()]
	return unit, ok
}

// Delete removes the value for path.
func (r *UnitRegistry[T]) Delete(path Path) { delete(r.units, path.Key()) }

// ForRecord returns the value for the innermost unit that the record writes to
// or ends and that has one. root is the document.
func (r *UnitRegistry[T]) ForRecord(record Record, root *jsonx.Object) (unit T, ok bool) {
	for _, path := range recordOwnerPaths(record, root) {
		if unit, ok := r.Get(path); ok {
			return unit, true
		}
	}
	return unit, false
}
