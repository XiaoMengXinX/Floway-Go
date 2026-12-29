package image

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

func TestJSONEditReferenceIdentity(t *testing.T) {
	t.Parallel()
	source := jsonx.NewObject(jsonx.M("image_url", "https://example.org/input"), jsonx.M("extra", true))
	mask := jsonx.NewObject(jsonx.M("file_id", "mask"))
	images := jsonx.NewArray(source)
	input := jsonx.NewObject(jsonx.M("model", "m"), jsonx.M("images", images), jsonx.M("mask", mask), jsonx.M("__proto__", "original"))
	model, edit, msg := ParseJSONOpenAIImagesEdit(protocol.HTTPRequestBody{Kind: protocol.BodyJSON, Value: input})
	if msg != "" || model != "m" {
		t.Fatalf("model=%q message=%q", model, msg)
	}
	if len(edit.Images) != 1 || edit.Images[0].Reference != source || edit.Mask == nil || edit.Mask.Reference != mask {
		t.Fatal("image and mask must retain the original references")
	}
	if edit.Parameters.Len() != 1 || edit.Parameters.Field("__proto__") != "original" {
		t.Fatal("expected only the extra JSON parameter")
	}
	edit.Parameters.Set("__proto__", "updated")
	if input.Field("__proto__") != "original" || input.Field("mask") != mask || input.Field("images") != images || input.Field("model") != "m" {
		t.Fatal("parsed parameters changed the request body")
	}
}
