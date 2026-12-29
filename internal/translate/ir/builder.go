package ir

import (
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// Builder creates the records of a stream. Every operation is checked at once;
// those that succeed and change something are queued until [Builder.Drain].
type Builder struct {
	collector *Collector
	queue     []Record
	choices   map[int]*ChoiceHandle
	// initialized holds the key of every path that was ever written as a value or
	// part of one, for Handle.Ensure.
	initialized map[string]bool
}

// NewBuilder returns a builder for one stream.
func NewBuilder() *Builder {
	return &Builder{collector: NewCollector(), choices: map[int]*ChoiceHandle{}, initialized: map[string]bool{}}
}

// Collector returns the collector that has received every record so far.
func (b *Builder) Collector() *Collector { return b.collector }

// State returns the document built so far.
func (b *Builder) State() *jsonx.Object { return b.collector.State() }

// Initialize creates a value.
func (b *Builder) Initialize(path Path, value jsonx.Value) error {
	return b.set(Write{Kind: Initialize, Path: path, Value: value})
}

// Assign sets or replaces a value.
func (b *Builder) Assign(path Path, value jsonx.Value) error {
	return b.set(Write{Kind: Assign, Path: path, Value: value})
}

func (b *Builder) set(write Write) error {
	if err := b.emit(write); err != nil {
		return err
	}
	b.markInitialized(write.Path.Join(), write.Value)
	return nil
}

func (b *Builder) markInitialized(path Path, value jsonx.Value) {
	b.initialized[path.Key()] = true
	switch value := value.(type) {
	case *jsonx.Array:
		for i, item := range value.All() {
			b.markInitialized(append(path, i), item)
		}
	case *jsonx.Object:
		for key, item := range value.All() {
			b.markInitialized(append(path, key), item)
		}
	}
}

// Append adds text to an append target. value must be a string. fragmentIDs is
// copied; see [Write.FragmentIDs].
func (b *Builder) Append(path Path, value jsonx.Value, fragmentIDs []int) error {
	return b.emit(Write{Kind: Append, Path: path, Value: value, FragmentIDs: slices.Clone(fragmentIDs)})
}

// Event adds a record that is not a write.
func (b *Builder) Event(event Record) error { return b.emit(event) }

func (b *Builder) emit(record Record) error {
	changed, err := b.collector.Apply(record)
	if err != nil {
		return err
	}
	if changed {
		b.queue = append(b.queue, record)
	}
	return nil
}

// Drain removes the queued records and returns them.
func (b *Builder) Drain() []Record {
	records := b.queue
	b.queue = nil
	return records
}

// Usage assigns the given usage fields, creating the usage object if there is
// none.
func (b *Builder) Usage(fields *jsonx.Object) error {
	if !b.State().Has("usage") {
		if err := b.Initialize(Path{"usage"}, jsonx.NewObject()); err != nil {
			return err
		}
	}
	for key, value := range fields.All() {
		if err := b.Assign(Path{"usage", key}, value); err != nil {
			return err
		}
	}
	return nil
}

// Choice returns the handle of a choice, which it creates if index is the next
// one.
func (b *Builder) Choice(index int) (*ChoiceHandle, error) {
	if choice := b.choices[index]; choice != nil {
		return choice, nil
	}
	if index != len(b.choices) {
		return nil, jsonx.RangeErrorf("output IR choice index is out of sequence: %d", index)
	}
	path := ChoicePath(index)
	if err := b.Initialize(path, jsonx.NewObject(jsonx.M("items", jsonx.NewArray()))); err != nil {
		return nil, err
	}
	choice := &ChoiceHandle{Handle: Handle{b, path, index, true}}
	b.choices[index] = choice
	return choice, nil
}

// Item creates the next item of a choice, which is created as well if needed.
func (b *Builder) Item(choice int, value *jsonx.Object) (*ItemHandle, error) {
	parent, err := b.Choice(choice)
	if err != nil {
		return nil, err
	}
	index := parent.items
	path := ItemPath(choice, index)
	if err := b.Initialize(path, value); err != nil {
		return nil, err
	}
	parent.items++
	return &ItemHandle{Handle: Handle{b, path, index, true}, choice: choice}, nil
}

// Handle gives access to a unit. Paths given to its methods are relative to the
// unit.
type Handle struct {
	builder *Builder
	path    Path
	index   int
	open    bool
}

// Path returns the path of the unit.
func (h *Handle) Path() Path { return h.path }

// Index returns the position of the unit among its siblings.
func (h *Handle) Index() int { return h.index }

// IsOpen reports whether the unit has not been ended through the handle.
func (h *Handle) IsOpen() bool { return h.open }

// AbsolutePath returns path relative to the root of the document.
func (h *Handle) AbsolutePath(path ...any) Path { return h.path.Join(path...) }

// Current returns the value at path, or jsonx.Undefined.
func (h *Handle) Current(path ...any) jsonx.Value {
	return h.builder.collector.Value(h.AbsolutePath(path...))
}

// Initialize is [Builder.Initialize].
func (h *Handle) Initialize(path Path, value jsonx.Value) error {
	return h.builder.Initialize(h.AbsolutePath(path...), value)
}

// Assign is [Builder.Assign].
func (h *Handle) Assign(path Path, value jsonx.Value) error {
	return h.builder.Assign(h.AbsolutePath(path...), value)
}

// Append is [Builder.Append].
func (h *Handle) Append(path Path, value jsonx.Value, fragmentIDs []int) error {
	return h.builder.Append(h.AbsolutePath(path...), value, fragmentIDs)
}

// Ensure initializes the value at path unless a value was written there before,
// on its own or as part of a larger one.
func (h *Handle) Ensure(path Path, initial jsonx.Value) error {
	absolute := h.AbsolutePath(path...)
	if h.builder.initialized[absolute.Key()] {
		return nil
	}
	return h.builder.Initialize(absolute, initial)
}

// end emits the event that ends the unit, unless that has happened.
func (h *Handle) end(event Record) error {
	if !h.open {
		return nil
	}
	if err := h.builder.Event(event); err != nil {
		return err
	}
	h.open = false
	return nil
}

// ChoiceHandle is the [Handle] of a choice.
type ChoiceHandle struct {
	Handle
	items int
}

// End ends the choice, whose items must have ended. Repeated calls have no
// effect.
func (h *ChoiceHandle) End(reason FinishReason) error {
	return h.end(ChoiceEnd{Choice: h.index, FinishReason: reason})
}

// ItemHandle is the [Handle] of an item.
type ItemHandle struct {
	Handle
	choice int
	parts  []*PartHandle
}

// Part creates the next content part of the item.
func (h *ItemHandle) Part(value *jsonx.Object) (*PartHandle, error) {
	index := len(h.parts)
	path := PartPath(h.choice, h.index, index)
	if err := h.builder.Initialize(path, value); err != nil {
		return nil, err
	}
	part := &PartHandle{Handle{h.builder, path, index, true}, h.choice, h.index}
	h.parts = append(h.parts, part)
	return part, nil
}

// End ends the open parts of the item and then the item. status may be empty.
// Repeated calls have no effect.
func (h *ItemHandle) End(status Status) error {
	if !h.open {
		return nil
	}
	for _, part := range h.parts {
		if err := part.End(); err != nil {
			return err
		}
	}
	return h.end(ItemEnd{Choice: h.choice, Item: h.index, Status: status})
}

// PartHandle is the [Handle] of a content part.
type PartHandle struct {
	Handle
	choice, item int
}

// End ends the part. Repeated calls have no effect.
func (h *PartHandle) End() error {
	return h.end(PartEnd{Choice: h.choice, Item: h.item, Part: h.index})
}
