package host

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dial"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"golang.org/x/net/http/httpguts"
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/htmlindex"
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
	// ISO-2022-JP carries a shift mode even between complete characters.
	var decoder *encoding.Decoder
	active := len(a) > 4
	if active {
		decoder = a[4].(goHandle).value.(*encoding.Decoder)
	} else {
		decoder = enc.NewDecoder()
	}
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
	result := object("text", string(out[:n]), "tail", data[read:])
	if !active && !atEOF && label == "iso-2022-jp" {
		result.Set("state", goHandle{decoder})
	}
	return result, nil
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
