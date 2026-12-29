package image

import (
	"context"
	"fmt"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiimages"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

const editsPrefix = "OpenAI Images Edits "

func jsonRequest(body protocol.HTTPRequestBody, prefix string) (string, *jsonx.Object, string) {
	if body.Kind != protocol.BodyJSON {
		return "", nil, prefix + "request body must be valid JSON."
	}
	o, ok := body.Value.(*jsonx.Object)
	if !ok {
		return "", nil, prefix + "request body must be an object."
	}
	model, _ := o.String("model")
	if model == "" {
		return "", nil, prefix + "request body must include a model string."
	}
	rest := o.ShallowCopy()
	rest.Delete("model")
	return model, rest, ""
}

func editSource(value any, path string) (openaiimages.EditsSource, string) {
	o, ok := value.(*jsonx.Object)
	if !ok {
		return openaiimages.EditsSource{}, path + " must be an object."
	}
	url, hasURL := o.String("image_url")
	_, hasID := o.String("file_id")
	source := openaiimages.EditsSource{Kind: openaiimages.EditsReference, Reference: o}
	switch {
	case hasURL && !o.Has("file_id"):
		if isBase64, _ := protocol.IsBase64ImageDataURL(url); isBase64 {
			source.Kind = openaiimages.EditsInline
		}
	case hasID && !o.Has("image_url"):
	default:
		return openaiimages.EditsSource{}, path + " must contain exactly one string field: image_url or file_id."
	}
	return source, ""
}

// ParseJSONOpenAIImagesEdit returns a model and request or a validation message.
func ParseJSONOpenAIImagesEdit(body protocol.HTTPRequestBody) (string, *openaiimages.EditsRequest, string) {
	model, rest, message := jsonRequest(body, editsPrefix)
	if message != "" {
		return "", nil, message
	}
	items, ok := rest.Array("images")
	if !ok {
		return "", nil, editsPrefix + "request body must include an images array."
	}
	result := &openaiimages.EditsRequest{Images: make([]openaiimages.EditsSource, 0, items.Len()), Parameters: rest}
	for i, v := range items.All() {
		source, message := editSource(v, fmt.Sprintf("%simages[%d]", editsPrefix, i))
		if message != "" {
			return "", nil, message
		}
		result.Images = append(result.Images, source)
	}
	if v, ok := rest.Get("mask"); ok {
		mask, message := editSource(v, editsPrefix+"mask")
		if message != "" {
			return "", nil, message
		}
		result.Mask = &mask
	}
	rest.Delete("images")
	rest.Delete("mask")
	return model, result, ""
}

// ParseMultipartOpenAIImagesEdit preserves image order and the final mask.
func ParseMultipartOpenAIImagesEdit(body protocol.HTTPRequestBody) (string, *openaiimages.EditsRequest, string) {
	if body.Kind != protocol.BodyMultipart {
		return "", nil, editsPrefix + "request body must be valid multipart/form-data."
	}
	var model string
	for _, part := range body.Parts {
		if part.Name == "model" {
			if part.File == nil {
				model = part.Value
			}
			break
		}
	}
	if model == "" {
		return "", nil, editsPrefix + "request body must include a model field."
	}
	result := &openaiimages.EditsRequest{Parameters: jsonx.NewObject()}
	for _, p := range body.Parts {
		switch p.Name {
		case "model":
			continue
		case "image", "image[]":
			if p.File == nil {
				return "", nil, editsPrefix + p.Name + " fields must be files."
			}
			result.Images = append(result.Images, openaiimages.EditsSource{Kind: openaiimages.EditsUpload, File: p.File})
		case "mask":
			if p.File == nil {
				return "", nil, editsPrefix + "mask field must be a file."
			}
			result.Mask = &openaiimages.EditsSource{Kind: openaiimages.EditsUpload, File: p.File}
		default:
			if p.File != nil {
				return "", nil, editsPrefix + p.Name + " field must be text."
			}
			if p.Name != "__proto__" {
				result.Parameters.Set(p.Name, p.Value)
			}
		}
	}
	return model, result, ""
}

func parseHTTPStage(op core.ProtocolOp) *pipeline.Step {
	return pipeline.MustStep(pipeline.StepDef{
		Name:         "gateway:" + op.Slug() + ":parse-http",
		Request:      pipeline.Edge{Needs: common.InboundHTTPRequest, Consumes: pipeline.Keys{common.InboundHTTPURL, common.InboundHTTPMethod, common.InboundHTTPBody}, Provides: pipeline.Spec{common.ModelID.Required(), core.Payload.Required()}},
		ShortCircuit: common.InboundHTTPResponse,
		Execute: func(_ context.Context, req pipeline.Record, s *pipeline.StepScope) (pipeline.Record, error) {
			var model, message string
			var payload any
			body := common.InboundHTTPBody.Get(req)
			if op == core.OpenAIImagesGenerations {
				model, payload, message = jsonRequest(body, "OpenAI Images Generations ")
			} else {
				ct, _, err := core.InboundHTTPHeaders.Get(req).Get("content-type")
				if err != nil {
					return pipeline.Record{}, err
				}
				switch {
				case protocol.IsJSONMediaType(ct):
					model, payload, message = ParseJSONOpenAIImagesEdit(body)
				case protocol.IsMultipartFormDataMediaType(ct):
					model, payload, message = ParseMultipartOpenAIImagesEdit(body)
				default:
					message = editsPrefix + "request body must use application/json or multipart/form-data."
				}
			}
			if message != "" {
				if d := pipeline.ServicesOf[*common.GatewayServices](s).Dump; d != nil {
					d.Error("gateway")
				}
				return common.JSONErrorHTTPResponse(400, protocol.OpenAIErrorBody(message, protocol.OpenAIInvalidRequestError, nil), nil), nil
			}
			next := req.Without(common.InboundHTTPURL, common.InboundHTTPMethod, common.InboundHTTPBody)
			return s.Next(next.With(common.ModelID.Of(model), core.Payload.Of(payload))).Wait()
		},
	})
}
