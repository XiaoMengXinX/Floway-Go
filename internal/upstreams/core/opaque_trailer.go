package core

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"math"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// MaxOpaqueTrailerBytes is the size limit of a trailer.
const MaxOpaqueTrailerBytes = math.MaxUint16

// lengthMarkerBytes is the size of the length that ends a value with a trailer.
const lengthMarkerBytes = 2

// OpaqueOrigin is the encoding in which an upstream sent an opaque value.
type OpaqueOrigin string

const (
	OpaqueBase64    OpaqueOrigin = "base64"
	OpaqueBase64URL OpaqueOrigin = "base64url"
	OpaqueRaw       OpaqueOrigin = "raw" // text that is neither
)

// OpaqueValue is the content of an opaque value of an upstream, such as
// encrypted reasoning.
type OpaqueValue struct {
	Bytes  []byte
	Origin OpaqueOrigin
}

// DecodeOpaqueValue returns the content of value. Text that is not canonical
// base64 is represented by its UTF-16 code units.
func DecodeOpaqueValue(value string) OpaqueValue {
	if value != "" {
		if data, ok := jsonx.DecodeCanonicalBase64(value); ok {
			return OpaqueValue{data, OpaqueBase64}
		}
		if data, ok := jsonx.DecodeCanonicalBase64URL(value); ok {
			return OpaqueValue{data, OpaqueBase64URL}
		}
	}
	units := jsonx.UTF16Units(value)
	data := make([]byte, 0, 2*len(units))
	for _, unit := range units {
		data = binary.BigEndian.AppendUint16(data, unit)
	}
	return OpaqueValue{data, OpaqueRaw}
}

// Encode is the inverse of [DecodeOpaqueValue].
func (v OpaqueValue) Encode() (string, error) {
	switch v.Origin {
	case OpaqueBase64:
		return base64.StdEncoding.EncodeToString(v.Bytes), nil
	case OpaqueBase64URL:
		return base64.RawURLEncoding.EncodeToString(v.Bytes), nil
	}
	if len(v.Bytes)%2 != 0 {
		return "", jsonx.TypeErrorf("Raw opaque value has an odd byte length")
	}
	units := make([]uint16, len(v.Bytes)/2)
	for i := range units {
		units[i] = binary.BigEndian.Uint16(v.Bytes[2*i:])
	}
	return jsonx.FromUTF16(units), nil
}

// AppendOpaqueTrailer returns a value that consists of original, which may be
// nil, and data of the gateway.
func AppendOpaqueTrailer(original *OpaqueValue, trailer []byte) (string, error) {
	if len(trailer) > MaxOpaqueTrailerBytes {
		return "", jsonx.RangeErrorf("Opaque trailer exceeds the 2-byte length marker")
	}
	combined := OpaqueValue{Origin: OpaqueBase64}
	var content []byte
	if original != nil {
		content = original.Bytes
		if original.Origin == OpaqueBase64URL {
			combined.Origin = OpaqueBase64URL
		}
	}
	combined.Bytes = bytes.Join([][]byte{content, trailer, uint16be(len(trailer))}, nil)
	return combined.Encode()
}

// SplitOpaqueTrailer takes apart what [AppendOpaqueTrailer] has returned. ok is
// false if value does not end in a trailer of at least minimum bytes.
func SplitOpaqueTrailer(value string, minimum int) (original, trailer []byte, ok bool) {
	combined, ok := jsonx.DecodeCanonicalBase64(value)
	if !ok {
		if combined, ok = jsonx.DecodeCanonicalBase64URL(value); !ok {
			return nil, nil, false
		}
	}
	available := len(combined) - lengthMarkerBytes
	if available < max(0, minimum) {
		return nil, nil, false
	}
	length := int(binary.BigEndian.Uint16(combined[available:]))
	if length < minimum || length > available {
		return nil, nil, false
	}
	return combined[:available-length], combined[available-length : available], true
}

// uint16be returns the low 16 bits of n.
func uint16be(n int) []byte { return binary.BigEndian.AppendUint16(nil, uint16(n)) }
