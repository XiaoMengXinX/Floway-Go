package geminigeneratecontent

import (
	"fmt"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/geminigeneratecontent"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

var Source composition.SourceProtocol = source{}

type source struct{ generateID func() string }

func (source) Name() roundtrip.Protocol           { return roundtrip.GeminiGenerateContent }
func (source) Recognition() roundtrip.Recognition { return recognition{turnMaterial} }
func (source) WriteError(payload *jsonx.Object, status int) composition.SourceError {
	e := ErrorFromIR(payload, status)
	code, _ := e.Number("code")
	return composition.SourceError{Status: int(code.Float64()), Body: jsonx.NewObject(jsonx.M("error", e))}
}

func (source) Read(payload *jsonx.Object) (*composition.SourceReading, error) {
	return ReadRequest(payload)
}

func ReadRequest(payload *jsonx.Object) (*composition.SourceReading, error) {
	system, _ := payload.Object("systemInstruction")
	item, err := systemToIR(system)
	if err != nil {
		return nil, err
	}
	settings, err := settingsToIR(payload)
	if err != nil {
		return nil, err
	}
	reading := &composition.SourceReading{Request: ir.Header{Settings: settings}}
	if err := toolsToIR(payload, &reading.Request); err != nil {
		return nil, err
	}
	contents, err := iterable(payload.Field("contents"), "contents")
	if err != nil {
		return nil, err
	}
	turns, err := PartitionTurns(contents)
	if err != nil {
		return nil, err
	}
	if item != nil {
		reading.Turns = append(reading.Turns, composition.SourceTurn{
			ToIR: func() ([]ir.Turn, error) {
				return []ir.Turn{{Kind: ir.ClientTurn, Items: []*jsonx.Object{item}}}, nil
			},
		})
	}
	index := 0
	for _, turn := range turns {
		start := index
		index += turn.Items.Len()
		slot := composition.SourceTurn{ToIR: func() ([]ir.Turn, error) { return turnToIR(turn, start) }}
		if turn.Role == ir.AssistantTurn {
			slot.Assistant = &composition.SourceAssistantTurn{Turn: turn.Items, CallIDs: func() ([]jsonx.Value, error) { return callIDs(turn.Items) }}
		}
		reading.Turns = append(reading.Turns, slot)
	}
	return reading, nil
}

func reasoningEffort(config *jsonx.Object) jsonx.Value {
	level := config.Field("thinkingLevel")
	switch level {
	case "MINIMAL", "LOW", "MEDIUM", "HIGH", "MAX":
		return strings.ToLower(level.(string))
	case "XHIGH", "EXTRA_HIGH":
		return "xhigh"
	case nil, "THINKING_LEVEL_UNSPECIFIED":
		return jsonx.Undefined
	}
	return level
}

func nonNull(o *jsonx.Object, key string) jsonx.Value {
	v := o.Field(key)
	if v == nil {
		return jsonx.Undefined
	}
	return v
}

func settingsToIR(payload *jsonx.Object) (*jsonx.Object, error) {
	images, err := wire.ReadImageOutput(payload)
	if err != nil {
		return nil, err
	}
	if images {
		return nil, shared.NewInputError("Cannot translate Gemini GenerateContent responseModalities requiring 'IMAGE' to a chat target.")
	}
	config, _ := payload.Object("generationConfig")
	thinking, _ := config.Object("thinkingConfig")
	effort := reasoningEffort(thinking)
	if effort != jsonx.Undefined && effort != "" && nonNull(thinking, "thinkingBudget") != jsonx.Undefined {
		return nil, shared.NewInputError("Unable to submit request because thinking_budget and thinking_level are not supported together.")
	}
	schema, err := ResponseSchema(config)
	if err != nil {
		return nil, err
	}
	s := jsonx.NewObject(
		jsonx.M("stream", true),
		jsonx.M("temperature", nonNull(config, "temperature")),
		jsonx.M("top_p", nonNull(config, "topP")),
		jsonx.M("top_k", nonNull(config, "topK")),
	)
	stop, err := iterable(config.Field("stopSequences"), "config.stopSequences")
	if err != nil {
		return nil, err
	}
	if stop != nil {
		s.Set("stop", stop.ShallowCopy())
	}
	s.Set("seed", nonNull(config, "seed"))
	s.Set("max_output_tokens", nonNull(config, "maxOutputTokens"))
	if schema != nil {
		s.Set("output_format", jsonx.NewObject(
			jsonx.M("type", "json_schema"),
			jsonx.M("schema", schema),
			jsonx.M("name", "gemini_response"),
		))
	} else if config.Field("responseMimeType") == "application/json" {
		s.Set("output_format", jsonx.NewObject(jsonx.M("type", "json_object")))
	}
	s.Set("service_tier", ServiceTierToIR(payload.Field("serviceTier")))
	s.Set("choice_count", nonNull(config, "candidateCount"))
	s.Set("presence_penalty", nonNull(config, "presencePenalty"))
	s.Set("frequency_penalty", nonNull(config, "frequencyPenalty"))
	s.Set("reasoning_effort", effort)
	budget := thinking.Field("thinkingBudget")
	if n, ok := jsonx.ReadFinite(budget); ok {
		switch {
		case n > 0:
			s.Set("reasoning_budget", budget)
		case n < 0:
			s.Set("reasoning_budget_dynamic", true)
		case effort == jsonx.Undefined:
			s.Set("reasoning_effort", "none")
		}
	}
	return s, nil
}

func toolsToIR(payload *jsonx.Object, header *ir.Header) error {
	groups, ok := payload.Array("tools")
	if !ok && nonNull(payload, "tools") != jsonx.Undefined {
		return jsonx.TypeErrorf("(payload.tools ?? []).flatMap is not a function")
	}
	var declarations []jsonx.Value
	for _, value := range groups.All() {
		if value == nil || value == jsonx.Undefined {
			return jsonx.TypeErrorf("Cannot convert undefined or null to object")
		}
		group := enumerableObject(value)
		for key, v := range group.All() {
			if key != "functionDeclarations" && v != jsonx.Undefined {
				return shared.NewInputError(fmt.Sprintf("Cannot translate Gemini GenerateContent tool '%s'.", key))
			}
		}
		if items, ok := group.Array("functionDeclarations"); ok {
			declarations = append(declarations, items.Items()...)
		} else if item := nonNull(group, "functionDeclarations"); item != jsonx.Undefined {
			declarations = append(declarations, item)
		}
	}
	var toolChoice any
	config, _ := payload.Object("toolConfig")
	calls, _ := config.Object("functionCallingConfig")
	switch calls.Field("mode") {
	case "NONE":
		toolChoice = "none"
	case "AUTO":
		toolChoice = "auto"
	case "VALIDATED", "ANY":
		mode := "auto"
		if calls.Field("mode") == "ANY" {
			mode = "required"
		}
		allowed := calls.Field("allowedFunctionNames")
		length, err := sequenceLength(allowed)
		if err != nil {
			return err
		}
		if !(length > 0) {
			if len(declarations) > 0 || mode != "required" {
				toolChoice = mode
			}
			break
		}
		names, err := iterable(allowed, "")
		if err != nil {
			return err
		}
		seen := map[jsonx.Value]bool{}
		tools := jsonx.NewArray()
		for _, name := range names.All() {
			if !seen[name] {
				tools.Append(jsonx.NewObject(jsonx.M("type", "function"), jsonx.M("name", name)))
				seen[name] = true
			}
		}
		toolChoice = jsonx.NewObject(jsonx.M("type", "allowed_tools"), jsonx.M("mode", mode), jsonx.M("tools", tools))
	}
	for _, value := range declarations {
		d, err := common.ReadableObject(value, "parameters")
		if err != nil {
			return err
		}
		params, err := FunctionParameters(d)
		if err != nil {
			return err
		}
		tool := jsonx.NewObject(
			jsonx.M("type", "function"),
			jsonx.M("name", d.Field("name")),
			jsonx.M("description", d.Field("description")),
		)
		if params != nil {
			tool.Set("parameters", params)
		}
		header.Tools = append(header.Tools, tool)
	}
	header.ToolChoice = toolChoice
	return nil
}
