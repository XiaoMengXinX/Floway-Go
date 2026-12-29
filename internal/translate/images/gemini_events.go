package images

import (
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	gemini "github.com/XiaoMengXinX/Floway-Go/internal/protocols/geminigeneratecontent"
	generate "github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols/geminigeneratecontent"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

func refusal(reason string) bool {
	switch reason {
	case "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII", "IMAGE_SAFETY", "IMAGE_PROHIBITED_CONTENT", "IMAGE_RECITATION":
		return true
	}
	return false
}

func missingImage(block string, reasons, segments []string) *jsonx.Object {
	var details []string
	policy := block != ""
	if policy {
		details = append(details, "blockReason="+block)
	}
	if len(reasons) != 0 {
		details = append(details, "finishReason="+strings.Join(reasons, ","))
		for _, reason := range reasons {
			policy = policy || refusal(reason)
		}
	}
	if len(segments) != 0 {
		snippet := jsonx.Slice(strings.Join(segments, " "), 0, 200)
		details = append(details, "text="+jsonx.Quote(snippet))
	}
	suffix := ""
	if len(details) != 0 {
		suffix = " (" + strings.Join(details, "; ") + ")"
	}
	if policy {
		return failure(400, "Gemini upstream refused image generation due to content policy"+suffix+".", "invalid_request_error", "content_policy_violation")
	}
	return failure(502, "Gemini upstream did not return an image"+suffix+".", "server_error", "bad_gateway")
}

func geminiImages(result *jsonx.Object) ([]*jsonx.Object, *jsonx.Object, error) {
	var images []*jsonx.Object
	var reasons, segments []string
	for _, v := range array(result, "candidates").All() {
		candidate, _ := v.(*jsonx.Object)
		if reason := text(candidate, "finishReason"); reason != "" {
			reasons = append(reasons, reason)
		}
		for _, value := range array(object(candidate, "content"), "parts").All() {
			part, _ := value.(*jsonx.Object)
			if part.Field("thought") == true {
				continue
			}
			if raw := part.Field("inlineData"); raw != jsonx.Undefined {
				inline, mime, err := gemini.ReadInlineData(raw)
				if err != nil {
					return nil, nil, err
				}
				if data := text(inline, "data"); data != "" && mime.Type == "image" {
					images = append(images, imageValue(mime.Essence, data))
				}
			} else if s := jsonx.Trim(text(part, "text")); s != "" {
				segments = append(segments, s)
			}
		}
	}
	if len(images) == 0 {
		return nil, missingImage(text(object(result, "promptFeedback"), "blockReason"), reasons, segments), nil
	}
	return images, nil, nil
}

func ReadGeminiEvents(frames Frames) Records {
	return func(yield func(*jsonx.Object, error) bool) {
		acc := gemini.NewEventAccumulator()
		for frame, err := range frames {
			if err != nil {
				yield(nil, err)
				return
			}
			if frame.Done {
				break
			}
			if gemini.IsErrorEvent(frame.Event) {
				item := record("error", generate.ErrorFromEvent(frame.Event))
				status := common.GoogleRPCHTTPStatusCode(object(frame.Event, "error").Field("code"))
				item.Set("status", jsonx.Int(int64(status)))
				yield(item, nil)
				return
			}
			if err := acc.Accept(frame.Event); err != nil {
				yield(nil, err)
				return
			}
		}
		result := acc.Result()
		images, failure, err := geminiImages(result)
		if err != nil || failure != nil {
			yield(failure, err)
			return
		}
		for _, image := range images {
			if !yield(record("image", image), nil) {
				return
			}
		}
		usage, err := fromGeminiUsage(result.Field("usageMetadata"))
		if err != nil {
			yield(nil, err)
			return
		}
		if usage != nil {
			yield(record("usage", usage), nil)
		}
	}
}

func geminiEventError(item *jsonx.Object) *jsonx.Object {
	payload := object(item, "error")
	status := item.Field("status")
	if n, ok := jsonx.ReadSafeInteger(status); ok {
		return generate.ErrorFromIR(payload, int(n))
	}
	rpc := generate.ErrorFromIR(payload)
	// The HTTP helper takes an int, but stream records can carry any number.
	if jsonx.IsNumber(status) && !shared.IsContextExceededError(payload) {
		rpc.Set("code", status)
		rpc.Set("status", "UNKNOWN")
	}
	return rpc
}

func WriteGeminiEvents(records Records, modelVersion string) Frames {
	return func(yield func(Frame, error) bool) {
		var images []*jsonx.Object
		var usage *jsonx.Object
		for item, err := range records {
			if err != nil {
				yield(Frame{}, err)
				return
			}
			switch item.Field("type") {
			case "image":
				images = append(images, object(item, "image"))
			case "usage":
				usage = object(item, "usage")
			case "error":
				finalEvent(yield, jsonx.NewObject(jsonx.M("error", geminiEventError(item))))
				return
			}
		}
		if len(images) == 0 {
			payload := jsonx.NewObject(jsonx.M("message", "Image upstream response did not contain inline image data."), jsonx.M("type", "server_error"))
			finalEvent(yield, WriteGeminiError(payload, 502).Body)
			return
		}
		candidates := jsonx.NewArray()
		for _, image := range images {
			parts := jsonx.NewArray(inlinePart(text(image, "mimeType"), image.Field("b64Json")))
			content := jsonx.NewObject(jsonx.M("role", "model"), jsonx.M("parts", parts))
			candidates.Append(jsonx.NewObject(jsonx.M("index", jsonx.Int(int64(candidates.Len()))), jsonx.M("content", content), jsonx.M("finishReason", "STOP")))
		}
		event := jsonx.NewObject(jsonx.M("modelVersion", modelVersion), jsonx.M("candidates", candidates))
		if usage != nil {
			if counts := toGeminiUsage(usage); counts.Len() != 0 {
				event.Set("usageMetadata", counts)
			}
		}
		finalEvent(yield, event)
	}
}
