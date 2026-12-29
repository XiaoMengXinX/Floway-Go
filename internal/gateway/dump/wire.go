package dump

import (
	"context"
	"encoding/base64"
	"io"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

const sliceBytes = 49152

type OpenBody func() (io.ReadCloser, error)

func ContentTypeOf(headers []contracts.DumpHeader) string {
	for _, h := range headers {
		if strings.EqualFold(h.Name, "content-type") {
			return h.Value
		}
	}
	return ""
}

func RedactSensitiveHeaders(headers []contracts.DumpHeader) []contracts.DumpHeader {
	result := slices.Clone(headers)
	for i, h := range result {
		if contracts.IsSensitiveHeader(h.Name) {
			result[i].Value = contracts.RedactedHeaderValue
		}
	}
	return result
}

var invalidText = jsonx.TypeErrorf("The encoded data was not valid for encoding utf-8")

// Leave an incomplete final rune in the buffer for the next read.
func encodeUTF8Data(dst io.Writer, src io.Reader) error {
	buf := make([]byte, sliceBytes)
	var escaped []byte
	pending := 0
	for {
		n, err := src.Read(buf[pending:])
		data := buf[:pending+n]
		end := len(data)
		if end != 0 && data[end-1] >= utf8.RuneSelf {
			start := end - 1
			for start > 0 && end-start < utf8.UTFMax && !utf8.RuneStart(data[start]) {
				start--
			}
			if !utf8.FullRune(data[start:]) {
				end = start
			}
		}
		if !utf8.Valid(data[:end]) {
			return invalidText
		}
		if end > 0 {
			escaped = jsonx.AppendEscaped(escaped[:0], data[:end])
			if _, e := dst.Write(escaped); e != nil {
				return e
			}
		}
		pending = copy(buf, data[end:])
		if err == io.EOF {
			if pending != 0 {
				return invalidText
			}
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// Close must also interrupt a read in progress during encoding selection.
func readBody(ctx context.Context, open OpenBody, read func(io.Reader) error) error {
	if err := context.Cause(ctx); err != nil {
		return err
	}
	stream, err := open()
	if err != nil {
		return err
	}
	closeStream := sync.OnceFunc(func() { stream.Close() })
	stop := context.AfterFunc(ctx, closeStream)
	defer stop()
	defer closeStream()
	if err := context.Cause(ctx); err != nil {
		return err
	}
	return read(stream)
}

func ChooseBodyEncoding(open OpenBody, contentType string) (string, error) {
	return chooseBodyEncoding(context.Background(), open, contentType)
}

func chooseBodyEncoding(ctx context.Context, open OpenBody, contentType string) (string, error) {
	tracker := newEncodingTracker(contentType)
	if tracker.Invalid() {
		return "base64", nil
	}
	err := readBody(ctx, open, func(src io.Reader) error {
		buf := make([]byte, streamChunkSize)
		for {
			n, err := src.Read(buf)
			tracker.Write(buf[:n])
			if tracker.Invalid() || err == io.EOF {
				return nil
			}
			if err != nil {
				return err
			}
		}
	})
	if err != nil {
		return "", err
	}
	return tracker.Finish(), nil
}

func encodeBase64Data(dst io.Writer, src io.Reader) error {
	raw := make([]byte, sliceBytes)
	encoded := make([]byte, base64.StdEncoding.EncodedLen(sliceBytes))
	pending := 0
	for {
		n, err := src.Read(raw[pending:])
		n += pending
		end := n
		if err != io.EOF {
			end -= n % 3
		}
		if end > 0 {
			base64.StdEncoding.Encode(encoded, raw[:end])
			if _, e := dst.Write(encoded[:base64.StdEncoding.EncodedLen(end)]); e != nil {
				return e
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		pending = copy(raw, raw[end:n])
	}
}

func (o *output) bodyData(encoding string, src io.Reader) {
	if o.err != nil {
		return
	}
	if encoding == "utf8" {
		o.err = encodeUTF8Data(o, src)
	} else {
		o.err = encodeBase64Data(o, src)
	}
	o.text(`"}`)
}

func RenderBody(encoding string, src io.ReadCloser) io.ReadCloser {
	return render(func(o *output) {
		o.text(`{"encoding":"` + encoding + `","data":"`)
		o.bodyData(encoding, src)
	}, func() { src.Close() })
}

func (o *output) openBody(open OpenBody, contentType, encoding string) {
	if o.err != nil {
		return
	}
	if encoding == "" {
		var err error
		encoding, err = chooseBodyEncoding(o.ctx, open, contentType)
		if err != nil {
			o.err = err
			return
		}
	}
	o.text(`{"encoding":"` + encoding + `","data":"`)
	if o.err != nil {
		return
	}
	o.err = readBody(o.ctx, open, func(src io.Reader) error {
		o.bodyData(encoding, src)
		return o.err
	})
}

func RenderOpenBody(open OpenBody, contentType string) io.ReadCloser {
	return render(func(o *output) { o.openBody(open, contentType, "") }, nil)
}
