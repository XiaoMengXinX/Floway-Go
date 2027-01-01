package host

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"io"
	"mime"
	"mime/multipart"
	"net/url"
	"strings"
	"sync"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dial"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"golang.org/x/net/http/httpguts"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/htmlindex"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
)

func encodingLabel(_ context.Context, a []any) (any, error) {
	enc, err := htmlindex.Get(str(a[0]))
	if err != nil {
		return nil, nil
	}
	return htmlindex.Name(enc)
}

func decodeText(_ context.Context, a []any) (any, error) {
	data := a[0].([]byte)
	label := str(a[2])
	if label == "windows-1252" {
		var text strings.Builder
		text.Grow(len(data))
		for _, b := range data {
			r := charmap.Windows1252.DecodeByte(b)
			// WHATWG preserves the five C1 controls left undefined in CP1252.
			if r == utf8.RuneError {
				r = rune(b)
			}
			text.WriteRune(r)
		}
		return object("text", text.String(), "tail", []byte{}), nil
	}
	if label == "iso-2022-jp" {
		return decodeISO2022JP(a, data)
	}
	switch label {
	case "gbk", "gb18030", "big5", "utf-16le", "utf-16be":
		return decodeMultibyte(data, label, a[1] == true, a[3] == true)
	}
	enc, err := htmlindex.Get(label)
	if err != nil {
		return nil, err
	}
	src, atEOF := data, a[3] != true
	if label == "utf-8" && !atEOF {
		// Only a still-valid prefix may wait for the next chunk. x/text
		// otherwise defers some already-invalid sequences as short input.
		for start := max(0, len(data)-(utf8.UTFMax-1)); start < len(data); start++ {
			if !utf8.FullRune(data[start:]) {
				src = data[:start]
				break
			}
		}
		atEOF = true
	}
	out := make([]byte, 4*len(src)+4)
	decoder := enc.NewDecoder()
	n, read, err := decoder.Transform(out, src, atEOF)
	if err != nil && err != transform.ErrShortSrc {
		return nil, err
	}
	if a[1] == true && bytes.Contains(out[:n], []byte("�")) {
		original, err := enc.NewEncoder().Bytes(out[:n])
		if err != nil || !bytes.Equal(original, data[:read]) {
			return nil, jsonx.TypeErrorf("The encoded data was not valid for encoding %s", label)
		}
	}
	return object("text", string(out[:n]), "tail", data[read:]), nil
}

type multibyteDecoder struct {
	table transform.Transformer
	out   [utf8.UTFMax]byte
}

// Both double-byte repertoires fit in the BMP. Build each table on first
// use so a long response needs no per-character transformer calls.
type doubleByteTable [126][191]uint16

func makeDoubleByteTable(next func([]byte) (rune, int)) *doubleByteTable {
	table := new(doubleByteTable)
	var pair [2]byte
	for i := range table {
		for j := range table[i] {
			pair[0], pair[1] = byte(i+0x81), byte(j+0x40)
			if r, n := next(pair[:]); r > 0 && n == 2 {
				table[i][j] = uint16(r)
			}
		}
	}
	return table
}

var gbPairs = sync.OnceValue(func() *doubleByteTable {
	d := multibyteDecoder{table: simplifiedchinese.GB18030.NewDecoder()}
	return makeDoubleByteTable(d.nextGB18030)
})

var big5Pairs = sync.OnceValue(func() *doubleByteTable {
	d := multibyteDecoder{table: traditionalchinese.Big5.NewDecoder()}
	return makeDoubleByteTable(d.nextBig5)
})

// A zero width means a pending prefix. A negative rune marks malformed
// input, distinct from a correctly encoded U+FFFD in fatal mode.
func decodeMultibyte(data []byte, label string, fatal, stream bool) (any, error) {
	var d multibyteDecoder
	var pairs *doubleByteTable
	var text []byte
	little := label == "utf-16le"
	if little || label == "utf-16be" {
		text = make([]byte, 0, len(data))
	} else {
		i := 0
		for i < len(data) && data[i] < utf8.RuneSelf {
			i++
		}
		if i == len(data) {
			return object("text", string(data), "tail", data[i:]), nil
		}
		if label == "big5" {
			pairs = big5Pairs()
			d.table = traditionalchinese.Big5.NewDecoder()
		} else {
			pairs = gbPairs()
			d.table = simplifiedchinese.GB18030.NewDecoder()
		}
		// Each common CJK pair expands to three UTF-8 bytes.
		text = make([]byte, 0, len(data)+len(data[i:])/2)
		text = append(text, data[:i]...)
		data = data[i:]
	}
	for len(data) > 0 {
		var r rune
		var size int
		if pairs == nil {
			if len(data) >= 2 {
				unit := utf16Unit(data, little)
				if !utf16.IsSurrogate(unit) {
					text = utf8.AppendRune(text, unit)
					data = data[2:]
					continue
				}
				r, size = nextSurrogate(data, unit, little)
			}
		} else {
			if data[0] < utf8.RuneSelf {
				text = append(text, data[0])
				data = data[1:]
				continue
			}
			if len(data) >= 2 && data[0]-0x81 < 126 && data[1]-0x40 < 191 {
				if code := pairs[data[0]-0x81][data[1]-0x40]; code != 0 {
					text = utf8.AppendRune(text, rune(code))
					data = data[2:]
					continue
				}
			}
			if label == "big5" {
				r, size = d.nextBig5(data)
			} else {
				r, size = d.nextGB18030(data)
			}
		}
		if size == 0 {
			if stream {
				break
			}
			r, size = -1, len(data)
		}
		if r < 0 {
			if fatal {
				return nil, jsonx.TypeErrorf("The encoded data was not valid for encoding %s", label)
			}
			r = utf8.RuneError
		}
		text = utf8.AppendRune(text, r)
		data = data[size:]
	}
	return object("text", string(text), "tail", data), nil
}

func utf16Unit(src []byte, little bool) rune {
	if little {
		return rune(binary.LittleEndian.Uint16(src))
	}
	return rune(binary.BigEndian.Uint16(src))
}

func nextSurrogate(src []byte, r rune, little bool) (rune, int) {
	if r >= 0xdc00 {
		return -1, 2
	}
	if len(src) < 4 {
		return 0, 0
	}
	pair := utf16.DecodeRune(r, utf16Unit(src[2:], little))
	if pair == utf8.RuneError {
		return -1, 2
	}
	return pair, 4
}

func (d *multibyteDecoder) nextBig5(src []byte) (rune, int) {
	a := rune(src[0])
	if a <= 0x80 {
		return a, 1
	}
	if a == 0xff {
		return 0xf8f8, 1
	}
	if len(src) < 2 {
		return 0, 0
	}
	b := rune(src[1])
	if b < 0x40 || b == 0x7f || b == 0xff {
		return -1, 1
	}
	if b >= 0x80 && b < 0xa1 {
		return -1, 2
	}
	// Node uses the Windows-950 user-defined rows in place of HKSCS.
	column := b - 0x40
	if b >= 0xa1 {
		column = b - 0x62
	}
	switch {
	case a <= 0x8d:
		return 0xeeb8 + (a-0x81)*157 + column, 2
	case a <= 0xa0:
		return 0xe311 + (a-0x8e)*157 + column, 2
	case a >= 0xfa:
		return 0xe000 + (a-0xfa)*157 + column, 2
	case a == 0xc6 && b >= 0xa1 || a == 0xc7 || a == 0xc8:
		return 0xf6b1 + (a-0xc6)*157 + column - 63, 2
	case a == 0xa3 && b >= 0xc0 && b <= 0xe0:
		return -1, 2
	case a == 0xf9 && b == 0xfe:
		return '▓', 2
	}
	return d.mapped(src[:2])
}

// Callers pass a single complete code unit with validated byte structure.
func (d *multibyteDecoder) mapped(src []byte) (rune, int) {
	n, _, _ := d.table.Transform(d.out[:], src, true)
	r, _ := utf8.DecodeRune(d.out[:n])
	if r == utf8.RuneError && len(src) == 2 {
		return -1, 2
	}
	return r, len(src)
}

func (d *multibyteDecoder) nextGB18030(src []byte) (rune, int) {
	a := rune(src[0])
	switch {
	case a < 0x80:
		return a, 1
	case a == 0x80:
		return '€', 1
	case a == 0xff:
		return -1, 1
	case len(src) < 2:
		return 0, 0
	}
	b := rune(src[1])
	if b >= 0x30 && b <= 0x39 {
		if len(src) >= 3 && (src[2] < 0x81 || src[2] == 0xff) {
			return -1, 1
		}
		if len(src) < 4 {
			return 0, 0
		}
		if src[3] < 0x30 || src[3] > 0x39 {
			return -1, 1
		}
		// GB18030 ranges exclude the gap between the BMP and plane 1.
		pointer := ((a-0x81)*10+b-0x30)*1260 + rune(src[2]-0x81)*10 + rune(src[3]-0x30)
		switch {
		case pointer == 7457:
			return 0xe7c7, 4
		case pointer < 39420:
			return d.mapped(src[:4])
		case pointer >= 189000 && pointer <= 1237575:
			return pointer - 189000 + 0x10000, 4
		default:
			return -1, 4
		}
	}
	if b < 0x40 || b == 0x7f {
		return -1, 1
	}
	if b == 0xff {
		return -1, 2
	}
	r, size := d.mapped(src[:2])
	if r < 0 {
		r = gb18030Extension(a, b)
	}
	return r, size
}

// Node's GB18030 mapping fills two-byte slots left unassigned in x/text.
// Consult the base mapping first, including exceptions such as A3 A0.
func gb18030Extension(lead, trail rune) rune {
	switch {
	case lead >= 0xaa && lead <= 0xaf && trail >= 0xa1:
		return 0xe000 + (lead-0xaa)*94 + trail - 0xa1
	case lead >= 0xf8 && trail >= 0xa1:
		return 0xe234 + (lead-0xf8)*94 + trail - 0xa1
	case lead >= 0xa1 && lead <= 0xa7 && trail <= 0xa0:
		if trail > 0x7f {
			trail--
		}
		return 0xe4c6 + (lead-0xa1)*96 + trail - 0x40
	}

	// Discontinuous user-defined slots and the punctuation and CJK
	// assignments in GB18030-2005 and GB18030-2022.
	code := lead<<8 | trail
	for _, span := range gb18030ExtraRanges {
		if code < span.first {
			break
		}
		if code <= span.last {
			return span.start + code - span.first
		}
	}
	return -1
}

var gb18030ExtraRanges = [...]struct{ first, last, start rune }{
	{0xa2ab, 0xa2b0, 0xe766}, {0xa2e4, 0xa2e4, 0xe76d},
	{0xa2ef, 0xa2f0, 0xe76e}, {0xa2fd, 0xa2fe, 0xe770},
	{0xa4f4, 0xa4fe, 0xe772}, {0xa5f7, 0xa5fe, 0xe77d},
	{0xa6b9, 0xa6c0, 0xe785}, {0xa6d9, 0xa6d9, 0xfe10},
	{0xa6da, 0xa6da, 0xfe12}, {0xa6db, 0xa6db, 0xfe11},
	{0xa6dc, 0xa6df, 0xfe13}, {0xa6ec, 0xa6ed, 0xfe17},
	{0xa6f3, 0xa6f3, 0xfe19}, {0xa6f6, 0xa6fe, 0xe797},
	{0xa7c2, 0xa7d0, 0xe7a0}, {0xa7f2, 0xa7fe, 0xe7af},
	{0xa896, 0xa8a0, 0xe7bc}, {0xa8bc, 0xa8bc, 0x1e3f},
	{0xa8c1, 0xa8c4, 0xe7c9}, {0xa8ea, 0xa8fe, 0xe7cd},
	{0xa958, 0xa958, 0xe7e2}, {0xa95b, 0xa95b, 0xe7e3},
	{0xa95d, 0xa95f, 0xe7e4}, {0xa997, 0xa9a3, 0xe7f4},
	{0xa9f0, 0xa9fe, 0xe801}, {0xd7fa, 0xd7fe, 0xe810},
	{0xfe51, 0xfe53, 0xe816}, {0xfe59, 0xfe59, 0x9fb4},
	{0xfe61, 0xfe61, 0x9fb5}, {0xfe66, 0xfe67, 0x9fb6},
	{0xfe6c, 0xfe6c, 0xe831}, {0xfe6d, 0xfe6d, 0x9fb8},
	{0xfe76, 0xfe76, 0xe83b}, {0xfe7e, 0xfe7e, 0x9fb9},
	{0xfe90, 0xfe90, 0x9fba}, {0xfe91, 0xfe91, 0xe855},
	{0xfea0, 0xfea0, 0x9fbb},
}

func encodeForm(ctx context.Context, a []any) (any, error) {
	items := asArray(a[0])
	form := make(dial.FormData, items.Len())
	for i, item := range items.All() {
		fields := asArray(item)
		form[i].Name = str(fields.At(0))
		if fields.Len() == 2 {
			form[i].Value = str(fields.At(1))
			continue
		}
		form[i].File = &common.UploadedFile{
			Name: str(fields.At(1)), MediaType: str(fields.At(2)), Bytes: fields.At(3).([]byte),
		}
	}
	body, err := form.Encode(ctx)
	if err != nil {
		return nil, err
	}
	return object("data", []byte(body.BytesBody), "type", body.ContentType), nil
}

var formUnescape = strings.NewReplacer("%0D", "\r", "%0d", "\r", "%0A", "\n", "%0a", "\n", "%22", `"`)

var errInvalidFormData = jsonx.TypeErrorf("Failed to parse body as FormData.")

// Node preserves literal backslashes and accepts empty unquoted parameters.
func formDisposition(header string) (map[string]string, error) {
	kind, rest, _ := strings.Cut(header, ";")
	if !strings.EqualFold(kind, "form-data") {
		return nil, errInvalidFormData
	}
	attrs := make(map[string]string)
	for rest != "" {
		key, raw, ok := strings.Cut(strings.TrimLeft(rest, " \t"), "=")
		if !ok {
			break
		}
		if !httpguts.ValidHeaderFieldName(key) {
			return nil, errInvalidFormData
		}
		key = strings.ToLower(key)
		raw = strings.TrimLeft(raw, " \t")
		var value string
		switch {
		case key == "name*" || key == "filename*":
			value, rest, _ = strings.Cut(raw, ";")
			charset, tail, _ := strings.Cut(value, "'")
			_, encoded, ok := strings.Cut(tail, "'")
			if !ok || !strings.EqualFold(charset, "utf-8") {
				return nil, errInvalidFormData
			}
			var err error
			value, err = url.PathUnescape(encoded)
			if err != nil || !utf8.ValidString(value) {
				return nil, &Exception{Name: "URIError", Message: "URI malformed"}
			}
		case strings.HasPrefix(raw, `"`):
			value, rest, ok = strings.Cut(raw[1:], `"`)
			if !ok {
				return nil, errInvalidFormData
			}
			value = formUnescape.Replace(value)
			_, rest, _ = strings.Cut(rest, ";")
		default:
			value, rest, _ = strings.Cut(raw, ";")
			value, _, _ = strings.Cut(value, " ")
			if value != "" && !httpguts.ValidHeaderFieldName(value) {
				return nil, errInvalidFormData
			}
		}
		attrs[key] = value
	}
	for _, key := range []string{"name", "filename"} {
		if extended, ok := attrs[key+"*"]; ok {
			attrs[key] = extended
		}
	}
	if _, ok := attrs["name"]; !ok {
		return nil, errInvalidFormData
	}
	return attrs, nil
}

// Node decodes transfer data like Buffer.from(value, "base64").
func formBase64(data []byte) []byte {
	digits := data[:0]
	src, _, _ := bytes.Cut(data, []byte("="))
	for _, c := range src {
		switch {
		case c == '-':
			digits = append(digits, '+')
		case c == '_':
			digits = append(digits, '/')
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '+', c == '/':
			digits = append(digits, c)
		}
	}
	if len(digits)%4 == 1 {
		digits = digits[:len(digits)-1]
	}
	n, _ := base64.RawStdEncoding.Decode(data, digits)
	return data[:n]
}

func formBoundary(contentType string) string {
	_, params, err := mime.ParseMediaType(contentType)
	if err == nil {
		return params["boundary"]
	}
	// Fetch accepts unquoted boundaries containing MIME separators such as '='.
	for param := range strings.SplitSeq(contentType, ";") {
		name, value, ok := strings.Cut(strings.TrimSpace(param), "=")
		if ok && strings.EqualFold(name, "boundary") && !strings.Contains(value, `"`) {
			return value
		}
	}
	return ""
}

func decodeForm(_ context.Context, a []any) (any, error) {
	boundary := formBoundary(str(a[0]))
	if boundary == "" {
		return nil, errInvalidFormData
	}
	data := a[1].([]byte)
	// NextRawPart also returns io.EOF for a truncated part header.
	closing := "--" + boundary + "--"
	if !bytes.HasPrefix(data, []byte(closing)) && bytes.LastIndex(data, []byte("\r\n"+closing)) < 0 {
		return nil, errInvalidFormData
	}
	r := multipart.NewReader(bytes.NewReader(data), boundary)
	fields := jsonx.NewArray()
	for {
		p, err := r.NextRawPart()
		if err == io.EOF {
			return fields, nil
		}
		if err != nil {
			return nil, errInvalidFormData
		}
		attrs, err := formDisposition(p.Header.Get("Content-Disposition"))
		if err != nil {
			return nil, err
		}
		b, err := io.ReadAll(p)
		if err != nil {
			return nil, errInvalidFormData
		}
		if p.Header.Get("Content-Transfer-Encoding") == "base64" {
			b = formBase64(b)
		}
		name := attrs["name"]
		if fn, file := attrs["filename"]; file {
			typ := p.Header.Get("Content-Type")
			if typ == "" {
				typ = "text/plain"
			}
			fields.Append(jsonx.NewArray(name, fn, typ, b))
		} else {
			text, _ := unicode.UTF8.NewDecoder().String(string(b))
			fields.Append(jsonx.NewArray(name, text))
		}
	}
}
