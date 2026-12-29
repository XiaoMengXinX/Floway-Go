package hosts

import (
	"bytes"
	"io"
	"mime"
	"mime/multipart"
	"regexp"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy/shared"
)

type ZeroCopyMultipartResult struct {
	Kind  string
	Parts []protocol.HTTPMultipartPart
}

func indexOfBytes(data, needle []byte, from int) int {
	if len(needle) == 0 || from < 0 || from > len(data)-len(needle) {
		return -1
	}
	i := bytes.Index(data[from:], needle)
	if i < 0 {
		return -1
	}
	return from + i
}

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
	for {
		key, rest, ok := strings.Cut(strings.TrimLeft(tail, " \t;"), "=")
		if !ok {
			break
		}
		key = strings.ToLower(jsonx.Trim(key))
		if strings.HasSuffix(key, "*") {
			return disposition{kind: "fallback"}
		}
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
		case "name":
			result.name, hasName = decoded, true
		case "filename":
			result.filename = &decoded
		}
	}
	if !hasName {
		return invalid
	}
	return result
}

func isBoundaryTerminator(data []byte, pos int) bool {
	if pos >= len(data) || bytes.HasPrefix(data[pos:], []byte("--")) {
		return true
	}
	rest := bytes.TrimLeft(data[pos:], " \t")
	return len(rest) == 0 || rest[0] == '\n' || bytes.HasPrefix(rest, []byte("\r\n"))
}

func findNextBoundary(data, delimiter []byte, from int) (end, after int) {
	for cursor := from; ; {
		hit := indexOfBytes(data, delimiter, cursor)
		if hit < 0 {
			return -1, -1
		}
		cursor = hit + 1
		if hit == from || data[hit-1] != '\n' || !isBoundaryTerminator(data, hit+len(delimiter)) {
			continue
		}
		end = hit - 1
		if end > from && data[end-1] == '\r' {
			end--
		}
		return end, hit + len(delimiter)
	}
}

func partValue(d disposition, contentType *string, data []byte) protocol.HTTPMultipartPart {
	part := protocol.HTTPMultipartPart{Name: d.name, ContentType: contentType}
	file := protocol.UploadedFile{Bytes: data, MediaType: "application/octet-stream"}
	if d.filename != nil {
		file.Name = *d.filename
		file.MediaType = "text/plain"
	} else if contentType == nil || protocol.IsTextualMediaType(*contentType) {
		if text, err := fatalUTF8(data); err == nil {
			part.Value = text
			return part
		}
	}
	if contentType != nil {
		file.MediaType = *contentType
	}
	part.File = &file
	return part
}

// ParseMultipartZeroCopy returns file contents as slices of data.
func ParseMultipartZeroCopy(data []byte, contentType string) ZeroCopyMultipartResult {
	invalid := ZeroCopyMultipartResult{Kind: "invalid"}
	boundary := extractBoundary(contentType)
	if boundary == "" {
		return invalid
	}
	delimiter := shared.UTF8Bytes("--" + boundary)
	pos := len(delimiter)
	if !bytes.HasPrefix(data, delimiter) || !isBoundaryTerminator(data, pos) {
		_, pos = findNextBoundary(data, delimiter, 0)
	}
	parts := []protocol.HTTPMultipartPart{}
	for pos >= 0 && pos < len(data) {
		if bytes.HasPrefix(data[pos:], []byte("--")) {
			return ZeroCopyMultipartResult{Kind: "ok", Parts: parts}
		}
		for pos < len(data) && (data[pos] == ' ' || data[pos] == '\t') {
			pos++
		}
		if bytes.HasPrefix(data[pos:], []byte("\r\n")) {
			pos += 2
		} else if pos < len(data) && data[pos] == '\n' {
			pos++
		} else {
			return invalid
		}
		var dispositionValue string
		var media *string
		for {
			n := bytes.IndexByte(data[pos:], '\n')
			if n < 0 {
				return invalid
			}
			line := bytes.TrimSuffix(data[pos:pos+n], []byte("\r"))
			pos += n + 1
			if len(line) == 0 {
				break
			}
			name, value, ok := strings.Cut(forgivingUTF8(line), ":")
			if !ok {
				continue
			}
			value = jsonx.Trim(value)
			switch strings.ToLower(jsonx.Trim(name)) {
			case "content-disposition":
				dispositionValue = value
			case "content-type":
				media = &value
			}
		}
		d := parseContentDisposition(dispositionValue)
		if d.kind != "ok" {
			return ZeroCopyMultipartResult{Kind: d.kind}
		}
		end, after := findNextBoundary(data, delimiter, pos)
		if end < 0 {
			return invalid
		}
		parts = append(parts, partValue(d, media, data[pos:end:end]))
		pos = after
	}
	return invalid
}

func fileToUploadedFile(name, mediaType string, data []byte) *protocol.UploadedFile {
	for _, r := range mediaType {
		if r < 0x20 || r > 0x7e {
			mediaType = ""
			break
		}
	}
	return &protocol.UploadedFile{Name: name, MediaType: strings.ToLower(mediaType), Bytes: data}
}

var extendedFilename = regexp.MustCompile(`(?i);[ 	]*filename\*[ 	]*=[ 	]*([^;]*)`)

// The formData path reparses all parts, including those before a starred parameter.
func parseFormData(data []byte, contentType string) ([]protocol.HTTPMultipartPart, bool) {
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil || params["boundary"] == "" {
		return nil, false
	}
	boundary := []byte(params["boundary"])
	reader := multipart.NewReader(bytes.NewReader(data), params["boundary"])
	parts := []protocol.HTTPMultipartPart{}
	for {
		p, err := reader.NextRawPart()
		if err == io.EOF {
			return parts, true
		}
		if err != nil {
			return nil, false
		}
		raw := p.Header.Get("Content-Disposition")
		// ParseMediaType silently drops extended parameters with unsupported charsets.
		if match := extendedFilename.FindStringSubmatch(raw); match != nil && !strings.HasPrefix(strings.ToLower(match[1]), "utf-8''") {
			return nil, false
		}
		typ, fields, err := mime.ParseMediaType(raw)
		name, ok := fields["name"]
		if err != nil || typ != "form-data" || !ok {
			return nil, false
		}
		body, err := io.ReadAll(p)
		// Undici searches for the bare boundary before validating its CRLF prefix.
		if err != nil || bytes.Contains(body, boundary) {
			return nil, false
		}
		if p.Header.Get("Content-Transfer-Encoding") == "base64" {
			body, err = jsonx.DecodeForgivingBase64(string(body))
			if err != nil {
				return nil, false
			}
		}
		part := protocol.HTTPMultipartPart{Name: name}
		if filename, ok := fields["filename"]; ok {
			media := "text/plain"
			if values := p.Header.Values("Content-Type"); len(values) != 0 {
				media = values[0]
			}
			part.File = fileToUploadedFile(filename, media, body)
			if part.File.MediaType != "" {
				part.ContentType = &part.File.MediaType
			}
		} else {
			part.Value = forgivingUTF8(body)
		}
		parts = append(parts, part)
	}
}
