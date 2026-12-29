package openairesponses

import (
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

const logprobsInclude = "message.output_text.logprobs"

func settingsToIR(p *jsonx.Object) (*jsonx.Object, error) {
	s := jsonx.NewObject(jsonx.M("stream", p.Field("stream") == true))
	copyFields(s, p, "temperature", "top_p", "presence_penalty", "frequency_penalty", "max_output_tokens")
	text, _ := p.Object("text")
	if value := text.Field("format"); present(value) {
		format, _ := value.(*jsonx.Object)
		output := pick(format, "type")
		if kind(format) == "json_schema" {
			output = jsonx.NewObject()
			switch v := format.Field("json_schema").(type) {
			case *jsonx.Object, *jsonx.Array:
				nested, _ := jsvalue.OwnProperties(v)
				output.Assign(nested)
			}
			output.Set("type", "json_schema")
			for _, k := range []string{"name", "description"} {
				if v, ok := format.String(k); ok {
					output.Set(k, v)
				}
			}
			switch schema := format.Field("schema").(type) {
			case *jsonx.Object, *jsonx.Array:
				output.Set("schema", schema)
			}
			if strict, ok := format.Get("strict"); ok {
				output.Set("strict", strict)
			}
		}
		s.Set("output_format", output)
	}
	copyFields(s, p, "metadata", "store", "service_tier", "parallel_tool_calls")
	reasoning, _ := p.Object("reasoning")
	for _, k := range []string{"effort", "summary"} {
		if v := reasoning.Field(k); present(v) {
			s.Set("reasoning_"+k, v)
		}
	}
	copyFields(s, p, "prompt_cache_key", "prompt_cache_retention")
	if v, ok := p.Get("prompt_cache_options"); ok {
		opts, err := common.ReadableObject(v, "mode")
		if err != nil {
			return nil, err
		}
		s.Set("prompt_cache_options", pick(opts, "mode", "ttl"))
	}
	copyFields(s, p, "safety_identifier", "user")
	if v, ok := p.Get("include"); ok {
		switch list := v.(type) {
		case nil:
		case *jsonx.Array:
			v = slices.Contains(list.Items(), any(logprobsInclude))
		case string:
			v = strings.Contains(list, logprobsInclude)
		default:
			return nil, jsonx.TypeErrorf("payload.include.includes is not a function")
		}
		s.Set("logprobs", v)
	}
	s.Set("top_logprobs", p.Field("top_logprobs"))
	if v := text.Field("verbosity"); present(v) {
		s.Set("verbosity", v)
	}
	return s, nil
}

func formatFromIR(format *jsonx.Object) (*jsonx.Object, error) {
	out := pick(format, "type")
	if kind(format) == "json_schema" {
		name := format.Field("name")
		if !present(name) {
			name = "response"
		}
		if format.Field("schema") == jsonx.Undefined {
			return nil, shared.NewInputError("Cannot translate json_schema response format without a schema.")
		}
		out.Set("name", name)
		copyFields(out, format, "schema", "description", "strict")
	}
	return out, nil
}

func SettingsFromIR(s *jsonx.Object) (*jsonx.Object, error) {
	limit, ok := s.Get("max_output_tokens")
	if !ok {
		limit = s.Field("max_visible_output_tokens")
	}
	p := jsonx.NewObject(jsonx.M("max_output_tokens", limit))
	copyFields(p, s, "temperature", "top_p", "presence_penalty", "frequency_penalty")
	if props, ok := jsvalue.OwnProperties(s.Field("metadata")); ok {
		p.Set("metadata", props.ShallowCopy())
	} else {
		p.Set("metadata", s.Field("metadata"))
	}
	copyFields(p, s, "store", "service_tier", "parallel_tool_calls")
	effort := s.Field("reasoning_effort")
	if effort == nil {
		effort = jsonx.Undefined
	}
	if effort == jsonx.Undefined && s.Has("reasoning_budget") {
		v, err := shared.ReasoningEffortForBudget(s.Field("reasoning_budget"))
		if err != nil {
			return nil, err
		}
		effort = v
	}
	r := jsonx.NewObject(jsonx.M("effort", effort), jsonx.M("summary", s.Field("reasoning_summary")))
	if r.Len() > 0 {
		p.Set("reasoning", r)
	}
	copyFields(p, s, "prompt_cache_key", "prompt_cache_retention")
	if value, ok := s.Get("prompt_cache_options"); ok {
		opts, _ := jsvalue.OwnProperties(value)
		p.Set("prompt_cache_options", opts.ShallowCopy())
	}
	copyFields(p, s, "safety_identifier", "user")
	if v, ok := s.Get("logprobs"); ok {
		if jsvalue.Truthy(v) {
			v = jsonx.NewArray(logprobsInclude)
		} else if v != nil {
			v = jsonx.NewArray()
		}
		p.Set("include", v)
	}
	p.Set("top_logprobs", s.Field("top_logprobs"))
	text := pick(s, "verbosity")
	if value := s.Field("output_format"); value != jsonx.Undefined {
		f, err := common.ReadableObject(value, "type")
		if err != nil {
			return nil, err
		}
		format, err := formatFromIR(f)
		if err != nil {
			return nil, err
		}
		text.Set("format", format)
	}
	if text.Len() > 0 {
		p.Set("text", text)
	}
	return p, nil
}

func copyObject(v any) any {
	if o, ok := v.(*jsonx.Object); ok {
		return o.ShallowCopy()
	}
	return v
}

func normalizeParameters(v any) (any, error) {
	if v == jsonx.Undefined {
		return jsonx.NewObject(jsonx.M("type", "object"), jsonx.M("properties", jsonx.NewObject())), nil
	}
	o, err := common.ReadableObject(v, "type")
	if err != nil {
		return nil, err
	}
	if kind(o) == "object" && o.Field("properties") == jsonx.Undefined {
		clone := o.ShallowCopy()
		clone.Set("properties", jsonx.NewObject())
		return clone, nil
	}
	return v, nil
}

func toolFromIR(tool *jsonx.Object) (*jsonx.Object, error) {
	out := pick(tool, "type", "name", "description")
	if kind(tool) == "function" {
		parameters, err := normalizeParameters(tool.Field("parameters"))
		if err != nil {
			return nil, err
		}
		out.Set("parameters", parameters)
		strict := tool.Field("strict")
		if !present(strict) {
			strict = false
		}
		out.Set("strict", strict)
	} else if f, ok := tool.Object("format"); ok {
		if err := shared.RequireKnownCustomToolFormat(f); err != nil {
			return nil, err
		}
		out.Set("format", pick(f, "type", "definition", "syntax"))
	}
	return out, nil
}

func toolChoiceFromIR(choice any) any {
	o, ok := choice.(*jsonx.Object)
	if !ok {
		return choice
	}
	if kind(o) != "allowed_tools" {
		return pick(o, "type", "name")
	}
	a, _ := o.Array("tools")
	tools := jsonx.NewArray()
	for _, v := range a.All() {
		tools.Append(pick(v.(*jsonx.Object), "type", "name"))
	}
	return jsonx.NewObject(jsonx.M("type", "allowed_tools"), jsonx.M("mode", o.Field("mode")), jsonx.M("tools", tools))
}

func HeaderFromIR(header ir.Header) (*jsonx.Object, error) {
	result, err := SettingsFromIR(header.Settings)
	if err != nil {
		return nil, err
	}
	if err := ir.RequireStreaming(header.Settings); err != nil {
		return nil, err
	}
	result.Set("stream", true)
	if len(header.Tools) > 0 {
		tools := jsonx.NewArray()
		for _, t := range header.Tools {
			tool, err := toolFromIR(t)
			if err != nil {
				return nil, err
			}
			tools.Append(tool)
		}
		result.Set("tools", tools)
		if header.ToolChoice != nil {
			result.Set("tool_choice", toolChoiceFromIR(header.ToolChoice))
		}
	}
	return result, nil
}
