package hosts

import (
	"bytes"
	"context"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy/shared"
)

const whitespace = `\s\v\p{Zs}\x{2028}\x{2029}\x{feff}`

var boundaryPattern = regexp.MustCompile(`(?i);[` + whitespace + `]*boundary=(?:"((?:[^"\\]|\\[^\r\n\x{2028}\x{2029}])*)"|([^;` + whitespace + `]+))`)
var escapePattern = regexp.MustCompile(`\\(.)`)

func extractBoundary(contentType string) string {
	match := boundaryPattern.FindStringSubmatch(contentType)
	if match == nil {
		return ""
	}
	return strings.TrimRightFunc(escapePattern.ReplaceAllString(match[1], "$1")+match[2], jsonx.IsSpace)
}

var dispositionEscapes = strings.NewReplacer("%0D", "\r", "%0d", "\r", "%0A", "\n", "%0a", "\n", "%22", `"`)

func decodeDispositionValue(raw string) string {
	return dispositionEscapes.Replace(raw)
}

type disposition struct {
	kind, name string
	filename   *string
}

func parseContentDisposition(value string) disposition {
	typ, tail, ok := strings.Cut(value, ";")
	invalid := disposition{kind: "invalid"}
	if !ok || !strings.EqualFold(jsonx.Trim(typ), "form-data") {
		return invalid
	}
	result := disposition{kind: "ok"}
	hasName := false
	var extendedName, extendedFilename *string
	for {
		key, rest, ok := strings.Cut(strings.TrimLeft(tail, " \t;"), "=")
		if !ok {
			break
		}
		key = strings.ToLower(jsonx.Trim(key))
		var raw string
		if strings.HasPrefix(rest, `"`) {
			var b strings.Builder
			i := 1
			for i < len(rest) && rest[i] != '"' {
				if rest[i] == '\\' && i+1 < len(rest) {
					i++
				}
				b.WriteByte(rest[i])
				i++
			}
			if i == len(rest) {
				return invalid
			}
			raw, tail = b.String(), rest[i+1:]
		} else {
			raw, tail, _ = strings.Cut(rest, ";")
			raw = jsonx.Trim(raw)
		}
		decoded := decodeDispositionValue(raw)
		switch key {
		case "name*", "filename*":
			charset, rest, _ := strings.Cut(raw, "'")
			_, encoded, ok := strings.Cut(rest, "'")
			if !ok || !strings.EqualFold(jsonx.Trim(charset), "utf-8") {
				return invalid
			}
			value, err := url.PathUnescape(encoded)
			if err != nil || !utf8.ValidString(value) {
				return invalid
			}
			if key == "name*" {
				extendedName = &value
			} else {
				extendedFilename = &value
			}
		case "name":
			result.name, hasName = decoded, true
		case "filename":
			result.filename = &decoded
		}
	}
	if extendedName != nil {
		result.name, hasName = *extendedName, true
	}
	if extendedFilename != nil {
		result.filename = extendedFilename
	}
	if !hasName {
		return invalid
	}
	return result
}

type MultipartParseError struct{ Message string }

func (e *MultipartParseError) Error() string { return e.Message }

type multipartParser struct {
	ctx                         context.Context
	offload                     *inboundOffload
	delimiter, tail             []byte
	start, headers, done, eager bool
	headerBytes                 int
	disposition, media          *string
	part                        *multipartPart
	parts                       []protocol.HTTPMultipartPart
}

func newMultipartParser(ctx context.Context, contentType string) (*multipartParser, error) {
	boundary := extractBoundary(contentType)
	if boundary == "" {
		return nil, &MultipartParseError{"Multipart Content-Type is missing a valid boundary"}
	}
	return &multipartParser{ctx: ctx, delimiter: shared.UTF8Bytes("--" + boundary), start: true, parts: []protocol.HTTPMultipartPart{}}, nil
}

func (p *multipartParser) Abort(reason error) {
	if p.part != nil && p.part.writer != nil {
		p.part.writer.Abort(reason)
	}
	p.tail, p.part, p.parts, p.media, p.disposition = nil, nil, nil, nil, nil
}

func (p *multipartParser) Finish() ([]protocol.HTTPMultipartPart, error) {
	err := context.Cause(p.ctx)
	if err == nil && !p.done {
		err = &MultipartParseError{"Multipart body ended before closing boundary"}
	}
	if err != nil {
		p.Abort(err)
		return nil, err
	}
	return p.parts, nil
}

// A negative length means a false hit, zero needs another chunk.
func boundarySuffix(data []byte) (int, bool) {
	if bytes.HasPrefix(data, []byte("--")) {
		return 2, true
	}
	if len(data) == 1 && data[0] == '-' {
		return 0, false
	}
	for i, b := range data {
		switch b {
		case ' ', '\t':
			if i >= 1024 {
				return -1, false
			}
		case '\n':
			return i + 1, false
		case '\r':
			if i+1 == len(data) {
				return 0, false
			}
			if data[i+1] == '\n' {
				return i + 2, false
			}
			return -1, false
		default:
			return -1, false
		}
	}
	return 0, false
}

// Return the content end and the first byte after the delimiter line.
// With an incomplete line, retain its preceding newline for the next feed.
func (p *multipartParser) scan(data []byte) (end, after int, closed bool) {
	for pos := 0; ; {
		i := bytes.Index(data[pos:], p.delimiter)
		if i < 0 {
			from := max(0, len(data)-len(p.delimiter))
			if p.start && bytes.HasPrefix(p.delimiter, data) {
				return 0, 0, false
			}
			// Only a line start can turn into a delimiter on the next feed.
			if lf := bytes.IndexByte(data[from:], '\n'); lf >= 0 {
				end = from + lf
				if p.part != nil && end > 0 && data[end-1] == '\r' {
					end--
				}
				return end, 0, false
			}
			if p.part != nil && data[len(data)-1] == '\r' {
				return len(data) - 1, 0, false
			}
			return len(data), 0, false
		}
		i += pos
		pos = i + 1
		if i == 0 && !p.start || i > 0 && data[i-1] != '\n' {
			continue
		}
		n, closePart := boundarySuffix(data[i+len(p.delimiter):])
		if n < 0 {
			continue
		}
		end = i
		if end > 0 {
			end--
			if end > 0 && data[end-1] == '\r' {
				end--
			}
		}
		if n == 0 {
			return end, 0, false
		}
		return end, i + len(p.delimiter) + n, closePart
	}
}

func (p *multipartParser) header(line []byte) error {
	if len(line) != 0 {
		name, value, ok := strings.Cut(forgivingUTF8(line), ":")
		if ok {
			value = jsonx.Trim(value)
			switch strings.ToLower(jsonx.Trim(name)) {
			case "content-disposition":
				p.disposition = &value
			case "content-type":
				p.media = &value
			}
		}
		return nil
	}
	if p.disposition == nil {
		return &MultipartParseError{"Multipart part is missing Content-Disposition header"}
	}
	d := parseContentDisposition(*p.disposition)
	if d.kind != "ok" {
		return &MultipartParseError{"Multipart part has invalid Content-Disposition header"}
	}
	p.part = &multipartPart{d: d, media: p.media, binary: d.filename != nil || p.media != nil && !protocol.IsTextualMediaType(*p.media)}
	p.headers, p.headerBytes, p.disposition, p.media = false, 0, nil, nil
	return nil
}

func (p *multipartParser) Feed(data []byte) error {
	if err := context.Cause(p.ctx); err != nil {
		p.Abort(err)
		return err
	}
	if len(data) == 0 || p.done {
		return nil
	}
	if !p.headers && len(p.tail) > 0 {
		data = append(p.tail, data...)
		p.tail = nil
	}
	for len(data) > 0 {
		if p.headers {
			n := bytes.IndexByte(data, '\n')
			consumed := n + 1
			if n < 0 {
				consumed = len(data)
			}
			p.headerBytes += consumed
			if p.headerBytes > 65536 {
				return &MultipartParseError{"Multipart part header block exceeds maximum size"}
			}
			if n < 0 {
				p.tail = append(p.tail, data...)
				return nil
			}
			line := data[:n]
			if len(p.tail) > 0 {
				line = append(p.tail, line...)
				p.tail = nil
			}
			if err := p.header(bytes.TrimSuffix(line, []byte("\r"))); err != nil {
				return err
			}
			data = data[consumed:]
			continue
		}
		end, after, closed := p.scan(data)
		if p.part != nil {
			if err := p.writePart(data[:end:end], after != 0); err != nil {
				return err
			}
		}
		if after == 0 {
			if end > 0 {
				p.start = false
			}
			p.tail = bytes.Clone(data[end:])
			return nil
		}
		p.start = false
		if closed {
			p.done = true
			return nil
		}
		p.headers = true
		data = data[after:]
	}
	return nil
}

type multipartPart struct {
	d      disposition
	media  *string
	binary bool
	data   []byte
	valid  int
	size   int64
	writer *jsonx.BlobWriter
}

func (p *multipartParser) writePart(chunk []byte, final bool) error {
	a := p.part
	a.size += int64(len(chunk))
	if !a.binary {
		// Keep original bytes until even a truncated final rune has been ruled out.
		if p.eager {
			a.data = chunk
		} else {
			a.data = append(a.data, chunk...)
		}
		chunk = nil
		end := len(a.data)
		if !final && end > a.valid {
			end = a.valid + completePrefix(a.data[a.valid:])
		}
		a.binary = !utf8.Valid(a.data[a.valid:end])
		a.valid = end
	}
	if a.binary {
		if a.writer == nil && p.offload != nil && a.size >= 128<<10 {
			key, err := p.offload.allocateFileKey(jsonx.BlobBase64Binary)
			if err != nil {
				return err
			}
			a.writer = jsonx.OpenBlobWriter(p.ctx, p.offload.pack, key)
			if _, err = a.writer.Write(a.data); err != nil {
				return err
			}
			a.data = nil
		}
		if a.writer != nil {
			if _, err := a.writer.Write(chunk); err != nil {
				return err
			}
		} else if p.eager && a.data == nil {
			a.data = chunk
		} else {
			a.data = append(a.data, chunk...)
		}
	}
	if !final {
		return nil
	}
	part := protocol.HTTPMultipartPart{Name: a.d.name, ContentType: a.media}
	if !a.binary {
		part.Value = string(bytes.TrimPrefix(a.data, []byte("\ufeff")))
	} else {
		file := &protocol.UploadedFile{MediaType: "application/octet-stream", Bytes: a.data}
		if a.d.filename != nil {
			file.Name = *a.d.filename
			file.MediaType = "text/plain"
		}
		if a.media != nil {
			file.MediaType = *a.media
		}
		if a.writer != nil {
			if err := a.writer.Finish(); err != nil {
				return err
			}
			length := (a.size + 2) / 3 * 4
			ref := jsonx.BlobRef{FileKey: a.writer.FileKey, Encoding: jsonx.BlobBase64Binary, RawByteLength: a.size, TextByteLength: length, JSONEscapedByteLength: length}
			file.Lazy = &protocol.LazyFileContent{ByteLength: a.size, Base64: jsonx.NewText(jsonx.BlobChunk(ref)).(jsonx.LazyText)}
		}
		part.File = file
	}
	p.parts = append(p.parts, part)
	p.part = nil
	return nil
}

// ParseMultipartBytes returns nil on malformed input. File slices may alias data.
func ParseMultipartBytes(data []byte, contentType string) []protocol.HTTPMultipartPart {
	p, err := newMultipartParser(context.Background(), contentType)
	if err != nil {
		return nil
	}
	p.eager = true
	if p.Feed(data) != nil {
		return nil
	}
	parts, _ := p.Finish()
	return parts
}
