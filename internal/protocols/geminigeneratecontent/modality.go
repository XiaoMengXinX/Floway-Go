package geminigeneratecontent

import (
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

// WantsImageOutput is the predicate for pipeline callbacks that propagate
// thrown errors. Use ReadImageOutput at boundaries that return errors.
func WantsImageOutput(payload *jsonx.Object) bool {
	wants, err := ReadImageOutput(payload)
	if err != nil {
		panic(err)
	}
	return wants
}

// ReadImageOutput reports image output requests and malformed responseModalities.
func ReadImageOutput(payload *jsonx.Object) (bool, error) {
	config, _ := payload.Object("generationConfig")
	value := config.Field("responseModalities")
	modalities, ok := value.(*jsonx.Array)
	if !ok && value != nil && value != jsonx.Undefined {
		return false, jsonx.TypeErrorf("((intermediate value) ?? []).some is not a function")
	}
	for _, modality := range modalities.All() {
		if name, ok := modality.(string); ok && strings.ToUpper(name) == "IMAGE" {
			return true, nil
		}
	}
	return false, nil
}

// HasInlineInputImages reports whether a request contains an image as inline
// data outside of thoughts.
func HasInlineInputImages(payload *jsonx.Object) (bool, error) {
	contents, ok := payload.Field("contents").(*jsonx.Array)
	if v := payload.Field("contents"); !ok && v != nil && v != jsonx.Undefined {
		return false, jsonx.TypeErrorf("(payload.contents ?? []).some is not a function")
	}
	for _, item := range contents.All() {
		content, err := common.ReadableObject(item, "parts")
		if err != nil {
			return false, err
		}
		parts, ok := content.Field("parts").(*jsonx.Array)
		if v := content.Field("parts"); !ok && v != nil && v != jsonx.Undefined {
			return false, jsonx.TypeErrorf("(content.parts ?? []).some is not a function")
		}
		for _, item := range parts.All() {
			part, err := common.ReadableObject(item, "thought")
			if err != nil {
				return false, err
			}
			if isImage, err := isInlineImage(part); isImage || err != nil {
				return isImage, err
			}
		}
	}
	return false, nil
}

func isInlineImage(part *jsonx.Object) (bool, error) {
	if thought, _ := part.Bool("thought"); thought || part.Field("inlineData") == jsonx.Undefined {
		return false, nil
	}
	_, mime, err := ReadInlineData(part.Field("inlineData"))
	return mime.Type == "image", err
}

// ReadInlineData reads an inlineData value and parses its MIME type. A missing
// or malformed MIME string gives an empty MediaType.
func ReadInlineData(value jsonx.Value) (*jsonx.Object, common.MediaType, error) {
	data, err := common.ReadableObject(value, "mimeType")
	if err != nil {
		return nil, common.MediaType{}, err
	}
	raw := data.Field("mimeType")
	if raw == nil || raw == jsonx.Undefined {
		return data, common.MediaType{}, nil
	}
	header, ok := raw.(string)
	if !ok {
		return nil, common.MediaType{}, jsonx.TypeErrorf("header.charCodeAt is not a function")
	}
	mime, _ := common.ParseMediaType(header)
	return data, mime, nil
}
