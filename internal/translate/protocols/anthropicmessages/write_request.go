package anthropicmessages

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/anthropicmessages"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

func writePayload(request ir.Header, turns []ir.Turn, options composition.Options) (*jsonx.Object, error) {
	var messages, translated, system []*jsonx.Object
	for _, segment := range composition.SegmentTurns(turns) {
		if segment.Restored != nil {
			message, err := shared.RequireJSONObject(segment.Restored.Turn)
			if err != nil {
				return nil, err
			}
			messages = append(messages, message)
			continue
		}
		written, err := writeConversation(segment.Turns, segment.Leading)
		if err != nil {
			return nil, err
		}
		messages = append(messages, written.messages...)
		translated = append(translated, written.messages...)
		system = append(system, written.system...)
	}
	payload, tools, err := writeHeader(request, options)
	if err != nil {
		return nil, err
	}
	addSystemCacheBreakpoint(system)
	addToolCacheBreakpoint(tools)
	// Restored messages have to stay as the upstream has produced them.
	if err := addMessageCacheBreakpoint(translated); err != nil {
		return nil, err
	}
	payload.Set("messages", arrayOf(messages))
	if len(system) > 0 {
		payload.Set("system", arrayOf(system))
	}
	return payload, nil
}

func arrayOf(objects []*jsonx.Object) *jsonx.Array {
	array := jsonx.NewArray()
	for _, object := range objects {
		array.Append(object)
	}
	return array
}

// writeHeader returns everything but the conversation. The tools are those in
// the payload.
func writeHeader(request ir.Header, options composition.Options) (payload *jsonx.Object, tools []*jsonx.Object, err error) {
	if request.ToolChoiceNull {
		return nil, nil, jsonx.TypeErrorf("Cannot read properties of null (reading 'type')")
	}
	toolChoice, err := writeToolChoice(applicableToolChoice(request.ToolChoice, request.Tools), request.Tools)
	if err != nil {
		return nil, nil, err
	}
	if parallel, _ := request.Settings.Get("parallel_tool_calls"); parallel != nil && len(request.Tools) > 0 {
		if toolChoice == nil {
			toolChoice = jsonx.NewObject(jsonx.M("type", "auto"))
		}
		if toolChoice.Field("type") != "none" {
			toolChoice.Set("disable_parallel_tool_use", !jsvalue.Truthy(parallel))
		}
	}
	payload, err = writeSettings(request.Settings)
	if err != nil {
		return nil, nil, err
	}
	if !payload.Has("max_tokens") {
		fallbackMaxTokens := options.FallbackMaxOutputTokens
		if !options.FallbackMaxOutputTokensSet || fallbackMaxTokens == nil || fallbackMaxTokens == jsonx.Undefined {
			fallbackMaxTokens = jsonx.Int(wire.FallbackMaxTokens)
		}
		payload.Set("max_tokens", fallbackMaxTokens)
	}
	if err := ir.RequireStreaming(request.Settings); err != nil {
		return nil, nil, err
	}
	payload.Set("stream", true)
	for _, tool := range request.Tools {
		written, err := writeTool(tool)
		if err != nil {
			return nil, nil, err
		}
		tools = append(tools, written)
	}
	if len(tools) > 0 {
		payload.Set("tools", arrayOf(tools))
	}
	if toolChoice != nil {
		payload.Set("tool_choice", toolChoice)
	}
	return payload, tools, nil
}

// present returns the member key, or Undefined if it is null.
func present(object *jsonx.Object, key string) jsonx.Value {
	if value := object.Field(key); value != nil {
		return value
	}
	return jsonx.Undefined
}

func writeSettings(settings *jsonx.Object) (*jsonx.Object, error) {
	maxTokens := present(settings, "max_output_tokens")
	if maxTokens == jsonx.Undefined {
		maxTokens = present(settings, "max_visible_output_tokens")
	}
	written := jsonx.NewObject(
		jsonx.M("max_tokens", maxTokens),
		jsonx.M("temperature", present(settings, "temperature")),
		jsonx.M("top_p", present(settings, "top_p")),
		jsonx.M("top_k", settings.Field("top_k")),
	)
	if value := settings.Field("stop"); value != jsonx.Undefined {
		stop, err := shared.CopyStop(value, "settings.stop")
		if err != nil {
			return nil, err
		}
		written.Set("stop_sequences", stop)
	}
	if thinking := writeThinking(settings); thinking != nil {
		written.Set("thinking", thinking)
	}
	outputConfig := jsonx.NewObject()
	if effort, ok := settings.Get("reasoning_effort"); ok && effort != "none" {
		outputConfig.Set("effort", effort)
	}
	format, _ := settings.Object("output_format")
	if schema, ok := format.Get("schema"); ok && format.Field("type") == "json_schema" {
		outputConfig.Set("format", jsonx.NewObject(jsonx.M("type", "json_schema"), jsonx.M("schema", schema)))
	}
	if outputConfig.Len() > 0 {
		written.Set("output_config", outputConfig)
	}
	tier := present(settings, "service_tier")
	if name, _ := tier.(string); common.IsFastServiceTier(name) {
		written.Set("speed", "fast")
	} else {
		written.Set("service_tier", tier)
	}
	return written, nil
}

func writeThinking(settings *jsonx.Object) *jsonx.Object {
	budget := settings.Field("reasoning_budget")
	hasBudget := budget != jsonx.Undefined
	dynamic, _ := settings.Bool("reasoning_budget_dynamic")
	tokens, isNumber := budget.(jsonx.Number)
	switch {
	case dynamic:
		return jsonx.NewObject(jsonx.M("type", "adaptive"))
	case isNumber && tokens.Float64() == 0, !hasBudget && settings.Field("reasoning_effort") == "none":
		return jsonx.NewObject(jsonx.M("type", "disabled"))
	case hasBudget:
		return jsonx.NewObject(jsonx.M("type", "enabled"), jsonx.M("budget_tokens", budget))
	}
	return nil
}

func writeTool(tool *jsonx.Object) (*jsonx.Object, error) {
	written := jsonx.NewObject(
		jsonx.M("type", "custom"), jsonx.M("name", tool.Field("name")), jsonx.M("description", tool.Field("description")),
	)
	if tool.Field("type") == "custom" {
		format, _ := tool.Object("format")
		schema, err := shared.CustomToolInputSchema(format)
		if err != nil {
			return nil, err
		}
		written.Set("input_schema", schema)
		return written, nil
	}
	schema, _ := tool.Get("parameters")
	if schema == nil {
		schema = jsonx.NewObject(jsonx.M("type", "object"), jsonx.M("properties", jsonx.NewObject()))
	}
	parameters, _ := schema.(*jsonx.Object)
	if parameters.Field("type") != "object" {
		return nil, shared.NewInputError("Anthropic Messages function tools require an object input schema.")
	}
	written.Set("input_schema", schema)
	written.Set("strict", tool.Field("strict"))
	return written, nil
}

// applicableToolChoice returns what remains of an IR tool choice if there are no
// tools.
func applicableToolChoice(choice jsonx.Value, tools []*jsonx.Object) jsonx.Value {
	object, _ := choice.(*jsonx.Object)
	switch {
	case len(tools) > 0, choice == "auto", choice == "none", choice == "required":
		return choice
	case object.Field("type") == "allowed_tools" && object.Field("mode") == "auto":
		return "none"
	}
	return nil
}

func writeToolChoice(choice jsonx.Value, tools []*jsonx.Object) (*jsonx.Object, error) {
	choiceOf := func(kind string) *jsonx.Object { return jsonx.NewObject(jsonx.M("type", kind)) }
	choiceOfTool := func(selector *jsonx.Object) *jsonx.Object {
		return jsonx.NewObject(jsonx.M("type", "tool"), jsonx.M("name", selector.Field("name")))
	}
	switch choice {
	case nil:
		return nil, nil
	case "auto", "none":
		return choiceOf(choice.(string)), nil
	case "required":
		return choiceOf("any"), nil
	}
	selector, _ := choice.(*jsonx.Object)
	if selector.Field("type") != "allowed_tools" {
		return choiceOfTool(selector), nil
	}
	mode, _ := selector.String("mode")
	allowed, ok := selector.Array("tools")
	if !ok {
		if _, err := common.ReadableObject(selector.Field("tools"), "length"); err != nil {
			return nil, err
		}
		return nil, jsonx.TypeErrorf("choice.tools.map is not a function")
	}
	switch {
	case mode == "required" && allowed.Len() == 1:
		tool, err := common.ReadableObject(allowed.At(0), "name")
		if err != nil {
			return nil, err
		}
		return choiceOfTool(tool), nil
	case mode == "auto" && allowed.Len() == 0:
		return choiceOf("none"), nil
	}
	covered, err := coversTools(allowed, tools)
	if err != nil {
		return nil, err
	}
	switch {
	case !covered:
		return nil, shared.NewInputError("Anthropic Messages cannot express an allowed_tools " + mode +
			" subset of " + jsonx.Int(int64(allowed.Len())).String() + " tools.")
	case mode == "required":
		return choiceOf("any"), nil
	}
	return choiceOf("auto"), nil
}

func coversTools(selectors *jsonx.Array, tools []*jsonx.Object) (bool, error) {
	key := func(tool *jsonx.Object) string {
		return common.StringOf(tool.Field("type")) + ":" + common.StringOf(tool.Field("name"))
	}
	selected := map[string]bool{}
	for _, item := range selectors.All() {
		selector, err := common.ReadableObject(item, "type")
		if err != nil {
			return false, err
		}
		selected[key(selector)] = true
	}
	for _, tool := range tools {
		if !selected[key(tool)] {
			return false, nil
		}
	}
	return true, nil
}
