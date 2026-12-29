package openaichatcompletions

import "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"

var (
	spillText = &jsonx.SpillSchema{Text: true}
	spillPart = &jsonx.SpillSchema{Fields: map[string]*jsonx.SpillSchema{
		"text": spillText, "refusal": spillText,
		"image_url":   {Fields: map[string]*jsonx.SpillSchema{"url": spillText}},
		"input_audio": {Fields: map[string]*jsonx.SpillSchema{"data": spillText}},
		"file":        {Fields: map[string]*jsonx.SpillSchema{"file_data": spillText}},
	}}
	spillMessage = &jsonx.SpillSchema{Fields: map[string]*jsonx.SpillSchema{
		"content": {Text: true, Items: spillPart},
		"refusal": spillText, "reasoning": spillText, "reasoning_text": spillText, "reasoning_content": spillText,
		"tool_calls": {Items: &jsonx.SpillSchema{Fields: map[string]*jsonx.SpillSchema{
			"custom": {Fields: map[string]*jsonx.SpillSchema{"input": spillText}},
		}}},
	}}
)

// PayloadSpillSchema selects text in predictions and chat messages.
var PayloadSpillSchema = &jsonx.SpillSchema{Fields: map[string]*jsonx.SpillSchema{
	"prediction": {Fields: map[string]*jsonx.SpillSchema{
		"content": {Text: true, Items: &jsonx.SpillSchema{Fields: map[string]*jsonx.SpillSchema{"text": spillText}}},
	}},
	"messages": {Items: spillMessage},
}}
