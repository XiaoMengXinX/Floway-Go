package chatcommon

import (
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"math"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
)

const (
	applicationTagMin = 65536
	rawJSONTag        = 65539
	wtf8Tag           = 273
)

type cborTag struct {
	tag     uint64
	content any
}

func mapCBORValue(value any) any {
	switch v := value.(type) {
	case *roundtrip.TaggedValue:
		return cborTag{v.Tag, v.Value}
	case j.Number:
		if v.IsRaw() {
			return cborTag{rawJSONTag, v.String()}
		}
	case string:
		if j.UTF16Len(v) >= 22 {
			if b, ok := j.DecodeCanonicalBase64(v); ok {
				return cborTag{22, b}
			}
			if b, ok := j.DecodeCanonicalBase64URL(v); ok {
				return cborTag{21, b}
			}
		}
	}
	return value
}

type cborEncoder []byte

func (e *cborEncoder) head(major byte, n uint64) {
	h := major << 5
	switch {
	case n < 24:
		*e = append(*e, h|byte(n))
	case n <= math.MaxUint8:
		*e = append(*e, h|24, byte(n))
	case n <= math.MaxUint16:
		*e = binary.BigEndian.AppendUint16(append(*e, h|25), uint16(n))
	case n <= math.MaxUint32:
		*e = binary.BigEndian.AppendUint32(append(*e, h|26), uint32(n))
	default:
		*e = binary.BigEndian.AppendUint64(append(*e, h|27), n)
	}
}

func (e *cborEncoder) str(v string) {
	if j.ToWellFormed(v) != v {
		e.head(6, wtf8Tag)
		e.head(2, uint64(len(v)))
	} else {
		e.head(3, uint64(len(v)))
	}
	*e = append(*e, v...)
}

func (e *cborEncoder) write(value any, transform bool) error {
	if transform {
		value = mapCBORValue(value)
	}
	switch v := value.(type) {
	case nil:
		*e = append(*e, 0xf6)
	case bool:
		if v {
			*e = append(*e, 0xf5)
		} else {
			*e = append(*e, 0xf4)
		}
	case j.Number:
		f := v.Float64()
		switch {
		case math.Trunc(f) != f || f < -(1<<32) || f >= 1<<32:
			*e = binary.BigEndian.AppendUint64(append(*e, 0xfb), math.Float64bits(f))
		case f < 0:
			e.head(1, uint64(-1-f))
		default:
			e.head(0, uint64(f))
		}
	case string:
		e.str(v)
	case []byte:
		e.head(2, uint64(len(v)))
		*e = append(*e, v...)
	case cborTag:
		e.head(6, v.tag)
		return e.write(v.content, false)
	case *j.Array:
		e.head(4, uint64(v.Len()))
		for _, item := range v.All() {
			if err := e.write(item, transform); err != nil {
				return err
			}
		}
	case *j.Object:
		if v.Len() <= math.MaxUint16 {
			*e = binary.BigEndian.AppendUint16(append(*e, 0xb9), uint16(v.Len()))
		} else {
			e.head(5, uint64(v.Len()))
		}
		for k, item := range v.All() {
			e.str(k)
			if err := e.write(item, transform); err != nil {
				return err
			}
		}
	default:
		if value != j.Undefined {
			return j.TypeErrorf("Unsupported CBOR value %T", value)
		}
		*e = append(*e, 0xf7)
	}
	return nil
}

func EncodeCBORValue(value any) ([]byte, error) {
	var e cborEncoder
	err := e.write(value, true)
	return e, err
}

type cborDecoder []byte

func (d *cborDecoder) take(n uint64) ([]byte, error) {
	if n > uint64(len(*d)) {
		return nil, io.ErrUnexpectedEOF
	}
	b := (*d)[:n:n]
	*d = (*d)[n:]
	return b, nil
}

func (d *cborDecoder) read() (any, error) {
	if len(*d) == 0 {
		return nil, io.ErrUnexpectedEOF
	}
	h := (*d)[0]
	*d = (*d)[1:]
	major, info := h>>5, h&31
	n := uint64(info)
	if info >= 24 {
		if info > 27 {
			return nil, errors.New("Invalid CBOR length")
		}
		b, err := d.take(1 << (info - 24))
		if err != nil {
			return nil, err
		}
		n = 0
		for _, c := range b {
			n = (n << 8) | uint64(c)
		}
	}
	switch major {
	case 0:
		return j.Float(float64(n)), nil
	case 1:
		return j.Float(-1 - float64(n)), nil
	case 2:
		return d.take(n)
	case 3:
		b, err := d.take(n)
		return string(b), err
	case 4:
		a := j.NewArray()
		for range n {
			v, err := d.read()
			if err != nil {
				return nil, err
			}
			a.Append(v)
		}
		return a, nil
	case 5:
		o := j.NewObject()
		for range n {
			k, err := d.read()
			if err != nil {
				return nil, err
			}
			key, ok := k.(string)
			if !ok {
				b, err := j.Encode(k)
				if err != nil {
					return nil, err
				}
				key = string(b)
			}
			v, err := d.read()
			if err != nil {
				return nil, err
			}
			o.Define(key, v)
		}
		return o, nil
	case 6:
		v, err := d.read()
		if err != nil {
			return nil, err
		}
		if n == wtf8Tag {
			if b, ok := v.([]byte); ok {
				return string(b), nil
			}
		}
		return cborTag{n, v}, nil
	case 7:
		switch info {
		case 20, 21:
			return info == 21, nil
		case 22:
			return nil, nil
		case 23:
			return j.Undefined, nil
		case 25:
			sign := 1.0
			if n>>15 != 0 {
				sign = -1
			}
			exponent := int((n >> 10) & 31)
			frac := float64(n & 1023)
			switch exponent {
			case 0:
				return j.Float(sign * math.Ldexp(frac, -24)), nil
			case 31:
				if frac != 0 {
					return j.Float(math.NaN()), nil
				}
				return j.Float(math.Inf(int(sign))), nil
			}
			return j.Float(sign * math.Ldexp(1024+frac, exponent-25)), nil
		case 26:
			return j.Float(float64(math.Float32frombits(uint32(n)))), nil
		case 27:
			return j.Float(math.Float64frombits(n)), nil
		}
	}
	return nil, errors.New("Invalid CBOR value")
}

func decodeCBOR(b []byte) (any, error) {
	d := cborDecoder(b)
	v, err := d.read()
	if err == nil && len(d) != 0 {
		return nil, errors.New("Data read, but end of buffer not reached")
	}
	return v, err
}

func restoreCBORValue(value any) (any, error) {
	switch v := value.(type) {
	case cborTag:
		switch v.tag {
		case rawJSONTag:
			s, ok := v.content.(string)
			if !ok {
				return nil, j.TypeErrorf("Raw JSON sidecar tag requires a string")
			}
			return j.RawNumber(s)
		case 22:
			b, ok := v.content.([]byte)
			if !ok {
				return nil, j.TypeErrorf("Base64 sidecar tag requires bytes")
			}
			return base64.StdEncoding.EncodeToString(b), nil
		case 21:
			b, ok := v.content.([]byte)
			if !ok {
				return nil, j.TypeErrorf("Base64URL sidecar tag requires bytes")
			}
			return base64.RawURLEncoding.EncodeToString(b), nil
		}
		if v.tag >= applicationTagMin {
			return &roundtrip.TaggedValue{Tag: v.tag, Value: v.content}, nil
		}
	case *j.Array:
		for i, item := range v.All() {
			restored, err := restoreCBORValue(item)
			if err != nil {
				return nil, err
			}
			v.Set(i, restored)
		}
	case *j.Object:
		for k, item := range v.All() {
			restored, err := restoreCBORValue(item)
			if err != nil {
				return nil, err
			}
			v.Define(k, restored)
		}
	}
	return value, nil
}
