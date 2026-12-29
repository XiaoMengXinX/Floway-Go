package testvec

import (
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type (
	// Map is a JavaScript Map in insertion order.
	Map struct{ Entries [][2]any }
	// Set is a JavaScript Set in insertion order.
	Set struct{ Items []any }
	// Stream is an asynchronous sequence that ends with Err if that is set.
	Stream struct {
		Items []any
		Err   *Error
	}
	// Error is an error described by a vector.
	Error struct {
		Name    string
		Message string
		// Cause is nil unless the vector states one, else usually an *Error.
		Cause any
		// Fields holds the other fields, such as code, decoded and in order.
		Fields []jsonx.Member
		// Raw holds all fields as written.
		Raw *jsonx.Object

		source error // what ErrorOf described
	}
	// ExactJSON is an expected value whose serialization must equal Text.
	ExactJSON struct{ Text string }
)

// MarkerFunc decodes a marker object, which has the member the function is
// registered for. It declares every other member that it accounts for with
// [Decoder.Consume]; any member left over makes the vector invalid.
type MarkerFunc func(d *Decoder, marker *jsonx.Object) (any, error)

// Markers maps marker keys such as "$signal" to their decoders. An entry takes
// precedence over a built-in marker of the same name.
type Markers map[string]MarkerFunc

// Decoder turns vector JSON into Go values.
type Decoder struct {
	markers       Markers
	keepUndefined bool
	// Expected is set while decoding a value that a result is compared with, as
	// opposed to an input.
	Expected bool
	consumed []string // see Consume
}

// Consume declares that the running [MarkerFunc] takes the given sibling
// members of its marker into account, whether or not they are present.
func (d *Decoder) Consume(keys ...string) { d.consumed = append(d.consumed, keys...) }

// Decode returns the value that v describes.
func (d *Decoder) Decode(v any) (any, error) {
	switch v := v.(type) {
	case *jsonx.Array:
		items, err := d.decodeAll(v)
		return jsonx.NewArray(items...), err
	case *jsonx.Object:
		if decoded, isMarker, err := d.decodeMarker(v); isMarker {
			return decoded, err
		}
		object := jsonx.NewObject()
		for key, value := range v.All() {
			if strings.HasPrefix(key, "$") {
				return nil, fmt.Errorf("unknown marker %s", key)
			}
			decoded, err := d.Decode(value)
			if err != nil {
				return nil, err
			}
			if d.keepUndefined {
				object.Define(key, decoded)
			} else {
				object.Set(key, decoded)
			}
		}
		return object, nil
	}
	return v, nil
}

// decodeMarker applies the marker that accounts for every member of object. With
// several markers present, as in {"$stream", "$error"}, that is the one of which
// the others are siblings, whatever their order.
func (d *Decoder) decodeMarker(object *jsonx.Object) (decoded any, isMarker bool, err error) {
	var failures []error
	for key := range object.All() {
		decode := d.markers[key]
		if decode == nil {
			decode = builtinMarkers[key]
		}
		if decode == nil {
			continue
		}
		scope := &Decoder{markers: d.markers, Expected: d.Expected, keepUndefined: d.keepUndefined}
		decoded, err := decode(scope, object)
		if err == nil {
			err = onlyMembers(object, append(scope.consumed, key)...)
		}
		if err == nil {
			return decoded, true, nil
		}
		failures = append(failures, fmt.Errorf("%s: %w", key, err))
	}
	return nil, failures != nil, errors.Join(failures...)
}

// onlyMembers returns an error if object has a member not listed in known.
func onlyMembers(object *jsonx.Object, known ...string) error {
	for key := range object.All() {
		if !slices.Contains(known, key) {
			return fmt.Errorf("unexpected member %q", key)
		}
	}
	return nil
}

func (d *Decoder) decodeAll(array *jsonx.Array) ([]any, error) {
	items := make([]any, 0, array.Len())
	for _, item := range array.All() {
		decoded, err := d.Decode(item)
		if err != nil {
			return nil, err
		}
		items = append(items, decoded)
	}
	return items, nil
}

// isErrorDescription tells the description of an error from another value that
// was thrown, such as an error event of a protocol, which has a message as well.
func isErrorDescription(object *jsonx.Object) bool {
	_, hasName := object.String("name")
	_, hasMessage := object.String("message")
	return hasName && hasMessage
}

// Error decodes the description of an error.
func (d *Decoder) Error(raw *jsonx.Object) (*Error, error) {
	decoded := &Error{Raw: raw}
	for key, field := range raw.All() {
		if key == "native" {
			continue
		}
		if object, ok := field.(*jsonx.Object); ok && key == "cause" && isErrorDescription(object) {
			cause, err := d.Error(object)
			if err != nil {
				return nil, fmt.Errorf("cause: %w", err)
			}
			decoded.Cause = cause
			continue
		}
		value, err := d.Decode(field)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
		isText := true
		switch key {
		case "name":
			decoded.Name, isText = value.(string)
		case "message":
			decoded.Message, isText = value.(string)
		case "cause":
			decoded.Cause = value
		default:
			decoded.Fields = append(decoded.Fields, jsonx.M(key, value))
		}
		if !isText {
			return nil, fmt.Errorf("%s: want text, got %T", key, value)
		}
	}
	return decoded, nil
}

var builtinMarkers Markers

func init() {
	builtinMarkers = Markers{
		"$undefined": func(*Decoder, *jsonx.Object) (any, error) { return jsonx.Undefined, nil },
		"$bytes": textMarker("$bytes", func(text string) (any, error) {
			return base64.StdEncoding.DecodeString(text)
		}),
		"$rawNumber": textMarker("$rawNumber", func(text string) (any, error) { return jsonx.RawNumber(text) }),
		"$bigint": textMarker("$bigint", func(text string) (any, error) {
			value, ok := new(big.Int).SetString(text, 10)
			if !ok {
				return nil, fmt.Errorf("bad integer %q", text)
			}
			return value, nil
		}),
		"$number": textMarker("$number", decodeNumber),
		"$date":   textMarker("$date", func(text string) (any, error) { return time.Parse(time.RFC3339Nano, text) }),
		"$utf8": func(d *Decoder, marker *jsonx.Object) (any, error) {
			text, err := member[string](d, marker, "$utf8")
			return []byte(jsonx.ToWellFormed(text)), err
		},
		"$json": func(d *Decoder, marker *jsonx.Object) (any, error) {
			text, err := member[string](d, marker, "$json")
			if err != nil {
				return nil, err
			}
			if d.Expected {
				return ExactJSON{text}, nil
			}
			return jsonx.Parse(text)
		},
		"$utf16":    decodeUTF16,
		"$map":      decodeMap,
		"$set":      decodeSet,
		"$stream":   decodeStream,
		"$error":    decodeError,
		"$lazyText": decodeLazyText,
		"$repeat":   decodeRepeat,
		"$concat": func(d *Decoder, marker *jsonx.Object) (any, error) {
			parts, err := member[*jsonx.Array](d, marker, "$concat")
			if err != nil {
				return nil, err
			}
			return concat(parts.Items())
		},
		"$object":  decodeObject,
		"$pattern": decodePattern,
		"$sha256": func(d *Decoder, marker *jsonx.Object) (any, error) {
			d.Consume("byteLength")
			return decodeDigest(marker, "$sha256", "byteLength")
		},
		"$digest": func(d *Decoder, marker *jsonx.Object) (any, error) {
			digest, ok := marker.Object("$digest")
			if !ok {
				return nil, fmt.Errorf("want an object")
			}
			if err := onlyMembers(digest, "sha256", "length"); err != nil {
				return nil, err
			}
			return decodeDigest(digest, "sha256", "length")
		},
	}
}

// member decodes one member of a marker and requires it to have type T.
func member[T any](d *Decoder, marker *jsonx.Object, key string) (T, error) {
	var typed T
	value, err := d.Decode(marker.Field(key))
	if err != nil {
		return typed, err
	}
	typed, ok := value.(T)
	if !ok {
		return typed, fmt.Errorf("%s: want %T, got %T", key, typed, value)
	}
	return typed, nil
}

func textMarker(key string, convert func(string) (any, error)) MarkerFunc {
	return func(d *Decoder, marker *jsonx.Object) (any, error) {
		text, err := member[string](d, marker, key)
		if err != nil {
			return nil, err
		}
		return convert(text)
	}
}

func decodeNumber(text string) (any, error) {
	switch text {
	case "NaN":
		return jsonx.Float(math.NaN()), nil
	case "Infinity":
		return jsonx.Float(math.Inf(1)), nil
	case "-Infinity":
		return jsonx.Float(math.Inf(-1)), nil
	case "-0":
		return jsonx.Float(math.Copysign(0, -1)), nil
	}
	return nil, fmt.Errorf("unknown number %q", text)
}

func decodeUTF16(_ *Decoder, marker *jsonx.Object) (any, error) {
	array, ok := marker.Array("$utf16")
	if !ok {
		return nil, fmt.Errorf("want an array")
	}
	units := make([]uint16, 0, array.Len())
	for _, item := range array.All() {
		unit, ok := jsonx.ReadSafeInteger(item)
		if !ok || unit < 0 || unit > math.MaxUint16 {
			return nil, fmt.Errorf("bad code unit %v", item)
		}
		units = append(units, uint16(unit))
	}
	return jsonx.FromUTF16(units), nil
}

func (d *Decoder) entries(marker *jsonx.Object, key string) ([][2]any, error) {
	array, err := member[*jsonx.Array](d, marker, key)
	if err != nil {
		return nil, err
	}
	entries := make([][2]any, 0, array.Len())
	for _, item := range array.All() {
		pair, _ := item.(*jsonx.Array)
		if pair.Len() != 2 {
			return nil, fmt.Errorf("want [key, value] pairs")
		}
		entries = append(entries, [2]any{pair.At(0), pair.At(1)})
	}
	return entries, nil
}

func decodeMap(d *Decoder, marker *jsonx.Object) (any, error) {
	entries, err := d.entries(marker, "$map")
	return &Map{entries}, err
}

func decodeObject(d *Decoder, marker *jsonx.Object) (any, error) {
	entries, err := d.entries(marker, "$object")
	object := jsonx.NewObject()
	for _, entry := range entries {
		key, ok := entry[0].(string)
		if !ok {
			return nil, fmt.Errorf("want string keys")
		}
		object.Set(key, entry[1])
	}
	return object, err
}

func decodeSet(d *Decoder, marker *jsonx.Object) (any, error) {
	items, err := member[*jsonx.Array](d, marker, "$set")
	return &Set{items.Items()}, err
}

func decodeStream(d *Decoder, marker *jsonx.Object) (any, error) {
	items, err := member[*jsonx.Array](d, marker, "$stream")
	if err != nil {
		return nil, err
	}
	d.Consume("$error")
	stream := &Stream{Items: items.Items()}
	if marker.Has("$error") {
		stream.Err, err = d.markedError(marker)
	}
	return stream, err
}

func decodeError(d *Decoder, marker *jsonx.Object) (any, error) { return d.markedError(marker) }

func (d *Decoder) markedError(marker *jsonx.Object) (*Error, error) {
	raw, ok := marker.Object("$error")
	if !ok {
		return nil, fmt.Errorf("want an object")
	}
	return d.Error(raw)
}

func decodeLazyText(d *Decoder, marker *jsonx.Object) (any, error) {
	// Chunk descriptors are data even when nested $json appears in an expected value.
	d.Expected = false
	chunks, err := member[*jsonx.Array](d, marker, "$lazyText")
	if err != nil {
		return nil, err
	}
	decoded, err := LazyChunks(chunks)
	return jsonx.NewText(decoded...), err
}

// LazyChunks converts decoded {"kind", "text" | "blob"} objects.
func LazyChunks(array *jsonx.Array) ([]jsonx.LazyChunk, error) {
	chunks := make([]jsonx.LazyChunk, 0, array.Len())
	for _, item := range array.All() {
		chunk, _ := item.(*jsonx.Object)
		kind, _ := chunk.String("kind")
		text, isText := chunk.String("text")
		raw, isBlob := chunk.Object("blob")
		if kind == "inline" && isText && chunk.Len() == 2 {
			chunks = append(chunks, jsonx.InlineChunk(text))
			continue
		}
		if kind != "blob" || !isBlob || chunk.Len() != 2 {
			return nil, fmt.Errorf("chunk is neither inline text nor a blob")
		}
		blob, err := BlobRef(raw)
		if err != nil {
			return nil, err
		}
		chunks = append(chunks, jsonx.BlobChunk(blob))
	}
	return chunks, nil
}

// BlobRef converts an object with the fields of an ExternalBlobRef.
func BlobRef(raw *jsonx.Object) (jsonx.BlobRef, error) {
	var blob jsonx.BlobRef
	if err := onlyMembers(raw, "fileKey", "encoding", "rawByteLength", "textByteLength", "jsonEscapedByteLength", "sha256", "textHash"); err != nil {
		return blob, err
	}
	blob.TextHashPresent = raw.Has("textHash")
	for _, field := range []struct {
		key    string
		target *string
	}{
		{"fileKey", &blob.FileKey},
		{"encoding", (*string)(&blob.Encoding)},
		{"sha256", &blob.SHA256},
		{"textHash", &blob.TextHash},
	} {
		text, ok := raw.String(field.key)
		if !ok && (field.key != "textHash" || raw.Has("textHash")) {
			return blob, fmt.Errorf("%s is not text: %v", field.key, raw.Field(field.key))
		}
		*field.target = text
	}
	for _, field := range []struct {
		key    string
		target *int64
	}{
		{"rawByteLength", &blob.RawByteLength},
		{"textByteLength", &blob.TextByteLength},
		{"jsonEscapedByteLength", &blob.JSONEscapedByteLength},
	} {
		number, ok := raw.Number(field.key)
		if !ok || number.Float64() != math.Trunc(number.Float64()) {
			return blob, fmt.Errorf("%s is not an integer: %v", field.key, raw.Field(field.key))
		}
		*field.target = int64(number.Float64())
	}
	return blob, nil
}

func decodeRepeat(d *Decoder, marker *jsonx.Object) (any, error) {
	value, err := d.Decode(marker.Field("$repeat"))
	if err != nil {
		return nil, err
	}
	var unit, rawCount any
	switch value := value.(type) {
	case *jsonx.Array:
		if value.Len() != 2 {
			return nil, fmt.Errorf("want [value, count]")
		}
		unit, rawCount = value.At(0), value.At(1)
	case *jsonx.Object:
		if err := onlyMembers(value, "of", "count"); err != nil {
			return nil, err
		}
		unit, rawCount = value.Field("of"), value.Field("count")
	}
	count, ok := jsonx.ReadSafeInteger(rawCount)
	if !ok || count < 0 {
		return nil, fmt.Errorf("bad count %v", rawCount)
	}
	parts := make([]any, count)
	for i := range parts {
		parts[i] = unit
	}
	return concat(parts)
}

// concat joins parts that are all text or all bytes.
func concat(parts []any) (any, error) {
	var texts []string
	var data []byte
	for _, part := range parts {
		switch part := part.(type) {
		case string:
			texts = append(texts, part)
		case []byte:
			data = append(data, part...)
		default:
			return nil, fmt.Errorf("cannot concatenate %T", part)
		}
	}
	if data == nil {
		return jsonx.Concat(texts...), nil
	}
	if texts != nil {
		return nil, fmt.Errorf("cannot concatenate text and bytes")
	}
	return data, nil
}

func decodePattern(_ *Decoder, marker *jsonx.Object) (any, error) {
	pattern, _ := marker.Object("$pattern")
	length, ok1 := jsonx.ReadSafeInteger(pattern.Field("length"))
	mul, ok2 := jsonx.ReadSafeInteger(pattern.Field("mul"))
	add, ok3 := jsonx.ReadSafeInteger(pattern.Field("add"))
	if !ok1 || !ok2 || !ok3 || pattern.Len() != 3 {
		return nil, fmt.Errorf("want length, mul and add")
	}
	data := make([]byte, length)
	for i := range data {
		data[i] = byte(int64(i)*mul + add)
	}
	return data, nil
}

func decodeDigest(raw *jsonx.Object, hashKey, lengthKey string) (any, error) {
	digest, ok1 := raw.String(hashKey)
	length, ok2 := jsonx.ReadSafeInteger(raw.Field(lengthKey))
	if !ok1 || !ok2 {
		return nil, fmt.Errorf("want %s and %s", hashKey, lengthKey)
	}
	return &Digest{SHA256: digest, Length: length}, nil
}
