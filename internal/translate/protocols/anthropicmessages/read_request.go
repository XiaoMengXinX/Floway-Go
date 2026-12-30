package anthropicmessages

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

func readSettings(payload *jsonx.Object) (*jsonx.Object, error) {
	metadata, err := readMetadata(payload.Field("metadata"))
	if err != nil {
		return nil, err
	}
	settings := jsonx.NewObject(
		jsonx.M("stream", payload.Field("stream") == true),
		jsonx.M("temperature", present(payload, "temperature")),
		jsonx.M("top_p", present(payload, "top_p")),
		jsonx.M("top_k", present(payload, "top_k")),
	)
	if value := present(payload, "stop_sequences"); value != jsonx.Undefined {
		stop, err := shared.CopyStop(value, "payload.stop_sequences")
		if err != nil {
			return nil, err
		}
		settings.Set("stop", stop)
	}
	settings.Set("max_output_tokens", present(payload, "max_tokens"))
	config, _ := payload.Object("output_config")
	format, _ := config.Object("format")
	if format.Field("type") == "json_schema" {
		settings.Set("output_format", jsonx.NewObject(
			jsonx.M("type", "json_schema"), jsonx.M("name", "messages_response"),
			jsonx.M("schema", format.Field("schema")), jsonx.M("strict", true),
		))
	}
	settings.Set("service_tier", readServiceTier(payload))
	settings.Set("metadata", metadata)
	if value := payload.Field("tool_choice"); value != jsonx.Undefined {
		switch value.(type) {
		case nil, string, bool, jsonx.Number:
			if !jsonx.IsRawNumber(value) {
				return nil, jsonx.TypeErrorf("Cannot use 'in' operator to search for 'disable_parallel_tool_use' in %s", common.StringOf(value))
			}
		}
	}
	choice, _ := payload.Object("tool_choice")
	if disabled := present(choice, "disable_parallel_tool_use"); disabled != jsonx.Undefined {
		settings.Set("parallel_tool_calls", !jsvalue.Truthy(disabled))
	}
	thinking, _ := payload.Object("thinking")
	settings.Set("reasoning_effort", readReasoningEffort(config, thinking))
	switch thinking.Field("type") {
	case "enabled":
		settings.Set("reasoning_budget", thinking.Field("budget_tokens"))
	case "adaptive":
		settings.Set("reasoning_budget_dynamic", true)
	}
	return settings, nil
}

func readServiceTier(payload *jsonx.Object) jsonx.Value {
	switch payload.Field("speed") {
	case "fast":
		return common.FastServiceTier
	case "standard":
		return jsonx.Undefined
	}
	return present(payload, "service_tier")
}

func readReasoningEffort(config, thinking *jsonx.Object) jsonx.Value {
	if effort, _ := config.Get("effort"); effort != nil {
		return effort
	}
	if thinking.Field("type") == "disabled" {
		return "none"
	}
	return jsonx.Undefined
}

func readMetadata(value jsonx.Value) (jsonx.Value, error) {
	if value == jsonx.Undefined {
		return jsonx.Undefined, nil
	}
	fields, ok := jsvalue.OwnProperties(value)
	if !ok {
		return nil, jsonx.TypeErrorf("Cannot convert undefined or null to object")
	}
	metadata := jsonx.NewObject()
	for key, field := range fields.All() {
		if field == nil || field == jsonx.Undefined {
			continue
		}
		if _, ok := field.(string); !ok {
			return nil, shared.NewInputError("Cannot translate Anthropic Messages metadata field '" + key + "' to a string metadata value.")
		}
		metadata.Set(key, field)
	}
	if metadata.Len() == 0 {
		return jsonx.Undefined, nil
	}
	return metadata, nil
}

func readTools(payload *jsonx.Object, header *ir.Header) error {
	tools, ok := payload.Array("tools")
	if !ok && present(payload, "tools") != jsonx.Undefined {
		return jsonx.TypeErrorf("(payload.tools ?? []).filter is not a function")
	}
	for _, value := range tools.All() {
		tool, err := common.ReadableObject(value, "type")
		if err != nil {
			return err
		}
		if isClientTool(tool) {
			header.Tools = append(header.Tools, readTool(tool))
		}
	}
	if payload.Field("tool_choice") != jsonx.Undefined {
		choice, _ := payload.Object("tool_choice")
		translated, err := readToolChoice(choice, header.Tools)
		if err != nil {
			return err
		}
		header.ToolChoice = translated
	}
	return nil
}

func isClientTool(tool *jsonx.Object) bool {
	kind := tool.Field("type")
	return kind == jsonx.Undefined || kind == "custom"
}

func readTool(tool *jsonx.Object) *jsonx.Object {
	return jsonx.NewObject(
		jsonx.M("type", "function"), jsonx.M("name", tool.Field("name")),
		jsonx.M("description", tool.Field("description")), jsonx.M("parameters", tool.Field("input_schema")),
		jsonx.M("strict", tool.Field("strict")),
	)
}

func readToolChoice(choice *jsonx.Object, tools []*jsonx.Object) (jsonx.Value, error) {
	switch kind := choice.Field("type"); kind {
	case "auto", "none":
		return kind, nil
	case "any":
		if len(tools) == 0 {
			return nil, nil
		}
		return "required", nil
	}
	name := choice.Field("name")
	for _, tool := range tools {
		if tool.Field("name") == name {
			return jsonx.NewObject(jsonx.M("type", "function"), jsonx.M("name", name)), nil
		}
	}
	text, err := common.ToString(name)
	if err != nil {
		return nil, err
	}
	return nil, shared.NewInputError("Anthropic Messages tool_choice names an undeclared tool: " + text)
}
