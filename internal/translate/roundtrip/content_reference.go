package roundtrip

import "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"

// FieldKind says how a field of a turn holds text.
type FieldKind string

const (
	TextField FieldKind = "text" // a string
	JSONField FieldKind = "json" // an object, whose text is JSON
)

// ContentReference stands for a field of a turn whose text consists of parts of
// the visible content.
type ContentReference struct {
	Kind  FieldKind
	Parts []ReferenceSegment
}

// ReferenceSegment is a range of a content in UTF-16 code units, or all of it.
type ReferenceSegment struct {
	HashIndex           int
	Whole               bool
	Start, EndExclusive int // unless Whole
}

const (
	textReferenceTag = 65536
	jsonReferenceTag = 65537
)

// mapValue rebuilds a value from the root down. Containers returned by
// transform are descended into, but nothing else is.
func mapValue(value jsonx.Value, transform func(jsonx.Value) (jsonx.Value, error)) (jsonx.Value, error) {
	value, err := transform(value)
	if err != nil {
		return nil, err
	}
	switch value := value.(type) {
	case *jsonx.Array:
		mapped := value.ShallowCopy()
		for i, item := range value.All() {
			item, err := mapValue(item, transform)
			if err != nil {
				return nil, err
			}
			mapped.Set(i, item)
		}
		return mapped, nil
	case *jsonx.Object:
		mapped := value.ShallowCopy()
		for key, item := range value.All() {
			item, err := mapValue(item, transform)
			if err != nil {
				return nil, err
			}
			mapped.Set(key, item)
		}
		return mapped, nil
	}
	return value, nil
}

func tagContentReferences(value jsonx.Value) jsonx.Value {
	tagged, _ := mapValue(value, func(value jsonx.Value) (jsonx.Value, error) {
		reference, ok := value.(*ContentReference)
		if !ok {
			return value, nil
		}
		parts := jsonx.NewArray()
		for _, part := range reference.Parts {
			index := jsonx.Int(int64(part.HashIndex))
			if part.Whole {
				parts.Append(index)
				continue
			}
			parts.Append(jsonx.NewArray(index, jsonx.Int(int64(part.Start)), jsonx.Int(int64(part.EndExclusive))))
		}
		tag := uint64(textReferenceTag)
		if reference.Kind == JSONField {
			tag = jsonReferenceTag
		}
		return &TaggedValue{tag, parts}, nil
	})
	return tagged
}

func untagContentReferences(value jsonx.Value) (jsonx.Value, error) {
	return mapValue(value, func(value jsonx.Value) (jsonx.Value, error) {
		tagged, ok := value.(*TaggedValue)
		if !ok {
			return value, nil
		}
		reference := &ContentReference{}
		switch tagged.Tag {
		case textReferenceTag:
			reference.Kind = TextField
		case jsonReferenceTag:
			reference.Kind = JSONField
		default:
			return value, nil
		}
		parts, isArray := tagged.Value.(*jsonx.Array)
		for _, part := range parts.All() {
			segment, ok := readSegment(part)
			isArray = isArray && ok
			reference.Parts = append(reference.Parts, segment)
		}
		if !isArray {
			return nil, jsonx.TypeErrorf("Thin reference sidecar tag requires reference parts")
		}
		return reference, nil
	})
}

func readSegment(value jsonx.Value) (segment ReferenceSegment, ok bool) {
	if index, ok := readIndex(value); ok {
		return ReferenceSegment{HashIndex: index, Whole: true}, true
	}
	array, _ := value.(*jsonx.Array)
	if array.Len() != 3 {
		return segment, false
	}
	index, ok1 := readIndex(array.At(0))
	start, ok2 := readIndex(array.At(1))
	end, ok3 := readIndex(array.At(2))
	return ReferenceSegment{HashIndex: index, Start: start, EndExclusive: end}, ok1 && ok2 && ok3 && start <= end
}

func readIndex(value jsonx.Value) (int, bool) {
	index, ok := jsonx.ReadSafeInteger(value)
	return int(index), ok && index >= 0 && !jsonx.IsRawNumber(value)
}
