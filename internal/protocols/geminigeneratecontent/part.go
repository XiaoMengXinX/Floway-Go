package geminigeneratecontent

import (
	"errors"
	"fmt"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
)

// PartKind says which content a part carries.
type PartKind string

const (
	PartSignatureOnly       PartKind = "" // only a thoughtSignature
	PartText                PartKind = "text"
	PartInlineData          PartKind = "inline_data"
	PartFunctionCall        PartKind = "function_call"
	PartFunctionResponse    PartKind = "function_response"
	PartFileData            PartKind = "file_data"
	PartExecutableCode      PartKind = "executable_code"
	PartCodeExecutionResult PartKind = "code_execution_result"
	PartToolCall            PartKind = "tool_call"
	PartToolResponse        PartKind = "tool_response"
)

// partDataFields are the members that hold content, of which a part has at most
// one.
var partDataFields = []struct {
	name string
	kind PartKind
}{
	{"text", PartText},
	{"inlineData", PartInlineData},
	{"functionCall", PartFunctionCall},
	{"functionResponse", PartFunctionResponse},
	{"fileData", PartFileData},
	{"executableCode", PartExecutableCode},
	{"codeExecutionResult", PartCodeExecutionResult},
	{"toolCall", PartToolCall},
	{"toolResponse", PartToolResponse},
}

// HasPartData reports whether part has any content, which may be null.
func HasPartData(part *jsonx.Object) bool {
	for _, field := range partDataFields {
		if part.Field(field.name) != jsonx.Undefined {
			return true
		}
	}
	return false
}

// KindOfPart returns the kind of part. A part without recognized content or with
// several contents is an error.
func KindOfPart(part *jsonx.Object) (PartKind, error) {
	var kind PartKind
	var fields []string
	for _, field := range partDataFields {
		if part.Field(field.name) != jsonx.Undefined {
			kind = field.kind
			fields = append(fields, field.name)
		}
	}
	switch {
	case len(fields) > 1:
		return "", fmt.Errorf("Gemini generateContent part sets conflicting content fields: %s.", strings.Join(fields, ", "))
	case len(fields) == 1 || part.Field("thoughtSignature") != jsonx.Undefined:
		return kind, nil
	}
	keys := "(none)"
	if part.Len() > 0 {
		keys = strings.Join(part.Keys(), ", ")
	}
	return "", errors.New("Gemini generateContent part has no recognized content. Keys present: " + keys + ".")
}

// PartList collects the parts of streamed content. Consecutive deltas of plain
// text become one part, whereas thoughts and anything with a signature or other
// metadata stay separate.
type PartList struct {
	parts *jsonx.Array
	// growing is the last part if text has been appended to it, and text is its
	// content.
	growing *jsonx.Object
	text    common.TextAccumulator
}

// NewPartList returns a list that appends to parts, which it modifies.
func NewPartList(parts *jsonx.Array) *PartList { return &PartList{parts: parts} }

// Array returns the parts. The array and the text of its last part change with
// later calls to Append.
func (l *PartList) Array() *jsonx.Array { return l.parts }

// Append adds a part, which is not modified, and returns the index at which its
// content is found.
func (l *PartList) Append(value jsonx.Value) (index int, err error) {
	part, _ := value.(*jsonx.Object)
	var last *jsonx.Object
	if n := l.parts.Len(); n > 0 {
		last, _ = l.parts.At(n - 1).(*jsonx.Object)
	}
	if isPlainText(last) {
		if _, err := common.ReadableObject(value, "text"); err != nil {
			return 0, err
		}
		if isPlainText(part) {
			l.extend(last, part)
			return l.parts.Len() - 1, nil
		}
	}
	added := jsonx.NewObject()
	members, _ := jsvalue.OwnProperties(value)
	added.Assign(members)
	l.parts.Append(added)
	return l.parts.Len() - 1, nil
}

func (l *PartList) extend(last, part *jsonx.Object) {
	if l.growing != last {
		l.growing, l.text = last, common.TextAccumulator{}
		text, _ := last.String("text")
		l.text.Append(text)
	}
	text, _ := part.String("text")
	l.text.Append(text)
	last.Set("text", l.text.String())
}

// isPlainText reports whether part is text without any metadata.
func isPlainText(part *jsonx.Object) bool {
	if _, ok := part.String("text"); !ok {
		return false
	}
	for key, value := range part.All() {
		if key != "text" && !(key == "thought" && value == false) {
			return false
		}
	}
	return true
}
