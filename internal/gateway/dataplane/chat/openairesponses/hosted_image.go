package openairesponses

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

const (
	imageShimToolName = "image_generation"
	defaultImageModel = "gpt-image-2"
	imageIterationCap = 10
)

var (
	allowedSizes             = []string{"1024x1024", "1024x1536", "1536x1024", "auto"}
	allowedQualities         = []string{"low", "medium", "high", "auto"}
	allowedBackgrounds       = []string{"transparent", "opaque", "auto"}
	allowedOutputFormats     = []string{"png", "jpeg"}
	allowedModerations       = []string{"auto", "low"}
	allowedActions           = []string{"generate", "edit", "auto"}
	allowedInputFidelity     = []string{"high", "low"}
	knownToolFields          = []string{"type", "model", "size", "quality", "background", "output_format", "output_compression", "moderation", "partial_images", "input_fidelity", "input_image_mask", "action"}
	retryableImageErrorCodes = []string{"EngineOverloaded", "server_error", "image_generation_server_error", "image_generation_failed"}
)

func isHostedImageGenerationTool(tool *j.Object) bool { return hType(tool) == imageShimToolName }
func recognizeImageGenerationTool(tool *j.Object) *j.Object {
	if isHostedImageGenerationTool(tool) {
		return tool
	}
	return nil
}
func buildImageGenerationFunctionTool(_ *j.Object, name string) *j.Object {
	return with(imageGenerationSchema, "name", name)
}
func synthesizeImageGenerationCallID() string {
	return wire.GenerateItemID(wire.ImageGenerationCallItem)
}
func nonEmptyImageText(v any) bool   { return j.IsText(v) && j.IsTextNonEmpty(v) }
func canonicalJSONText(v any) string { return protocol.JSONText(v) }
func invalidValue(param string, value any, allowed []string) *j.Object {
	return hostedProblem("Invalid value: "+canonicalJSONText(value)+". Supported values are: '"+strings.Join(allowed, "', '")+"'.", param, "invalid_value")
}
func integerInRange(value any, param string, min, max int64) (int64, *j.Object) {
	n, ok := j.ReadSafeInteger(value)
	switch {
	case nullish(value):
		return 0, nil
	case !ok:
		return 0, hostedProblem(fmt.Sprintf("Invalid value: %s. Expected an integer in [%d, %d].", canonicalJSONText(value), min, max), param, "invalid_value")
	case n < min:
		return 0, hostedProblem(fmt.Sprintf("Invalid value: %d. Expected an integer >= %d.", n, min), param, "integer_below_min_value")
	case n > max:
		return 0, hostedProblem(fmt.Sprintf("Invalid value: %d. Expected an integer <= %d.", n, max), param, "integer_above_max_value")
	}
	return n, nil
}

type imageConfig struct {
	model, action string
	params        *j.Object
	mask          *imageSource
}

func validateHostedImageGenerationEntry(tool *j.Object, path string) (*imageConfig, *j.Object, error) {
	for key, value := range tool.All() {
		if value != j.Undefined && !slices.Contains(knownToolFields, key) {
			param := path + "." + key
			return nil, hostedProblem("Unknown parameter: '"+param+"'.", param, "unknown_parameter"), nil
		}
	}
	config := &imageConfig{model: defaultImageModel, action: "auto", params: j.NewObject()}
	if value := tool.Field("model"); !nullish(value) {
		config.model = str(tool, "model")
		if config.model == "" {
			return nil, hostedProblem("Invalid value: "+canonicalJSONText(value)+". Expected a non-empty model id.", path+".model", "invalid_value"), nil
		}
	}
	for _, field := range []struct {
		key     string
		allowed []string
	}{
		{"size", allowedSizes}, {"quality", allowedQualities}, {"background", allowedBackgrounds}, {"output_format", allowedOutputFormats}, {"moderation", allowedModerations}, {"action", allowedActions}, {"input_fidelity", allowedInputFidelity},
	} {
		value := tool.Field(field.key)
		if nullish(value) {
			continue
		}
		if !slices.Contains(field.allowed, str(tool, field.key)) {
			return nil, invalidValue(path+"."+field.key, value, field.allowed), nil
		}
		if field.key == "action" {
			config.action = value.(string)
		} else {
			config.params.Set(field.key, value)
		}
	}
	for _, field := range []struct {
		key string
		max int64
	}{{"output_compression", 100}, {"partial_images", 3}} {
		value := tool.Field(field.key)
		n, problem := integerInRange(value, path+"."+field.key, 0, field.max)
		if problem != nil {
			return nil, problem, nil
		}
		if !nullish(value) {
			config.params.Set(field.key, j.Int(n))
		}
	}
	raw := tool.Field("input_image_mask")
	if nullish(raw) {
		return config, nil, nil
	}
	mask := hObj(raw)
	param := path + ".input_image_mask"
	var fileProblem *j.Object
	if str(mask, "file_id") != "" {
		fileProblem = hostedProblem("Floway cannot resolve input_image_mask.file_id; remove file_id and provide image_url alone.", param+".file_id", "unsupported_image_source")
	}
	url := mask.Field("image_url")
	if !nonEmptyImageText(url) {
		if fileProblem != nil {
			return nil, fileProblem, nil
		}
		return nil, invalidValue(param, raw, []string{"{ image_url }"}), nil
	}
	if lazy, ok := url.(j.LazyText); ok {
		var unspill bool
		config.mask, unspill = inspectLazyInlineImage(lazy, "image/png")
		if unspill {
			return nil, nil, errors.New("Unspilled LazyText required in image_generation input_image_mask.image_url")
		}
	} else if remoteURL(url.(string)) {
		config.mask = &imageSource{wireURL: url.(string), param: param + ".image_url", after: fileProblem}
		return config, nil, nil
	} else {
		config.mask = decodeInlineImage(url.(string), "image/png", nil)
	}
	if config.mask == nil {
		return nil, hostedProblem("image_generation input_image_mask.image_url must contain valid base64 image data.", param+".image_url", "invalid_value"), nil
	}
	return config, fileProblem, nil
}
func prepareImageGenerationConfig(entries []wire.ToolEntry) (*imageConfig, *j.Object, error) {
	var config *imageConfig
	for _, entry := range entries {
		tool := recognizeImageGenerationTool(hObj(entry.Tool))
		if tool == nil {
			continue
		}
		var problem *j.Object
		var err error
		config, problem, err = validateHostedImageGenerationEntry(tool, entry.Path)
		if err != nil || problem != nil {
			return nil, problem, err
		}
	}
	if config == nil {
		return nil, hostedProblem("No image_generation tool present.", "tools", "unknown_parameter"), nil
	}
	return config, nil, nil
}
func imageGenerationHostedTool(ctx context.Context, r *hostedRequest, entries []wire.ToolEntry) (*hostedTool, *j.Object, error) {
	declared := slices.ContainsFunc(entries, func(entry wire.ToolEntry) bool { return isHostedImageGenerationTool(hObj(entry.Tool)) })
	if !declared && !hasHostedHistory(r.payload, "image_generation_call") {
		return nil, nil, nil
	}
	tool := &hostedTool{base: imageShimToolName, itemType: "image_generation_call", matches: isHostedImageGenerationTool, recognize: recognizeImageGenerationTool, build: buildImageGenerationFunctionTool, expand: expandImageGenerationCall}
	payload, err := unspillImageFields(ctx, r.payload, r.services.FileStore, declared)
	if err != nil {
		return nil, nil, err
	}
	if payload != r.payload {
		r.payload = payload
		entries, err = wire.CollectToolEntries(payload)
		if err != nil {
			return nil, nil, err
		}
	}
	if !declared {
		return tool, nil, nil
	}
	config, problem, err := prepareImageGenerationConfig(entries)
	if err != nil || problem != nil {
		return nil, problem, err
	}
	inspector := createImageSourceInspector()
	inspection, err := inspector.inspectImageSourcesWithCache(arr(payload, "input"))
	if err != nil {
		return nil, nil, err
	}
	if _, _, problem = resolveImageOperation(config, inspection); problem != nil {
		return nil, problem, nil
	}
	remote := createRemoteImageMaterializer(r.services)
	for _, source := range inspection.sources {
		if problem, err := remote.materialize(ctx, source, false); err != nil || problem != nil {
			return nil, problem, err
		}
	}
	if problem, err := remote.materialize(ctx, config.mask, true); err != nil || problem != nil {
		return nil, problem, err
	}
	config.mask, err = remote.cached(config.mask)
	if err != nil {
		return nil, nil, err
	}
	count := 0
	tool.dispatch = func(round *hostedRound, args *j.Object) (*hostedSlot, error) {
		prompt := str(args, "prompt")
		inspection, err := inspector.inspectImageSourcesWithCache(arr(round.payload, "input"))
		if err != nil {
			return nil, err
		}
		action, sources, issue := resolveImageOperation(config, inspection)
		if issue != nil {
			return nil, errors.New(imageSourceInvariant + str(issue, "message"))
		}
		for i, source := range sources {
			sources[i], err = remote.cached(source)
			if err != nil {
				return nil, err
			}
		}
		slot := &hostedSlot{id: synthesizeImageGenerationCallID(), kind: "image_generation_call", activity: "generating"}
		if count >= imageIterationCap {
			slot.run = func(func(*j.Object)) hostedOutcome {
				return imageTerminal(prompt, action, imageFailure("Image generation budget (10 attempts) reached for this response. Summarize and finish without another image.", "tool_call_budget_exhausted", "image_generation_error"))
			}
		} else {
			count++
			slot.run = func(emit func(*j.Object)) hostedOutcome {
				return runImageSubRequestWithRetries(round, config, prompt, action, sources, emit)
			}
		}
		return slot, nil
	}
	return tool, nil, nil
}
func isRetryableImageError(code any, kind string) bool {
	text, _ := code.(string)
	return slices.Contains(retryableImageErrorCodes, text) || slices.Contains(retryableImageErrorCodes, kind)
}
func imageReplayInputs(item *j.Object) *j.Object {
	out := j.NewObject()
	for _, key := range []string{"action", "revised_prompt", "size", "quality", "output_format", "background"} {
		out.Define(key, item.Field(key))
	}
	return out
}
func idLengthPositive(v any) (bool, error) {
	length, err := jsProperty(v, "length")
	if err != nil {
		return false, err
	}
	if _, err := protocol.ToString(length); err != nil {
		return false, err
	}
	return zodx.ToNumber(length) > 0, nil
}
func expandImageGenerationCall(item, replay *j.Object) (historyCall, error) {
	if replay != nil && obj(replay, "data") == nil {
		return historyCall{}, j.TypeErrorf("Invalid image generation replay data")
	}
	id := any(item.Field("id"))
	if id == j.Undefined {
		id = synthesizeImageGenerationCallID()
	} else {
		keep, err := idLengthPositive(id)
		if err != nil {
			return historyCall{}, err
		}
		if !keep {
			id = synthesizeImageGenerationCallID()
		}
	}
	var call historyCall
	if item.Field("status") == "failed" {
		detail := obj(item, "error")
		kind := detail.Field("type")
		if nullish(kind) {
			kind = "image_generation_error"
		}
		code := detail.Field("code")
		if code == j.Undefined {
			code = "server_error"
		}
		message := detail.Field("message")
		if nullish(message) {
			message = "Image generation failed."
		}
		failure := j.NewObject(j.M("type", kind), j.M("code", code), j.M("message", message), j.M("retryable", isRetryableImageError(detail.Field("code"), str(detail, "type"))))
		call.output = protocol.JSONText(j.NewObject(j.M("ok", false), j.M("error", failure)))
	} else {
		call.output = protocol.JSONText(j.NewObject(j.M("ok", true), j.M("status", "completed"), j.M("id", id)))
		if result := item.Field("result"); nonEmptyImageText(result) {
			_, hasPrefix, err := j.MatchInlineDataURLPrefix(result)
			if err != nil {
				return historyCall{}, err
			}
			if !hasPrefix {
				result = j.ConcatText("data:"+outputFormatMIME(str(item, "output_format"))+";base64,", result)
			}
			text := j.NewObject(j.M("type", "input_text"), j.M("text", "Generated image:"))
			image := j.NewObject(j.M("type", "input_image"), j.M("image_url", result), j.M("detail", "auto"))
			call.feedback = j.NewObject(j.M("type", "message"), j.M("role", "user"), j.M("content", j.NewArray(text, image)))
		}
	}
	if replay != nil && j.Equal(replay.Field("data"), imageReplayInputs(item)) {
		call.replay = true
	} else {
		prompt := any("")
		if text, ok := item.String("revised_prompt"); ok {
			prompt = text
		}
		idText, err := protocol.ToString(id)
		if err != nil {
			return historyCall{}, err
		}
		call.callID = "cc_from_" + idText
		call.arguments = protocol.JSONText(j.NewObject(j.M("prompt", prompt)))
	}
	return call, nil
}
