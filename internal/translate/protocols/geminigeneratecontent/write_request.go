package geminigeneratecontent

import (
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

func PayloadFromIR(request ir.Header, turns []ir.Turn, matches map[*jsonx.Object]MatchedCall, omitSentinel bool) (*jsonx.Object, error) {
	s := request.Settings
	if err := ir.RequireStreaming(s); err != nil {
		return nil, err
	}
	declarations := jsonx.NewArray()
	for _, tool := range request.Tools {
		d, err := toolFromIR(tool)
		if err != nil {
			return nil, err
		}
		declarations.Append(d)
	}
	tools, err := toolConfigFromIR(request.ToolChoice, request.Tools)
	if err != nil {
		return nil, err
	}
	config, err := generationConfig(s)
	if err != nil {
		return nil, err
	}
	tier := ServiceTierFromIR(s.Field("service_tier"))
	system, contents, err := buildConversation(turns, matches, omitSentinel)
	if err != nil {
		return nil, err
	}
	payload := jsonx.NewObject()
	if system.Len() > 0 {
		payload.Set("systemInstruction", jsonx.NewObject(jsonx.M("parts", system)))
	}
	payload.Set("contents", contents)
	if declarations.Len() > 0 {
		payload.Set("tools", jsonx.NewArray(jsonx.NewObject(jsonx.M("functionDeclarations", declarations))))
	}
	if tools != nil {
		payload.Set("toolConfig", tools)
	}
	if config.Len() > 0 {
		payload.Set("generationConfig", config)
	}
	if tier != "auto" {
		payload.Set("serviceTier", tier)
	}
	return payload, nil
}

func toolFromIR(tool *jsonx.Object) (*jsonx.Object, error) {
	params := tool.Field("parameters")
	if tool.Field("type") == "custom" {
		format, _ := tool.Object("format")
		schema, err := shared.CustomToolInputSchema(format)
		if err != nil {
			return nil, err
		}
		params = schema
	}
	return jsonx.NewObject(
		jsonx.M("name", tool.Field("name")),
		jsonx.M("description", tool.Field("description")),
		jsonx.M("parametersJsonSchema", params),
	), nil
}

func toolConfigFromIR(choice jsonx.Value, tools []*jsonx.Object) (*jsonx.Object, error) {
	mode := ""
	var names *jsonx.Array
	switch v := choice.(type) {
	case nil:
		return nil, nil
	case string:
		if v == "required" {
			mode = "ANY"
		} else if len(tools) > 0 {
			mode = strings.ToUpper(v)
		}
	case *jsonx.Object:
		if v.Field("type") != "allowed_tools" {
			mode = "ANY"
			names = jsonx.NewArray(v.Field("name"))
			break
		}
		required := v.Field("mode") == "required"
		allowed, _ := v.Array("tools")
		if allowed.Len() == 0 {
			if required {
				return nil, shared.NewInputError("Gemini GenerateContent cannot require a tool call from an empty allowed_tools list.")
			}
			if len(tools) > 0 {
				mode = "NONE"
			}
			break
		}
		if !required && len(tools) == 0 {
			return nil, nil
		}
		type key struct{ kind, name jsonx.Value }
		selected := map[key]bool{}
		seen := map[string]bool{}
		names = jsonx.NewArray()
		for _, value := range allowed.All() {
			tool := value.(*jsonx.Object)
			name, _ := tool.String("name")
			selected[key{tool.Field("type"), name}] = true
			if !seen[name] {
				seen[name] = true
				names.Append(name)
			}
		}
		all := len(selected) == len(tools)
		for _, tool := range tools {
			all = all && selected[key{tool.Field("type"), tool.Field("name")}]
		}
		mode = "VALIDATED"
		if all {
			mode = "AUTO"
			names = nil
		}
		if required {
			mode = "ANY"
		}
	}
	if mode == "" {
		return nil, nil
	}
	config := jsonx.NewObject(jsonx.M("mode", mode))
	if names != nil {
		config.Set("allowedFunctionNames", names)
	}
	return jsonx.NewObject(jsonx.M("functionCallingConfig", config)), nil
}

func thinkingLevel(effort jsonx.Value) jsonx.Value {
	switch effort {
	case "minimal", "low", "medium", "high", "xhigh", "max":
		return strings.ToUpper(effort.(string))
	}
	return effort
}

func thinkingConfig(s *jsonx.Object) *jsonx.Object {
	config := jsonx.NewObject()
	switch {
	case s.Has("reasoning_budget"):
		budget := s.Field("reasoning_budget")
		if number, ok := budget.(jsonx.Number); ok && number.Float64() == 0 {
			return jsonx.NewObject(jsonx.M("thinkingBudget", jsonx.Int(0)))
		}
		config.Set("thinkingBudget", budget)
	case s.Field("reasoning_effort") == "none":
		return jsonx.NewObject(jsonx.M("thinkingBudget", jsonx.Int(0)))
	case s.Has("reasoning_effort"):
		config.Set("thinkingLevel", thinkingLevel(s.Field("reasoning_effort")))
	case s.Field("reasoning_budget_dynamic") == true:
		config.Set("thinkingBudget", jsonx.Int(-1))
	case !s.Has("reasoning_summary"):
		return nil
	}
	config.Set("includeThoughts", s.Field("reasoning_summary") != "omitted")
	return config
}

func outputFormatConfig(config, format *jsonx.Object) error {
	switch format.Field("type") {
	case "json_schema":
		if !format.Has("schema") {
			return shared.NewInputError("Cannot translate json_schema response format without a schema.")
		}
		config.Set("responseMimeType", "application/json")
		config.Set("responseJsonSchema", format.Field("schema"))
	case "json_object":
		config.Set("responseMimeType", "application/json")
	}
	return nil
}

func generationConfig(s *jsonx.Object) (*jsonx.Object, error) {
	maxTokens := nonNull(s, "max_output_tokens")
	if maxTokens == jsonx.Undefined {
		maxTokens = nonNull(s, "max_visible_output_tokens")
	}
	config := jsonx.NewObject(
		jsonx.M("maxOutputTokens", maxTokens),
		jsonx.M("temperature", nonNull(s, "temperature")),
		jsonx.M("topP", nonNull(s, "top_p")),
		jsonx.M("topK", s.Field("top_k")),
	)
	if value := s.Field("stop"); value != jsonx.Undefined {
		stop, err := shared.CopyStop(value, "settings.stop")
		if err != nil {
			return nil, err
		}
		config.Set("stopSequences", stop)
	}
	config.Set("seed", s.Field("seed"))
	config.Set("candidateCount", s.Field("choice_count"))
	config.Set("presencePenalty", nonNull(s, "presence_penalty"))
	config.Set("frequencyPenalty", nonNull(s, "frequency_penalty"))
	if s.Field("logprobs") == true {
		config.Set("responseLogprobs", true)
		config.Set("logprobs", nonNull(s, "top_logprobs"))
	}
	format, _ := s.Object("output_format")
	if err := outputFormatConfig(config, format); err != nil {
		return nil, err
	}
	if thinking := thinkingConfig(s); thinking != nil {
		config.Set("thinkingConfig", thinking)
	}
	return config, nil
}
