package host

import (
	"bytes"
	"context"
	"io"
	"mime"
	"mime/multipart"
	"strings"
	"unicode/utf8"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dial"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/htmlindex"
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
	n, read, err := enc.NewDecoder().Transform(out, src, atEOF)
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

func decodeForm(_ context.Context, a []any) (any, error) {
	_, params, err := mime.ParseMediaType(str(a[0]))
	if err != nil {
		return nil, err
	}
	r := multipart.NewReader(bytes.NewReader(a[1].([]byte)), params["boundary"])
	fields := jsonx.NewArray()
	for {
		p, err := r.NextPart()
		if err == io.EOF {
			return fields, nil
		}
		if err != nil {
			return nil, jsonx.TypeErrorf("Failed to parse body as FormData.")
		}
		b, err := io.ReadAll(p)
		if err != nil {
			return nil, err
		}
		name := formUnescape.Replace(p.FormName())
		if fn := p.FileName(); fn != "" {
			typ := p.Header.Get("Content-Type")
			if typ == "" {
				typ = "text/plain"
			}
			fields.Append(jsonx.NewArray(name, formUnescape.Replace(fn), typ, b))
		} else {
			fields.Append(jsonx.NewArray(name, string(b)))
		}
	}
}
