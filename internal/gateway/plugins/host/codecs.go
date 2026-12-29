package host

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"io"
	"mime"
	"mime/multipart"
	"net/textproto"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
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
	enc, err := htmlindex.Get(str(a[2]))
	if err != nil {
		return nil, err
	}
	data := a[0].([]byte)
	out := make([]byte, 4*len(data)+4)
	n, read, err := enc.NewDecoder().Transform(out, data, a[3] != true)
	if err != nil && err != transform.ErrShortSrc {
		return nil, err
	}
	if a[1] == true && bytes.Contains(out[:n], []byte("�")) {
		original, err := enc.NewEncoder().Bytes(out[:n])
		if err != nil || !bytes.Equal(original, data[:read]) {
			return nil, jsonx.TypeErrorf("The encoded data was not valid for encoding %s", str(a[2]))
		}
	}
	return object("text", string(out[:n]), "tail", data[read:]), nil
}

func encodeForm(_ context.Context, a []any) (any, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for _, item := range asArray(a[0]).All() {
		fields := asArray(item)
		key := str(fields.At(0))
		if fields.Len() == 2 {
			if err := w.WriteField(key, str(fields.At(1))); err != nil {
				return nil, err
			}
			continue
		}
		h := make(textproto.MIMEHeader)
		h.Set("Content-Disposition", mime.FormatMediaType("form-data", map[string]string{"name": key, "filename": str(fields.At(1))}))
		typ := str(fields.At(2))
		if typ == "" {
			typ = "application/octet-stream"
		}
		h.Set("Content-Type", typ)
		p, err := w.CreatePart(h)
		if err != nil {
			return nil, err
		}
		if _, err = p.Write(fields.At(3).([]byte)); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return object("data", buf.Bytes(), "type", w.FormDataContentType()), nil
}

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
		if fn := p.FileName(); fn != "" {
			typ := p.Header.Get("Content-Type")
			if typ == "" {
				typ = "text/plain"
			}
			fields.Append(jsonx.NewArray(p.FormName(), fn, typ, b))
		} else {
			fields.Append(jsonx.NewArray(p.FormName(), string(b)))
		}
	}
}

func compression(_ context.Context, a []any) (any, error) {
	format := str(a[0])
	b := a[1].([]byte)
	var buf bytes.Buffer
	if a[2] == true {
		in := bytes.NewReader(b)
		var r io.ReadCloser
		var err error
		switch format {
		case "gzip":
			r, err = gzip.NewReader(in)
		case "deflate":
			r, err = zlib.NewReader(in)
		case "deflate-raw":
			r = flate.NewReader(in)
		}
		if err != nil {
			return nil, jsonx.TypeErrorf("")
		}
		defer r.Close()
		if _, err = buf.ReadFrom(r); err != nil {
			return nil, jsonx.TypeErrorf("")
		}
	} else {
		var w io.WriteCloser
		switch format {
		case "gzip":
			w = gzip.NewWriter(&buf)
		case "deflate":
			w = zlib.NewWriter(&buf)
		case "deflate-raw":
			w, _ = flate.NewWriter(&buf, flate.DefaultCompression)
		}
		if _, err := w.Write(b); err != nil {
			return nil, err
		}
		if err := w.Close(); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}
