package openaiimages

import (
	"encoding/base64"
	"fmt"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

// EditsRequest is a request to edit images, which clients can send as a form or
// as JSON.
type EditsRequest struct {
	Images     []EditsSource
	Mask       *EditsSource
	Parameters *jsonx.Object // everything else but the model
}

// EditsSourceKind says where an [EditsSource] has its image.
type EditsSourceKind string

const (
	EditsUpload    EditsSourceKind = "upload"    // in File
	EditsInline    EditsSourceKind = "inline"    // in a data URL in Reference
	EditsReference EditsSourceKind = "reference" // elsewhere, as Reference says
)

// EditsSource is an image or mask of an [EditsRequest].
type EditsSource struct {
	Kind EditsSourceKind
	File *common.UploadedFile
	// Reference has an image_url or a file_id.
	Reference *jsonx.Object
}

// EditsBody encodes a request as a form if that can express it, and otherwise as
// JSON. Blobs are not read.
func EditsBody(request *EditsRequest, model string) common.HTTPRequestBody {
	if parts, ok := editsParts(request, model); ok {
		return common.HTTPRequestBody{Kind: common.BodyMultipart, Parts: parts}
	}
	return common.HTTPRequestBody{Kind: common.BodyJSON, Value: EditsJSON(request, model)}
}

func editsParts(request *EditsRequest, model string) ([]common.HTTPMultipartPart, bool) {
	if slices.ContainsFunc(request.Images, EditsSource.requiresJSON) || (request.Mask != nil && request.Mask.requiresJSON()) {
		return nil, false
	}
	var parts []common.HTTPMultipartPart
	for key, value := range request.Parameters.All() {
		switch value.(type) {
		case string, bool, jsonx.Number:
			parts = append(parts, common.HTTPMultipartPart{Name: key, Value: fmt.Sprint(value)})
		default:
			return nil, false
		}
	}
	imageField := "image[]"
	if len(request.Images) == 1 {
		imageField = "image"
	}
	for i := range request.Images {
		file, ok := request.Images[i].uploadedFile(i)
		if !ok {
			return nil, false
		}
		parts = append(parts, common.HTTPMultipartPart{Name: imageField, File: file})
	}
	if request.Mask != nil {
		file, ok := request.Mask.uploadedFile(len(request.Images))
		if !ok {
			return nil, false
		}
		parts = append(parts, common.HTTPMultipartPart{Name: "mask", File: file})
	}
	return append(parts, common.HTTPMultipartPart{Name: "model", Value: model}), true
}

func (s EditsSource) requiresJSON() bool {
	return s.Kind == EditsReference || (s.Kind != EditsUpload && (s.Reference.Len() != 1 || !s.Reference.Has("image_url")))
}

func (s *EditsSource) uploadedFile(index int) (*common.UploadedFile, bool) {
	if s.Kind == EditsUpload {
		return s.File, true
	}
	name := fmt.Sprintf("image-%d", index)
	url := s.Reference.Field("image_url")
	if text, ok := url.(string); ok {
		image, ok := common.ParseBase64ImageDataURL(text)
		if !ok {
			return nil, false
		}
		data, err := jsonx.DecodeForgivingBase64(image.Base64)
		if err != nil {
			return nil, false
		}
		return &common.UploadedFile{Name: name, MediaType: image.MimeType, Bytes: data}, true
	}
	prefix, ok, err := jsonx.MatchInlineDataURLPrefix(url)
	if err != nil || !ok || !common.IsImageMediaType(prefix.MimeType) {
		return nil, false
	}
	content, ok := prefix.Rest.(jsonx.LazyText)
	if !ok {
		return nil, false
	}
	length, ok := jsonx.StrictLazyBase64DecodedLen(content)
	if !ok {
		return nil, false
	}
	return &common.UploadedFile{
		Name: name, MediaType: common.MediaTypeEssence(prefix.MimeType),
		Lazy: &common.LazyFileContent{Base64: content, ByteLength: length},
	}, true
}

// EditsJSON encodes a request as JSON.
func EditsJSON(request *EditsRequest, model string) *jsonx.Object {
	payload := request.Parameters.ShallowCopy()
	images := jsonx.NewArray()
	for i := range request.Images {
		images.Append(request.Images[i].jsonReference())
	}
	payload.Set("images", images)
	if request.Mask != nil {
		payload.Set("mask", request.Mask.jsonReference())
	}
	payload.Set("model", model)
	return payload
}

func (s *EditsSource) jsonReference() *jsonx.Object {
	if s.Kind != EditsUpload {
		return s.Reference
	}
	var url jsonx.Value = "data:" + s.File.MediaType + ";base64,"
	if s.File.IsLazy() {
		url = jsonx.ConcatText(url, s.File.Lazy.Base64)
	} else {
		url = url.(string) + base64.StdEncoding.EncodeToString(s.File.Bytes)
	}
	return jsonx.NewObject(jsonx.M("image_url", url))
}
