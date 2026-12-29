package openairesponses

import "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"

var (
	spillText  = &jsonx.SpillSchema{Text: true}
	spillTools = &jsonx.SpillSchema{Items: &jsonx.SpillSchema{Fields: map[string]*jsonx.SpillSchema{
		"input_image_mask": {Fields: map[string]*jsonx.SpillSchema{"image_url": spillText}},
	}}}
	spillTextParts = &jsonx.SpillSchema{Items: &jsonx.SpillSchema{Fields: map[string]*jsonx.SpillSchema{"text": spillText}}}
)

func spillParts(output bool) *jsonx.SpillSchema {
	fields := map[string]*jsonx.SpillSchema{
		"text": spillText, "refusal": spillText, "image_url": spillText,
		"file_data": spillText, "file_url": spillText, "audio_url": spillText,
	}
	if output {
		fields["stdout"], fields["stderr"] = spillText, spillText
	}
	return &jsonx.SpillSchema{Fields: fields}
}

// ItemSpillSchema selects text fields in a Responses input item.
var ItemSpillSchema = &jsonx.SpillSchema{Fields: map[string]*jsonx.SpillSchema{
	"content":        {Text: true, Items: spillParts(false)},
	"output":         {Text: true, Items: spillParts(true), Fields: map[string]*jsonx.SpillSchema{"image_url": spillText}},
	"input":          spillText,
	"summary":        spillTextParts,
	"results":        spillTextParts,
	"tools":          spillTools,
	"code":           spillText,
	"result":         spillText,
	"revised_prompt": spillText,
	"outputs":        {Items: &jsonx.SpillSchema{Fields: map[string]*jsonx.SpillSchema{"logs": spillText, "url": spillText}}},
	"operation":      {Fields: map[string]*jsonx.SpillSchema{"diff": spillText}},
	"error":          spillText,
}}

// PayloadSpillSchema covers both scalar input and lists of Responses items.
var PayloadSpillSchema = &jsonx.SpillSchema{Fields: map[string]*jsonx.SpillSchema{
	"instructions": spillText,
	"input":        {Text: true, Items: ItemSpillSchema},
	"tools":        spillTools,
}}
