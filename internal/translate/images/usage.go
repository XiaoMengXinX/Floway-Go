package images

import (
	"math"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

func copyCount(out *jsonx.Object, key string, in *jsonx.Object, from string) {
	if n, ok := jsonx.ReadFinite(in.Field(from)); ok {
		out.Set(key, jsonx.Float(n))
	}
}

func fromOpenAIUsage(u *jsonx.Object) *jsonx.Object {
	out := jsonx.NewObject()
	copyCount(out, "inputTokens", u, "input_tokens")
	copyCount(out, "outputTokens", u, "output_tokens")
	copyCount(out, "totalTokens", u, "total_tokens")
	for _, prefix := range []string{"input", "output"} {
		details := object(u, prefix+"_tokens_details")
		copyCount(out, prefix+"TextTokens", details, "text_tokens")
		copyCount(out, prefix+"ImageTokens", details, "image_tokens")
	}
	return out
}

func toOpenAIUsage(u *jsonx.Object) *jsonx.Object {
	out := jsonx.NewObject()
	out.Set("input_tokens", u.Field("inputTokens"))
	out.Set("output_tokens", u.Field("outputTokens"))
	out.Set("total_tokens", u.Field("totalTokens"))
	for _, prefix := range []string{"input", "output"} {
		txt, hasText := u.Number(prefix + "TextTokens")
		image, hasImage := u.Number(prefix + "ImageTokens")
		if hasText || hasImage {
			out.Set(prefix+"_tokens_details", jsonx.NewObject(jsonx.M("text_tokens", txt), jsonx.M("image_tokens", image)))
		}
	}
	return out
}

func sumModalityTokens(details *jsonx.Array, modality string) (float64, error) {
	var total float64
	for _, item := range details.All() {
		obj, err := common.ReadableObject(item, "tokenCount")
		if err != nil {
			return 0, err
		}
		n, finite := jsonx.ReadFinite(obj.Field("tokenCount"))
		raw := obj.Field("modality")
		if raw == nil || raw == jsonx.Undefined {
			continue
		}
		name, ok := raw.(string)
		if !ok {
			return 0, jsonx.TypeErrorf("entry.modality?.toUpperCase is not a function")
		}
		if finite && upper(name) == modality {
			total += n
		}
	}
	return total, nil
}

func fromGeminiUsage(v jsonx.Value) (*jsonx.Object, error) {
	if v == jsonx.Undefined {
		return nil, nil
	}
	u, err := common.ReadableObject(v, "promptTokenCount")
	if err != nil {
		return nil, err
	}
	prompt, hasPrompt := jsonx.ReadFinite(u.Field("promptTokenCount"))
	tool, hasTool := jsonx.ReadFinite(u.Field("toolUsePromptTokenCount"))
	candidates, hasCandidates := jsonx.ReadFinite(u.Field("candidatesTokenCount"))
	thoughts, hasThoughts := jsonx.ReadFinite(u.Field("thoughtsTokenCount"))
	total, hasTotal := jsonx.ReadFinite(u.Field("totalTokenCount"))
	input, output := prompt+tool, candidates+thoughts
	out := jsonx.NewObject()
	if hasPrompt || hasTool {
		out.Set("inputTokens", jsonx.Float(input))
	}
	if hasCandidates || hasThoughts {
		out.Set("outputTokens", jsonx.Float(output))
	}
	if !hasTotal {
		if out.Len() == 0 {
			return nil, nil
		}
		total = input + output
	}
	out.Set("totalTokens", jsonx.Float(total))
	addDetails := func(prefix, key string, count, limit float64) error {
		details := array(u, key)
		if details.Len() == 0 {
			return nil
		}
		image, err := sumModalityTokens(details, "IMAGE")
		if err != nil {
			return err
		}
		if !out.Has(prefix + "Tokens") {
			return nil
		}
		image = math.Min(limit, image)
		out.Set(prefix+"TextTokens", jsonx.Float(count-image))
		out.Set(prefix+"ImageTokens", jsonx.Float(image))
		return nil
	}
	if err := addDetails("input", "promptTokensDetails", input, input); err != nil {
		return nil, err
	}
	if err := addDetails("output", "candidatesTokensDetails", output, candidates); err != nil {
		return nil, err
	}
	return out, nil
}

func modalityDetails(u *jsonx.Object, prefix string) *jsonx.Array {
	list := jsonx.NewArray()
	for _, kind := range []string{"Text", "Image"} {
		if n, ok := u.Number(prefix + kind + "Tokens"); ok && n.Float64() > 0 {
			list.Append(jsonx.NewObject(jsonx.M("modality", upper(kind)), jsonx.M("tokenCount", n)))
		}
	}
	return list
}

func toGeminiUsage(u *jsonx.Object) *jsonx.Object {
	out := jsonx.NewObject()
	out.Set("promptTokenCount", u.Field("inputTokens"))
	out.Set("candidatesTokenCount", u.Field("outputTokens"))
	out.Set("totalTokenCount", u.Field("totalTokens"))
	if details := modalityDetails(u, "input"); details.Len() > 0 {
		out.Set("promptTokensDetails", details)
	}
	if details := modalityDetails(u, "output"); details.Len() > 0 {
		out.Set("candidatesTokensDetails", details)
	}
	return out
}
