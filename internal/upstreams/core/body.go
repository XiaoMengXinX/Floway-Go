package core

import (
	"bytes"
	"strings"
	"unicode/utf8"

	"github.com/XiaoMengXinX/Floway-Go/internal/bodysource"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

// SnippetChars is the usual length of a [FormatBodySnippet].
const SnippetChars = 1024

const (
	emptySnippet  = "<empty>"
	byteOrderMark = "\uFEFF"
)

// FormatBodySnippet returns the start of a body for use in an error, at most
// maxChars UTF-16 code units of it.
func FormatBodySnippet(body common.BufferedHTTPBody, maxChars int) string {
	var text string
	switch body.Kind {
	case common.BodyText:
		text = body.Text
	case common.BodyBytes:
		text = decodeText(body.Bytes)
	case common.BodyJSON:
		text = common.JSONText(body.Value)
	}
	if text == "" {
		return emptySnippet
	}
	if len(text) > maxChars && jsonx.UTF16Len(text) > maxChars {
		return jsonx.Slice(text, 0, maxChars) + "...[truncated]"
	}
	return text
}

// decodeText converts bytes like the text method of a Fetch response.
func decodeText(data []byte) string {
	data = bytes.TrimPrefix(data, []byte(byteOrderMark))
	if utf8.Valid(data) {
		return string(data)
	}
	var text strings.Builder
	for len(data) > 0 {
		r, size := utf8.DecodeRune(data)
		if r == utf8.RuneError && size == 1 {
			size = invalidLen(data)
		}
		text.WriteRune(r)
		data = data[size:]
	}
	return text.String()
}

// invalidLen returns how many bytes at the start of data one replacement
// character stands for: the longest prefix of a valid sequence.
func invalidLen(data []byte) int {
	for n := min(len(data), utf8.UTFMax-1); n > 1; n-- {
		if !utf8.FullRune(data[:n]) {
			return n
		}
	}
	return 1
}

// ParseBufferedBody interprets a body according to its content type, which is
// empty if there is none. Bytes lose a byte order mark, text does not.
func ParseBufferedBody[T string | []byte](input T, contentType string) common.BufferedHTTPBody {
	if len(input) == 0 {
		return common.BufferedHTTPBody{Kind: common.BodyNone}
	}
	if data, ok := any(input).([]byte); ok {
		if !utf8.Valid(data) {
			return common.BufferedHTTPBody{Kind: common.BodyBytes, Bytes: data}
		}
		input = T(bytes.TrimPrefix(data, []byte(byteOrderMark)))
	}
	text := string(input)
	asText := common.BufferedHTTPBody{Kind: common.BodyText, Text: text}
	declared := jsonx.Trim(contentType) != ""
	if declared && !common.IsJSONMediaType(contentType) {
		return asText
	}
	trimmed := jsonx.Trim(text)
	if trimmed == "" {
		return asText
	}
	value, err := jsonx.Parse(trimmed)
	if err != nil {
		return asText
	}
	if !declared {
		switch value.(type) {
		case *jsonx.Object, *jsonx.Array:
		default:
			return asText
		}
	}
	return common.BufferedHTTPBody{Kind: common.BodyJSON, Value: value}
}

// DecodeJSONObject reads the plain content type and returns the JSON object.
// An invalid body yields a [*ContractError].
func DecodeJSONObject(body common.BufferedHTTPBody, head ResponseHead) (*jsonx.Object, error) {
	contentType, err := head.contentType()
	if err != nil {
		return nil, err
	}
	if object, ok := body.Value.(*jsonx.Object); ok && body.Kind == common.BodyJSON {
		return object, nil
	}
	status := common.StringOf(jsonx.Int(int64(head.Status)))
	snippet := FormatBodySnippet(body, SnippetChars)
	message := "Upstream returned invalid JSON (" + status + "): " + snippet
	switch {
	case body.Kind == common.BodyJSON:
		message = "Upstream returned non-object JSON (" + status + "): " + snippet
	case body.Kind == common.BodyNone, body.Kind == common.BodyText && jsonx.Trim(body.Text) == "":
		message = "Upstream returned invalid JSON (" + status + "): empty body"
		snippet = emptySnippet
	}
	return nil, &ContractError{
		Message: message, Status: head.Status, ContentType: contentType, BodySnippet: snippet, Headers: head.Headers,
	}
}

// SerializeRequestBody encodes a body and returns it with the headers that
// describe it. The result is nil for a request without a body. store is needed
// if the body refers to stored blobs.
func SerializeRequestBody(body common.HTTPRequestBody, headers pipeline.Headers, store jsonx.BlobStore) (bodysource.Replayable, pipeline.Headers, error) {
	switch body.Kind {
	case common.BodyJSON:
		encoded, err := jsonx.NewReplayableBody(body.Value, store)
		if err != nil {
			return nil, nil, err
		}
		if !headers.Has("content-type") {
			headers = headers.With(pipeline.Plain("content-type", "application/json"))
		}
		return encoded, headers, nil
	case common.BodyMultipart:
		encoded, contentType, err := EncodeMultipartBody(body.Parts, store)
		if err != nil {
			return nil, nil, err
		}
		return encoded, headers.With(pipeline.Plain("content-type", contentType)), nil
	case common.BodyText:
		return httpx.BytesBody(jsonx.ToWellFormed(body.Text)), headers, nil
	}
	return nil, headers, nil
}
