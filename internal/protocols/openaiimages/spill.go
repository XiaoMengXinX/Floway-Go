package openaiimages

import "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"

var spillImage = &jsonx.SpillSchema{Fields: map[string]*jsonx.SpillSchema{"image_url": {Text: true}}}

// EditsSpillSchema selects image references in JSON edit requests.
var EditsSpillSchema = &jsonx.SpillSchema{Fields: map[string]*jsonx.SpillSchema{
	"images": {Items: spillImage},
	"mask":   spillImage,
}}
