package translatetest

import (
	"context"
	"fmt"
	"io"
	"maps"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
)

type (
	// Hole is an element of a state array without a state.
	Hole struct{}
	// ReadField describes a *roundtrip.ReadField.
	ReadField struct {
		Kind        roundtrip.FieldKind
		Valid       bool
		Text        string
		FragmentIDs []int
	}
	// EmittedField describes a *roundtrip.EmittedField.
	EmittedField struct {
		Kind roundtrip.FieldKind
		ID   int
		Text string
	}
)

// Markers returns the markers of all translation vectors together with further
// ones, for [testvec.RunWith]:
//
//	$absent      ir.Absent
//	$tagged      *roundtrip.TaggedValue
//	$contentRef  *roundtrip.ContentReference
//	$hole        Hole
//	$read        ReadField; see [StateValue]
//	$emitted     EmittedField
//
// A $json whose text contains markers is decoded and compared like the value
// that it describes. Keywords of JSON Schema such as $ref are no markers.
func Markers(more testvec.Markers) testvec.Markers {
	markers := testvec.Markers{
		"$json": decodeJSON,
		"$absent": func(*testvec.Decoder, *jsonx.Object) (any, error) {
			return ir.Absent, nil
		},
		"$hole": func(*testvec.Decoder, *jsonx.Object) (any, error) { return Hole{}, nil },
		"$tagged": func(d *testvec.Decoder, marker *jsonx.Object) (any, error) {
			value, err := d.Decode(marker.Field("$tagged"))
			pair, _ := value.(*jsonx.Array)
			if err != nil || pair.Len() != 2 {
				return nil, fmt.Errorf("want [tag, value]: %w", err)
			}
			tagged := &roundtrip.TaggedValue{Tag: uint64(pair.At(0).(jsonx.Number).Float64()), Value: pair.At(1)}
			if d.Expected {
				return expectedTagged{tagged}, nil
			}
			return tagged, nil
		},
		"$contentRef": func(_ *testvec.Decoder, marker *jsonx.Object) (any, error) {
			raw, _ := marker.Object("$contentRef")
			kind, _ := raw.String("kind")
			reference := &roundtrip.ContentReference{Kind: roundtrip.FieldKind(kind)}
			parts, _ := raw.Array("parts")
			for _, part := range parts.All() {
				if index, ok := part.(jsonx.Number); ok {
					reference.Parts = append(reference.Parts, roundtrip.ReferenceSegment{HashIndex: int(index.Float64()), Whole: true})
					continue
				}
				numbers := FragmentIDs(part)
				reference.Parts = append(reference.Parts, roundtrip.ReferenceSegment{HashIndex: numbers[0], Start: numbers[1], EndExclusive: numbers[2]})
			}
			return reference, nil
		},
		"$read": func(_ *testvec.Decoder, marker *jsonx.Object) (any, error) {
			raw, _ := marker.Object("$read")
			kind, _ := raw.String("kind")
			valid, _ := raw.Bool("valid")
			text, _ := raw.String("text")
			return ReadField{roundtrip.FieldKind(kind), valid, text, FragmentIDs(raw.Field("textFragmentIds"))}, nil
		},
		"$emitted": func(_ *testvec.Decoder, marker *jsonx.Object) (any, error) {
			raw, _ := marker.Object("$emitted")
			kind, _ := raw.String("kind")
			text, _ := raw.String("text")
			return EmittedField{roundtrip.FieldKind(kind), integer(raw, "emittedFieldId"), text}, nil
		},
	}
	for _, keyword := range schemaKeywords {
		markers[keyword] = decodeSchema
	}
	maps.Copy(markers, more)
	return markers
}

// schemaKeywords are members of JSON Schemas that look like markers.
var schemaKeywords = []string{
	"$id", "$schema", "$anchor", "$comment", "$ref", "$defs",
	"$dynamicRef", "$dynamicAnchor", "$recursiveRef", "$recursiveAnchor",
}

func decodeSchema(d *testvec.Decoder, schema *jsonx.Object) (any, error) {
	decoded := jsonx.NewObject()
	for key, value := range schema.All() {
		d.Consume(key)
		member, err := d.Decode(value)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
		decoded.Set(key, member)
	}
	return decoded, nil
}

type expectedTagged struct{ *roundtrip.TaggedValue }

func (want expectedTagged) Match(got any) string {
	tagged, ok := got.(*roundtrip.TaggedValue)
	if !ok || tagged.Tag != want.Tag {
		return fmt.Sprintf("got %v, want tag %d", got, want.Tag)
	}
	return testvec.Diff(want.Value, tagged.Value)
}

func decodeJSON(d *testvec.Decoder, marker *jsonx.Object) (any, error) {
	text, ok := marker.String("$json")
	if !ok {
		return nil, fmt.Errorf("want text")
	}
	value, err := jsonx.Parse(text)
	if err != nil {
		return nil, err
	}
	if d.Expected && !strings.Contains(text, `"$`) {
		return testvec.ExactJSON{Text: text}, nil
	}
	return d.Decode(value)
}

// StateValue converts a state tree to the form in which the markers $read,
// $emitted and $hole decode.
func StateValue(state any) any {
	switch state := state.(type) {
	case *roundtrip.ReadField:
		return ReadField{state.Kind, state.IsValid(), state.Text(), append([]int{}, state.FragmentIDs()...)}
	case *roundtrip.EmittedField:
		return EmittedField{state.Kind, state.ID(), state.Text()}
	case *jsonx.Array:
		array := jsonx.NewArray()
		for _, item := range state.All() {
			if item == jsonx.Undefined {
				array.Append(Hole{})
				continue
			}
			array.Append(StateValue(item))
		}
		return array
	case *jsonx.Object:
		object := jsonx.NewObject()
		for key, value := range state.All() {
			object.Set(key, StateValue(value))
		}
		return object
	}
	return state
}

// Store is a blob store that holds the "blobs" of a vector.
type Store map[string][]byte

// NewStore returns the store that a vector describes, or nil if it states that
// there is none.
func NewStore(c *testvec.Case) jsonx.BlobStore {
	blobs, ok := c.Field("blobs").(*jsonx.Object)
	if !ok {
		return nil
	}
	store := Store{}
	for key, value := range blobs.All() {
		store[key], _ = value.([]byte)
	}
	return store
}

// Get implements jsonx.BlobStore.
func (s Store) Get(_ context.Context, key string) ([]byte, error) { return s[key], nil }

// GetStream implements jsonx.BlobStore.
func (s Store) GetStream(_ context.Context, key string) (io.ReadCloser, error) {
	if s[key] == nil {
		return nil, nil
	}
	return io.NopCloser(strings.NewReader(string(s[key]))), nil
}
