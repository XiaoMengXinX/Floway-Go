package anthropicmessages

import "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"

var (
	spillText     = &jsonx.SpillSchema{Text: true}
	spillTextPart = &jsonx.SpillSchema{Fields: map[string]*jsonx.SpillSchema{"text": spillText}}
	spillSource   = &jsonx.SpillSchema{Fields: map[string]*jsonx.SpillSchema{
		"data": spillText, "url": spillText,
		"content": {Text: true, Items: &jsonx.SpillSchema{Fields: map[string]*jsonx.SpillSchema{
			"text":   spillText,
			"source": {Fields: map[string]*jsonx.SpillSchema{"data": spillText, "url": spillText}},
		}}},
	}}
	spillResultPart = &jsonx.SpillSchema{Fields: map[string]*jsonx.SpillSchema{
		"text": spillText, "source": spillSource,
		"content": {Items: spillTextPart},
	}}
	spillBlock = &jsonx.SpillSchema{Fields: map[string]*jsonx.SpillSchema{
		"text": spillText, "thinking": spillText, "source": spillSource,
		"content": {Text: true, Items: spillResultPart},
	}}
)

// PayloadSpillSchema selects message blocks and nested tool result parts.
var PayloadSpillSchema = &jsonx.SpillSchema{Fields: map[string]*jsonx.SpillSchema{
	"system": {Text: true, Items: spillTextPart},
	"messages": {Items: &jsonx.SpillSchema{Fields: map[string]*jsonx.SpillSchema{
		"content": {Text: true, Items: spillBlock},
	}}},
}}
