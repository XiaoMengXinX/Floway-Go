package geminigeneratecontent

import "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"

var (
	spillInlineData = &jsonx.SpillSchema{Fields: map[string]*jsonx.SpillSchema{"data": {Text: true}}}
	spillContent    = &jsonx.SpillSchema{Fields: map[string]*jsonx.SpillSchema{
		"parts": {Items: &jsonx.SpillSchema{Fields: map[string]*jsonx.SpillSchema{
			"text":       {Text: true},
			"inlineData": spillInlineData,
			"fileData":   {Fields: map[string]*jsonx.SpillSchema{"fileUri": {Text: true}}},
			"functionResponse": {Fields: map[string]*jsonx.SpillSchema{
				"parts": {Items: &jsonx.SpillSchema{Fields: map[string]*jsonx.SpillSchema{"inlineData": spillInlineData}}},
			}},
		}}},
	}}
	spillContents = &jsonx.SpillSchema{Items: spillContent}
)

// PayloadSpillSchema selects GenerateContent parts.
var PayloadSpillSchema = &jsonx.SpillSchema{Fields: map[string]*jsonx.SpillSchema{
	"contents":          spillContents,
	"systemInstruction": spillContent,
}}

// CountTokensSpillSchema covers direct contents and the nested GenerateContent request.
var CountTokensSpillSchema = &jsonx.SpillSchema{Fields: map[string]*jsonx.SpillSchema{
	"contents":               spillContents,
	"generateContentRequest": PayloadSpillSchema,
}}
