package translatetest

import (
	"bytes"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
)

// HandleCodec is a sidecar codec that keeps payloads and gives out handles.
type HandleCodec struct {
	Handle   func(n int) string     // the handle of the n-th payload, from 0
	Payloads map[string]jsonx.Value // by handle; may be filled in advance
	Encoded  []string               // handles given out, in order
}

// Encode implements roundtrip.SidecarCodec.
func (c *HandleCodec) Encode(payload jsonx.Value) (string, error) {
	handle := c.Handle(len(c.Encoded))
	if c.Payloads == nil {
		c.Payloads = map[string]jsonx.Value{}
	}
	c.Payloads[handle] = payload
	c.Encoded = append(c.Encoded, handle)
	return handle, nil
}

// Decode implements roundtrip.SidecarCodec.
func (c *HandleCodec) Decode(encoded string) (jsonx.Value, bool, error) {
	payload, ok := c.Payloads[encoded]
	return payload, ok, nil
}

// SignedCodec implements the format of real sidecars as section 2 of
// docs/spec/libs-translate-round-trip.md describes it, for vectors that contain
// some. It has no checks for data that no encoder writes.
type SignedCodec struct{ key []byte }

// NewSignedCodec returns the codec for a server secret in hex.
func NewSignedCodec(serverSecret string) *SignedCodec {
	secret, err := hex.DecodeString(serverSecret)
	if err != nil {
		panic(err)
	}
	key, err := hkdf.Key(sha256.New, secret, []byte("floway:server-secret:v1"), "floway:server-secret:subkey:v1:sidecar", 32)
	if err != nil {
		panic(err)
	}
	return &SignedCodec{key}
}

func (c *SignedCodec) sign(data []byte) []byte {
	mac := hmac.New(sha256.New, c.key)
	mac.Write(data)
	return mac.Sum(nil)
}

// Encode implements roundtrip.SidecarCodec.
func (c *SignedCodec) Encode(payload jsonx.Value) (string, error) {
	data := EncodeCBOR(jsonx.NewObject(jsonx.M("domain", jsonx.Int(0)), jsonx.M("payload", payload)))
	return base64.StdEncoding.EncodeToString(append(c.sign(data), data...)), nil
}

// Decode implements roundtrip.SidecarCodec.
func (c *SignedCodec) Decode(encoded string) (jsonx.Value, bool, error) {
	signed, err := jsonx.DecodeForgivingBase64(encoded)
	if err != nil || len(signed) < sha256.Size || !hmac.Equal(signed[:sha256.Size], c.sign(signed[sha256.Size:])) {
		return nil, false, nil
	}
	d := cborDecoder{bytes.NewReader(signed[sha256.Size:])}
	value, err := d.decode()
	if err != nil {
		return nil, false, err
	}
	envelope, _ := value.(*jsonx.Object)
	if domain, ok := jsonx.ReadSafeInteger(envelope.Field("domain")); !ok || domain != 0 {
		return nil, false, nil
	}
	return envelope.Field("payload"), true, nil
}

const (
	cborBase64URLTag = 21
	cborBase64Tag    = 22
	cborWTF8Tag      = 273
	cborRawNumberTag = 65539
)

// EncodeCBOR encodes a sidecar value. ir.Missing stands for a member whose value
// is undefined, which jsonx.Object cannot have.
func EncodeCBOR(value jsonx.Value) []byte { return appendCBOR(nil, value) }

func appendHead(dst []byte, major byte, n uint64) []byte {
	major <<= 5
	switch {
	case n < 24:
		return append(dst, major|byte(n))
	case n <= math.MaxUint8:
		return append(dst, major|24, byte(n))
	case n <= math.MaxUint16:
		return binary.BigEndian.AppendUint16(append(dst, major|25), uint16(n))
	}
	return binary.BigEndian.AppendUint32(append(dst, major|26), uint32(n))
}

func appendCBORBytes(dst, data []byte) []byte {
	return append(appendHead(dst, 2, uint64(len(data))), data...)
}

func appendCBORText(dst []byte, text string) []byte {
	if jsonx.ToWellFormed(text) != text {
		return appendCBORBytes(appendHead(dst, 6, cborWTF8Tag), []byte(text))
	}
	return append(appendHead(dst, 3, uint64(len(text))), text...)
}

func appendCBOR(dst []byte, value jsonx.Value) []byte {
	switch value := value.(type) {
	case nil:
		return append(dst, 0xF6)
	case bool:
		if value {
			return append(dst, 0xF5)
		}
		return append(dst, 0xF4)
	case jsonx.Number:
		if value.IsRaw() {
			return appendCBORText(appendHead(dst, 6, cborRawNumberTag), value.String())
		}
		f := value.Float64()
		switch {
		case f != math.Trunc(f) || f < -(1<<32) || f >= 1<<32:
			return binary.BigEndian.AppendUint64(append(dst, 0xFB), math.Float64bits(f))
		case f < 0:
			return appendHead(dst, 1, uint64(-f-1))
		}
		return appendHead(dst, 0, uint64(f))
	case string:
		if jsonx.UTF16Len(value) >= 22 {
			if data, ok := jsonx.DecodeCanonicalBase64(value); ok {
				return appendCBORBytes(appendHead(dst, 6, cborBase64Tag), data)
			}
			if data, ok := jsonx.DecodeCanonicalBase64URL(value); ok {
				return appendCBORBytes(appendHead(dst, 6, cborBase64URLTag), data)
			}
		}
		return appendCBORText(dst, value)
	case []byte:
		return appendCBORBytes(dst, value)
	case *roundtrip.TaggedValue:
		return appendPlainCBOR(appendHead(dst, 6, value.Tag), value.Value)
	case *jsonx.Array:
		dst = appendHead(dst, 4, uint64(value.Len()))
		for _, item := range value.All() {
			dst = appendCBOR(dst, item)
		}
		return dst
	case *jsonx.Object:
		dst = binary.BigEndian.AppendUint16(append(dst, 0xB9), uint16(value.Len()))
		if value.Len() > math.MaxUint16 {
			dst = binary.BigEndian.AppendUint32(append(dst[:len(dst)-3], 0xBA), uint32(value.Len()))
		}
		for key, item := range value.All() {
			dst = appendCBOR(appendCBORText(dst, key), item)
		}
		return dst
	}
	if value == jsonx.Undefined || value == ir.Missing {
		return append(dst, 0xF7)
	}
	panic(fmt.Sprintf("cannot encode %T", value))
}

// appendPlainCBOR encodes the content of a tagged value, where strings are not
// compressed.
func appendPlainCBOR(dst []byte, value jsonx.Value) []byte {
	if text, ok := value.(string); ok {
		return appendCBORText(dst, text)
	}
	return appendCBOR(dst, value)
}

type cborDecoder struct{ data *bytes.Reader }

func (d *cborDecoder) decode() (jsonx.Value, error) {
	head, err := d.data.ReadByte()
	if err != nil {
		return nil, err
	}
	switch head {
	case 0xF4, 0xF5:
		return head == 0xF5, nil
	case 0xF6:
		return nil, nil
	case 0xF7:
		return jsonx.Undefined, nil
	case 0xFB:
		data, err := d.take(8)
		if err != nil {
			return nil, err
		}
		return jsonx.Float(math.Float64frombits(binary.BigEndian.Uint64(data))), nil
	}
	n := uint64(head & 0x1F)
	if size := map[uint64]uint64{24: 1, 25: 2, 26: 4, 27: 8}[n]; size > 0 {
		data, err := d.take(size)
		if err != nil {
			return nil, err
		}
		n = 0
		for _, b := range data {
			n = n<<8 | uint64(b)
		}
	}
	switch head >> 5 {
	case 0:
		return jsonx.Float(float64(n)), nil
	case 1:
		return jsonx.Float(-float64(n) - 1), nil
	case 2:
		return d.take(n)
	case 3:
		text, err := d.take(n)
		return string(text), err
	case 4:
		array := jsonx.NewArray()
		for range n {
			item, err := d.decode()
			if err != nil {
				return nil, err
			}
			array.Append(item)
		}
		return array, nil
	case 5:
		object := jsonx.NewObject()
		for range n {
			key, err := d.decode()
			if err != nil {
				return nil, err
			}
			value, err := d.decode()
			if err != nil {
				return nil, err
			}
			object.Set(key.(string), value)
		}
		return object, nil
	case 6:
		content, err := d.decode()
		if err != nil {
			return nil, err
		}
		switch n {
		case cborBase64URLTag:
			return base64.RawURLEncoding.EncodeToString(content.([]byte)), nil
		case cborBase64Tag:
			return base64.StdEncoding.EncodeToString(content.([]byte)), nil
		case cborWTF8Tag:
			return string(content.([]byte)), nil
		case cborRawNumberTag:
			return jsonx.RawNumber(content.(string))
		}
		return &roundtrip.TaggedValue{Tag: n, Value: content}, nil
	}
	return nil, errors.New("unknown CBOR value")
}

func (d *cborDecoder) take(n uint64) ([]byte, error) {
	if n > uint64(d.data.Len()) {
		return nil, errors.New("CBOR data ends early")
	}
	data := make([]byte, n)
	d.data.Read(data)
	return data, nil
}
