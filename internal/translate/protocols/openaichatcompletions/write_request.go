package openaichatcompletions

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

func reasoningEffort(s *jsonx.Object) (any, error) {
	if effort := s.Field("reasoning_effort"); present(effort) {
		return effort, nil
	}
	if budget, ok := s.Get("reasoning_budget"); ok {
		return shared.ReasoningEffortForBudget(budget)
	}
	return jsonx.Undefined, nil
}

func copySetting(dst, src *jsonx.Object, key string) {
	value := src.Field(key)
	if value != jsonx.Undefined && (key == "prompt_cache_options" || value != nil) {
		props, _ := jsvalue.OwnProperties(value)
		value = props.ShallowCopy()
	}
	dst.Set(key, value)
}

// SettingsFromIR projects IR settings onto Chat Completions request fields.
func SettingsFromIR(s *jsonx.Object) (*jsonx.Object, error) {
	result := jsonx.NewObject()
	if limit, ok := s.Get("max_output_tokens"); ok {
		result.Set("max_completion_tokens", limit)
	} else {
		result.Set("max_completion_tokens", s.Field("max_visible_output_tokens"))
	}
	copyFields(result, s, "temperature", "top_p")
	if value := s.Field("stop"); value != jsonx.Undefined {
		stop, err := shared.CopyStop(value, "settings.stop")
		if err != nil {
			return nil, err
		}
		result.Set("stop", stop)
	}
	copyFields(result, s, "seed")
	copySetting(result, s, "metadata")
	copyFields(result, s, "store", "service_tier")
	copyNonNull(result, s, "parallel_tool_calls")
	effort, err := reasoningEffort(s)
	if err != nil {
		return nil, err
	}
	result.Set("reasoning_effort", effort)
	copyFields(result, s, "prompt_cache_key", "prompt_cache_retention")
	copySetting(result, s, "prompt_cache_options")
	copyFields(result, s, "safety_identifier", "user", "logprobs", "top_logprobs", "verbosity")
	result.Set("n", s.Field("choice_count"))
	copyFields(result, s, "presence_penalty", "frequency_penalty")
	if value := s.Field("output_format"); value != jsonx.Undefined {
		format, err := common.ReadableObject(value, "type")
		if err != nil {
			return nil, err
		}
		response := jsonx.NewObject(jsonx.M("type", format.Field("type")))
		if format.Field("type") == "json_schema" {
			name := format.Field("name")
			if !present(name) {
				name = "response"
			}
			schema := jsonx.NewObject(jsonx.M("name", name))
			copyFields(schema, format, "description", "schema", "strict")
			response.Set("json_schema", schema)
		}
		result.Set("response_format", response)
	}
	return result, nil
}

func normalizeParameters(v any) (any, error) {
	schema, err := common.ReadableObject(v, "type")
	if err != nil {
		return nil, err
	}
	if schema.Field("type") == "object" && !schema.Has("properties") {
		schema = schema.ShallowCopy()
		schema.Set("properties", jsonx.NewObject())
		return schema, nil
	}
	return v, nil
}

func toolFromIR(tool *jsonx.Object) (*jsonx.Object, error) {
	spec := jsonx.NewObject()
	copyFields(spec, tool, "name", "description")
	if tool.Field("type") == "custom" {
		raw := tool.Field("format")
		if raw != jsonx.Undefined {
			if raw == nil {
				return nil, jsonx.TypeErrorf("Cannot read properties of null (reading 'type')")
			}
			format, isObject := raw.(*jsonx.Object)
			if !isObject {
				spec.Set("format", jsonx.NewObject(jsonx.M("type", "text")))
				return typed("custom", spec), nil
			}
			if format == nil {
				return nil, jsonx.TypeErrorf("Cannot read properties of null (reading 'type')")
			}
			if err := shared.RequireKnownCustomToolFormat(format); err != nil {
				return nil, err
			}
			if format.Field("type") == "grammar" {
				f := jsonx.NewObject(jsonx.M("type", "grammar"))
				grammar := jsonx.NewObject()
				copyFields(grammar, format, "definition", "syntax")
				f.Set("grammar", grammar)
				spec.Set("format", f)
			} else {
				spec.Set("format", jsonx.NewObject(jsonx.M("type", "text")))
			}
		}
		return typed("custom", spec), nil
	}
	if parameters := tool.Field("parameters"); parameters != jsonx.Undefined {
		schema, err := normalizeParameters(parameters)
		if err != nil {
			return nil, err
		}
		spec.Set("parameters", schema)
	}
	copyFields(spec, tool, "strict")
	return typed("function", spec), nil
}

func toolChoiceFromIR(choice any) any {
	selector, ok := choice.(*jsonx.Object)
	if !ok {
		return choice
	}
	if selector.Field("type") == "allowed_tools" {
		tools := jsonx.NewArray()
		for _, s := range array(selector.Field("tools")).All() {
			tools.Append(toolChoiceFromIR(s))
		}
		return typed("allowed_tools", jsonx.NewObject(jsonx.M("mode", selector.Field("mode")), jsonx.M("tools", tools)))
	}
	return typed(callKind(selector), jsonx.NewObject(jsonx.M("name", selector.Field("name"))))
}

// HeaderFromIR builds a streaming request header with tool declarations.
func HeaderFromIR(request ir.Header) (*jsonx.Object, error) {
	header, err := SettingsFromIR(request.Settings)
	if err != nil {
		return nil, err
	}
	if err := ir.RequireStreaming(request.Settings); err != nil {
		return nil, err
	}
	header.Set("stream", true)
	header.Set("stream_options", jsonx.NewObject(jsonx.M("include_usage", true), jsonx.M("continuous_usage_stats", true)))
	if len(request.Tools) > 0 {
		tools := jsonx.NewArray()
		for _, tool := range request.Tools {
			out, err := toolFromIR(tool)
			if err != nil {
				return nil, err
			}
			tools.Append(out)
		}
		header.Set("tools", tools)
	}
	if request.ToolChoice != nil && (len(request.Tools) > 0 || request.ToolChoice == "required") {
		header.Set("tool_choice", toolChoiceFromIR(request.ToolChoice))
	}
	return header, nil
}
