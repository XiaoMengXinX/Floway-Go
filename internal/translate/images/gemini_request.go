package images

import (
	"strconv"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	gemini "github.com/XiaoMengXinX/Floway-Go/internal/protocols/geminigeneratecontent"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func hasTools(v jsonx.Value) (bool, error) {
	switch x := v.(type) {
	case *jsonx.Array:
		return x.Len() > 0, nil
	case string:
		return x != "", nil
	case *jsonx.Object:
		length := x.Field("length")
		if _, err := common.ToString(length); err != nil {
			return false, err
		}
		return zodx.ToNumber(length) > 0, nil
	}
	return false, nil
}

func readPart(v jsonx.Value, param string) (*jsonx.Object, gemini.PartKind, error) {
	part, err := common.ReadableObject(v, "text")
	if err != nil {
		return nil, "", inputError(param, "%s", err)
	}
	if part == nil {
		part = jsonx.NewObject()
		var length int
		switch x := v.(type) {
		case string:
			length = jsonx.UTF16Len(x)
		case *jsonx.Array:
			length = x.Len()
		case jsonx.Number:
			if x.IsRaw() {
				part.Set("rawJSON", x.String())
			}
		}
		for i := range length {
			part.Set(strconv.Itoa(i), nil)
		}
	}
	kind, err := gemini.KindOfPart(part)
	if err != nil {
		return nil, "", inputError(param, "%s", err)
	}
	return part, kind, nil
}

func (p *ParsedGeminiRequest) readParts(content *jsonx.Object, system bool) error {
	param := "contents"
	if system {
		param = "systemInstruction"
	}
	return gemini.EachItem(content.Field("parts"), func(v jsonx.Value) error {
		part, kind, err := readPart(v, param)
		if err != nil {
			return err
		}
		if kind == gemini.PartSignatureOnly || part.Field("thought") == true {
			return nil
		}
		if kind == gemini.PartText {
			if system || content.Field("role") != "model" {
				p.PromptSegments = append(p.PromptSegments, part.Field("text"))
			}
			return nil
		}
		if system {
			return inputError(param, "Image generation targets do not support '%s' parts in systemInstruction.", kind)
		}
		if kind != gemini.PartInlineData {
			return inputError(param, "Image generation targets do not support '%s' parts.", kind)
		}
		inline, mime, err := gemini.ReadInlineData(part.Field("inlineData"))
		if err != nil {
			return err
		}
		if mime.Type != "image" {
			raw, err := common.ToString(inline.Field("mimeType"))
			if err != nil {
				return err
			}
			return inputError(param, "Unsupported non-image inlineData MIME type '%s' for image generation.", raw)
		}
		p.InputImages = append(p.InputImages, InlineImage{MIMEType: mime.Essence, Data: inline.Field("data")})
		return nil
	})
}

func ReadGeminiRequest(payload jsonx.Value) (*ParsedGeminiRequest, error) {
	body, err := common.ReadableObject(payload, "tools")
	if err != nil {
		return nil, err
	}
	tools, err := hasTools(body.Field("tools"))
	if err != nil {
		return nil, err
	}
	if tools {
		return nil, inputError("tools", "Image generation targets do not support Gemini tools.")
	}
	req, err := readConfig(object(body, "generationConfig"))
	if err != nil {
		return nil, err
	}
	result := &ParsedGeminiRequest{Request: req}
	if err := result.readParts(object(body, "systemInstruction"), true); err != nil {
		return nil, err
	}
	err = gemini.EachItem(body.Field("contents"), func(v jsonx.Value) error {
		content, err := common.ReadableObject(v, "role")
		if err != nil {
			return err
		}
		return result.readParts(content, false)
	})
	if err != nil {
		return nil, err
	}
	if len(result.InputImages) != 0 {
		result.Request.Operation = "edit"
	}
	return result, nil
}

func CheckGeminiRequest(r Request) error {
	switch {
	case r.HasMask:
		return inputError("mask", "Gemini image targets do not support image edit masks.")
	case r.N > 1:
		return inputError("n", "Gemini image targets support n = 1 only; received n = %d.", r.N)
	case r.ResponseFormat == "url":
		return inputError("response_format", "Gemini image targets do not support response_format 'url'; use 'b64_json'.")
	}
	return nil
}

func inlinePart(mime string, data jsonx.Value) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("inlineData", jsonx.NewObject(jsonx.M("mimeType", mime), jsonx.M("data", data))))
}

func WriteGeminiPayload(r Request, prompt string, images []InlineImage) (*jsonx.Object, error) {
	if err := CheckGeminiRequest(r); err != nil {
		return nil, err
	}
	prompt = jsonx.Trim(prompt)
	if prompt == "" {
		return nil, inputError("prompt", "prompt must be a non-empty string.")
	}
	if r.Operation == "edit" && len(images) == 0 {
		return nil, inputError("image", "Image edits require at least one input image.")
	}
	parts := jsonx.NewArray()
	for _, image := range images {
		parts.Append(inlinePart(image.MIMEType, image.Data))
	}
	parts.Append(jsonx.NewObject(jsonx.M("text", prompt)))
	contents := jsonx.NewArray(jsonx.NewObject(jsonx.M("role", "user"), jsonx.M("parts", parts)))
	return jsonx.NewObject(jsonx.M("contents", contents), jsonx.M("generationConfig", writeConfig(r))), nil
}
