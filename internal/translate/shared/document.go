package shared

import (
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// DocumentCloseTag ends a document written as text.
const DocumentCloseTag = "</document>"

var documentEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// DocumentOpening returns the text that precedes the content of an IR document
// in protocols without documents.
func DocumentOpening(document *jsonx.Object) (string, error) {
	lines := []string{"<document>"}
	for _, field := range []string{"title", "context"} {
		value := document.Field(field)
		if value == nil || value == jsonx.Undefined {
			continue
		}
		text, ok := value.(string)
		if !ok {
			return "", jsonx.TypeErrorf("value.replaceAll is not a function")
		}
		lines = append(lines, "<"+field+">"+documentEscaper.Replace(text)+"</"+field+">")
	}
	return strings.Join(lines, "\n"), nil
}

// DocumentImage returns the media of an image part inside a document, for
// protocols that cannot transform images.
func DocumentImage(part *jsonx.Object) (jsonx.Value, error) {
	transformations, _ := part.Object("transformations")
	if transformations.Field("oversized_image") != jsonx.Undefined {
		return nil, NewInputError("Cannot translate document image transformations to this protocol.")
	}
	return part.Field("image"), nil
}
