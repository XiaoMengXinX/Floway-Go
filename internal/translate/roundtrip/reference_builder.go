package roundtrip

import (
	"errors"
	"fmt"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

// ReferenceBuilder records the way of text from the upstream to the client. The
// reader and the writer of a stream share one.
type ReferenceBuilder struct {
	fragments  []jsonx.Value
	placements map[int]FragmentPlacement
	nextField  int
}

// FragmentPlacement is where a fragment is in an emitted field, in UTF-16 code
// units. A missing length on a malformed fragment makes the offset unknown (-1).
type FragmentPlacement struct{ FieldID, Start, EndExclusive int }

// NewReferenceBuilder returns an empty builder.
func NewReferenceBuilder() *ReferenceBuilder {
	return &ReferenceBuilder{placements: map[int]FragmentPlacement{}}
}

// Fragments returns the registered pieces of text; the index is the ID.
func (b *ReferenceBuilder) Fragments() []jsonx.Value { return b.fragments }

// Placement returns where a fragment was emitted, if it was.
func (b *ReferenceBuilder) Placement(fragmentID int) (placement FragmentPlacement, ok bool) {
	placement, ok = b.placements[fragmentID]
	return placement, ok
}

// ReadField is the state of a field of the native turn.
type ReadField struct {
	Kind      FieldKind
	text      common.TextAccumulator
	fragments []int
	invalid   bool
}

// NewReadField returns the state of a field without text.
func NewReadField(kind FieldKind) *ReadField { return &ReadField{Kind: kind} }

// Text returns the text received so far. For a JSON field it is the JSON.
func (f *ReadField) Text() string { return f.text.String() }

// FragmentIDs returns the IDs of the pieces of the text.
func (f *ReadField) FragmentIDs() []int { return f.fragments }

// IsValid reports whether Invalidate has not been called.
func (f *ReadField) IsValid() bool { return !f.invalid }

// Invalidate excludes the field from being replaced by a reference.
func (f *ReadField) Invalidate() { f.invalid = true }

// AppendRead registers a piece of upstream text, adds it to the field and
// returns its ID, which belongs into the IR record that carries the text. The
// text may be empty.
func (b *ReferenceBuilder) AppendRead(field *ReadField, value jsonx.Value) (fragmentID int, err error) {
	if field.invalid {
		return 0, errors.New("Cannot append provenance to an invalid field")
	}
	fragmentID = len(b.fragments)
	// A malformed delta is still observable when the subsequent IR append fails.
	b.fragments = append(b.fragments, value)
	text, err := common.ToString(value)
	if err != nil {
		return 0, err
	}
	field.text.Append(text)
	field.fragments = append(field.fragments, fragmentID)
	return fragmentID, nil
}

// EmittedField is the state of a field of the turn sent to the client.
type EmittedField struct {
	Kind   FieldKind
	id     int
	text   common.TextAccumulator
	length int // in UTF-16 code units
}

// NewEmittedField returns the state of a field without text.
func (b *ReferenceBuilder) NewEmittedField(kind FieldKind) *EmittedField {
	field := &EmittedField{Kind: kind, id: b.nextField}
	b.nextField++
	return field
}

// ID returns the number of the field, which counts from 0 in a stream.
func (f *EmittedField) ID() int { return f.id }

// Text returns the text emitted so far.
func (f *EmittedField) Text() string { return f.text.String() }

// AppendEmitted adds text to the field. fragmentIDs are the pieces of which the
// text consists, in order; it is empty for text that the upstream did not send.
func (b *ReferenceBuilder) AppendEmitted(field *EmittedField, text string, fragmentIDs []int) error {
	position := field.length
	field.text.Append(text)
	field.length += jsonx.UTF16Len(text)
	if len(fragmentIDs) == 0 {
		return nil
	}
	for _, id := range fragmentIDs {
		if id < 0 || id >= len(b.fragments) || b.fragments[id] == jsonx.Undefined {
			return fmt.Errorf("Unknown ReferenceBuilder fragment %d", id)
		}
		if _, exists := b.placements[id]; exists {
			return fmt.Errorf("ReferenceBuilder fragment %d has multiple output occurrences", id)
		}
		end, err := fragmentEnd(position, b.fragments[id])
		if err != nil {
			return err
		}
		b.placements[id] = FragmentPlacement{field.id, position, end}
		position = end
	}
	if position != field.length {
		return errors.New("output IR text and its original parts have different lengths")
	}
	return nil
}

// Emission uses the original fragment's length, not the length of its string
// conversion. An unknown offset still records an occurrence before the final
// length check.
func fragmentEnd(start int, fragment jsonx.Value) (int, error) {
	var length int
	switch value := fragment.(type) {
	case string:
		length = jsonx.UTF16Len(value)
	case *jsonx.Array:
		length = value.Len()
	default:
		object, err := common.ReadableObject(fragment, "length")
		if err != nil {
			return 0, err
		}
		switch size := object.Field("length"); size {
		case nil, false:
		case true:
			length = 1
		default:
			if _, err := common.ToString(size); err != nil {
				return 0, err
			}
			n, ok := jsonx.ReadSafeInteger(size)
			if !ok {
				return -1, nil
			}
			length = int(n)
		}
	}
	if start < 0 {
		return -1, nil
	}
	return start + length, nil
}

// SetElement stores a state in an array of a state tree, filling elements that
// are skipped with jsonx.Undefined.
func SetElement(states *jsonx.Array, i int, state jsonx.Value) {
	for states.Len() <= i {
		states.Append(jsonx.Undefined)
	}
	states.Set(i, state)
}

// walkState calls visit for every member of a state with the corresponding
// member of value, in the order of the state.
func walkState(value, state jsonx.Value, visit func(key any, value, state jsonx.Value) error) error {
	switch state := state.(type) {
	case *jsonx.Array:
		items, ok := value.(*jsonx.Array)
		if !ok {
			return jsonx.TypeErrorf("ReferenceBuilder state array does not match its assistant turn")
		}
		for i, child := range state.All() {
			if child == jsonx.Undefined {
				continue
			}
			var item jsonx.Value = jsonx.Undefined
			if i < items.Len() {
				item = items.At(i)
			}
			if err := visit(i, item, child); err != nil {
				return err
			}
		}
	case *jsonx.Object:
		object, ok := value.(*jsonx.Object)
		if !ok {
			return jsonx.TypeErrorf("ReferenceBuilder state object does not match its assistant turn")
		}
		for key, child := range state.All() {
			if err := visit(key, object.Field(key), child); err != nil {
				return err
			}
		}
	}
	return nil
}

// textView returns the text of a field of a turn; ok is false if the value does
// not fit the kind of field.
func textView(kind FieldKind, value jsonx.Value) (text string, ok bool) {
	if kind == TextField {
		text, ok = value.(string)
		return text, ok
	}
	object, ok := value.(*jsonx.Object)
	if !ok {
		return "", false
	}
	return common.JSONText(object), true
}

// TextPlacement is where a field is in a content that can be referenced.
type TextPlacement struct {
	EnclosingText string
	Offset        int // in UTF-16 code units
}

// EmittedFieldPlacements returns the position of every emitted field in the
// contents of the finished source turn, by field ID. A field whose final value
// is not what was emitted has none. textPlacements, which may be nil, names the
// contents that consist of several fields.
func EmittedFieldPlacements(turn, contentState jsonx.Value, textPlacements TextPlacements) (map[int]TextPlacement, error) {
	placements := map[int]TextPlacement{}
	if field, ok := contentState.(*EmittedField); ok {
		if text, ok := textView(field.Kind, turn); ok && text == field.Text() {
			placements[field.id] = TextPlacement{EnclosingText: text}
		}
		return placements, nil
	}
	var visit func(parent, state jsonx.Value) error
	visit = func(parent, state jsonx.Value) error {
		return walkState(parent, state, func(key any, value, state jsonx.Value) error {
			field, ok := state.(*EmittedField)
			if !ok {
				return visit(value, state)
			}
			text, ok := textView(field.Kind, value)
			if !ok || text != field.Text() {
				return nil
			}
			placements[field.id] = TextPlacement{EnclosingText: text}
			part, _ := parent.(*jsonx.Object)
			name, _ := key.(string)
			if placement, ok := textPlacements[part][name]; ok && field.Kind == TextField {
				placements[field.id] = placement
			}
			return nil
		})
	}
	return placements, visit(turn, contentState)
}

// fieldReferencer replaces fields by references and collects the hashes of the
// contents that these refer to.
type fieldReferencer struct {
	builder *ReferenceBuilder
	fields  map[int]placedField // by ID
	hashes  [][]byte
	byHash  map[string]int
}

type placedField struct {
	content *referenceableContent
	offset  int
}

type referenceableContent struct {
	*utf16Text
	hashIndex int // -1 until needed
}

func newFieldReferencer(builder *ReferenceBuilder, placements map[int]TextPlacement) *fieldReferencer {
	r := &fieldReferencer{builder: builder, fields: map[int]placedField{}, byHash: map[string]int{}}
	contents := map[string]*referenceableContent{}
	for id, placement := range placements {
		content := contents[placement.EnclosingText]
		if content == nil {
			content = &referenceableContent{newUTF16Text(placement.EnclosingText), -1}
			contents[placement.EnclosingText] = content
		}
		r.fields[id] = placedField{content, placement.Offset}
	}
	return r
}

// reference returns a reference that restores original, or nil if there is
// none.
func (r *fieldReferencer) reference(original jsonx.Value, field *ReadField) (*ContentReference, error) {
	if len(field.fragments) == 0 {
		return nil, nil
	}
	if ok, err := field.restores(original); !ok || err != nil {
		return nil, err
	}
	type occurrence struct {
		content    *referenceableContent
		start, end int
	}
	occurrences := make([]occurrence, 0, len(field.fragments))
	for _, id := range field.fragments {
		placement, wasEmitted := r.builder.placements[id]
		field, isPlaced := r.fields[placement.FieldID]
		if !wasEmitted || !isPlaced || placement.Start < 0 || placement.EndExclusive < 0 {
			return nil, nil
		}
		start, end := field.offset+placement.Start, field.offset+placement.EndExclusive
		if field.content.slice(start, end) != r.builder.fragments[id] {
			return nil, nil
		}
		occurrences = append(occurrences, occurrence{field.content, start, end})
	}

	reference := &ContentReference{Kind: field.Kind}
	for _, o := range occurrences {
		index := r.hashIndex(o.content)
		if n := len(reference.Parts); n > 0 {
			last := &reference.Parts[n-1]
			if last.HashIndex == index && last.EndExclusive == o.start {
				last.EndExclusive = o.end
				last.Whole = last.Start == 0 && o.end == o.content.length
				continue
			}
		}
		reference.Parts = append(reference.Parts, ReferenceSegment{
			HashIndex: index, Start: o.start, EndExclusive: o.end,
			Whole: o.start == 0 && o.end == o.content.length,
		})
	}
	for i, part := range reference.Parts {
		if part.Whole {
			reference.Parts[i] = ReferenceSegment{HashIndex: part.HashIndex, Whole: true}
		}
	}
	return reference, nil
}

func (r *fieldReferencer) hashIndex(content *referenceableContent) int {
	if content.hashIndex >= 0 {
		return content.hashIndex
	}
	hash := HashContent(content.text)
	index, ok := r.byHash[string(hash)]
	if !ok {
		index = len(r.hashes)
		r.hashes = append(r.hashes, hash)
		r.byHash[string(hash)] = index
	}
	content.hashIndex = index
	return index
}

// restores reports whether the text of the field yields original again, down to
// the order of members and the form of numbers.
func (f *ReadField) restores(original jsonx.Value) (bool, error) {
	if f.invalid {
		return false, nil
	}
	want, ok := textView(f.Kind, original)
	if !ok {
		return false, nil
	}
	if f.Kind == TextField {
		return f.Text() == want, nil
	}
	parsed, err := shared.ParseJSONObject(f.Text(), nil)
	if _, invalid := errors.AsType[*jsonx.SyntaxError](err); invalid {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return common.JSONText(parsed) == want, nil
}
