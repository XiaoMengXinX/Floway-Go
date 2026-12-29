package openaichatcompletions

import (
	"fmt"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

func object(v any) *jsonx.Object { o, _ := v.(*jsonx.Object); return o }
func array(v any) *jsonx.Array   { a, _ := v.(*jsonx.Array); return a }
func present(v any) bool         { return v != nil && v != jsonx.Undefined }
func copyFields(dst, src *jsonx.Object, keys ...string) {
	for _, key := range keys {
		dst.Set(key, src.Field(key))
	}
}

func copyNonNull(dst, src *jsonx.Object, keys ...string) {
	for _, key := range keys {
		if v := src.Field(key); v != nil {
			dst.Set(key, v)
		}
	}
}

func inputError(format string, v any) error {
	text, err := common.ToString(v)
	if err != nil {
		return err
	}
	return shared.NewInputError(fmt.Sprintf(format, text))
}

func typed(kind string, value any) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("type", kind), jsonx.M(kind, value))
}

func callKind(call *jsonx.Object) string {
	if call.Field("type") == "custom" {
		return "custom"
	}
	return "function"
}

func settingsToIR(p *jsonx.Object) (*jsonx.Object, error) {
	if p.Field("prompt_cache_options") == nil {
		return nil, shared.NewInputError("Invalid 'prompt_cache_options': expected an object when present.")
	}
	if p.Field("user") == nil {
		return nil, shared.NewInputError("Invalid 'user': expected a string when present.")
	}
	format := jsonx.Undefined
	if p.Has("response_format") {
		f, err := common.ReadableObject(p.Field("response_format"), "type")
		if err != nil {
			return nil, err
		}
		out := jsonx.NewObject(jsonx.M("type", f.Field("type")))
		if f.Field("type") == "json_schema" {
			schema, err := common.ReadableObject(f.Field("json_schema"), "name")
			if err != nil {
				return nil, err
			}
			copyFields(out, schema, "name", "description", "schema", "strict")
		}
		format = out
	}
	s := jsonx.NewObject(jsonx.M("stream", p.Field("stream") == true))
	copyFields(s, p, "temperature", "top_p")
	if stop := p.Field("stop"); present(stop) {
		if jsonx.IsText(stop) {
			s.Set("stop", jsonx.NewArray(stop))
		} else if a, ok := stop.(*jsonx.Array); ok {
			s.Set("stop", a.ShallowCopy())
		} else {
			return nil, jsonx.TypeErrorf("payload.stop is not iterable")
		}
	}
	copyNonNull(s, p, "seed")
	s.Set("max_visible_output_tokens", p.Field("max_tokens"))
	s.Set("max_output_tokens", p.Field("max_completion_tokens"))
	s.Set("output_format", format)
	copyNonNull(s, p, "metadata")
	copyFields(s, p, "store")
	copyNonNull(s, p, "service_tier")
	copyFields(s, p, "parallel_tool_calls")
	copyNonNull(s, p, "reasoning_effort")
	copyFields(s, p, "prompt_cache_key", "prompt_cache_retention", "prompt_cache_options", "safety_identifier", "user", "logprobs", "top_logprobs")
	copyNonNull(s, p, "verbosity")
	if n := p.Field("n"); n != nil {
		s.Set("choice_count", n)
	}
	copyFields(s, p, "presence_penalty", "frequency_penalty")
	return s, nil
}

func mapArray(value any, expression string) (*jsonx.Array, error) {
	if a, ok := value.(*jsonx.Array); ok {
		return a, nil
	}
	if _, err := common.ReadableObject(value, "map"); err != nil {
		return nil, err
	}
	return nil, jsonx.TypeErrorf("%s.map is not a function", expression)
}

func toolToIR(raw any) (*jsonx.Object, error) {
	tool, err := common.ReadableObject(raw, "type")
	if err != nil {
		return nil, err
	}
	kind := callKind(tool)
	first := "name"
	if kind == "custom" {
		first = "format"
	}
	spec, err := common.ReadableObject(tool.Field(kind), first)
	if err != nil {
		return nil, err
	}
	result := jsonx.NewObject(jsonx.M("type", kind))
	copyFields(result, spec, "name", "description")
	if kind == "function" {
		copyFields(result, spec, "parameters")
		copyNonNull(result, spec, "strict")
	} else if raw, ok := spec.Get("format"); ok {
		f, err := common.ReadableObject(raw, "type")
		if err != nil {
			return nil, err
		}
		format := jsonx.NewObject(jsonx.M("type", f.Field("type")))
		switch f.Field("type") {
		case "grammar":
			grammar, err := common.ReadableObject(f.Field("grammar"), "definition")
			if err != nil {
				return nil, err
			}
			copyFields(format, grammar, "definition", "syntax")
		case "text":
		default:
			format = jsonx.NewObject(jsonx.M("type", "unrecognized"), jsonx.M("value", raw))
		}
		result.Set("format", format)
	}
	return result, nil
}

func selectionToIR(sel *jsonx.Object) (*jsonx.Object, error) {
	kind := callKind(sel)
	spec, err := common.ReadableObject(sel.Field(kind), "name")
	if err != nil {
		return nil, err
	}
	return jsonx.NewObject(jsonx.M("type", kind), jsonx.M("name", spec.Field("name"))), nil
}

func allowedSelection(raw any) (*jsonx.Object, error) {
	sel, err := common.ReadableObject(raw, "type")
	if err != nil {
		return nil, err
	}
	kind := callKind(sel)
	if _, ok := object(sel.Field(kind)).String("name"); !ok || sel.Field("type") != kind {
		return nil, shared.NewInputError("Cannot translate an allowed_tools selector that is not a function or custom tool.")
	}
	return selectionToIR(sel)
}

func toolChoiceToIR(v any) (any, error) {
	if str, ok := v.(string); ok {
		switch str {
		case "auto", "none", "required":
			return str, nil
		}
		return nil, inputError("Cannot translate OpenAI Chat Completions tool choice '%s'.", v)
	}
	choice := object(v)
	if choice.Field("type") != "allowed_tools" {
		return selectionToIR(choice)
	}
	allowed, err := common.ReadableObject(choice.Field("allowed_tools"), "mode")
	if err != nil {
		return nil, err
	}
	mode := allowed.Field("mode")
	if !shared.IsAllowedToolsMode(mode) {
		return nil, inputError("Cannot translate allowed_tools mode '%s'.", mode)
	}
	selectors, err := mapArray(allowed.Field("tools"), "choice.allowed_tools.tools")
	if err != nil {
		return nil, err
	}
	tools := jsonx.NewArray()
	for _, raw := range selectors.All() {
		selection, err := allowedSelection(raw)
		if err != nil {
			return nil, err
		}
		tools.Append(selection)
	}
	return jsonx.NewObject(jsonx.M("type", "allowed_tools"), jsonx.M("mode", mode), jsonx.M("tools", tools)), nil
}

func toolsToIR(p *jsonx.Object, h *ir.Header) error {
	tools, expression := p.Field("tools"), "declarations?"
	legacy := !present(tools)
	if legacy {
		tools, expression = p.Field("functions"), "payload.functions?"
	}
	if present(tools) {
		list, err := mapArray(tools, expression)
		if err != nil {
			return err
		}
		for _, raw := range list.All() {
			if legacy {
				raw = typed("function", raw)
			}
			converted, err := toolToIR(raw)
			if err != nil {
				return err
			}
			h.Tools = append(h.Tools, converted)
		}
	}
	choice := p.Field("tool_choice")
	if !present(choice) {
		choice = p.Field("function_call")
		if choice == jsonx.Undefined {
			return nil
		}
		if _, ok := choice.(string); !ok {
			choice = typed("function", choice)
		}
	}
	var err error
	h.ToolChoice, err = toolChoiceToIR(choice)
	return err
}

func requestToIR(payload *jsonx.Object) (ir.Header, error) {
	settings, err := settingsToIR(payload)
	if err != nil {
		return ir.Header{}, err
	}
	header := ir.Header{Settings: settings}
	err = toolsToIR(payload, &header)
	return header, err
}

type messageTurn struct {
	kind     ir.TurnKind
	messages []*jsonx.Object
	start    int
}

func partitionTurns(messages *jsonx.Array) []messageTurn {
	var turns []messageTurn
	for i, v := range messages.All() {
		m := object(v)
		kind := ir.ClientTurn
		if m.Field("role") == "assistant" {
			kind = ir.AssistantTurn
		}
		if kind == ir.AssistantTurn || len(turns) == 0 || turns[len(turns)-1].kind != kind {
			turns = append(turns, messageTurn{kind: kind, start: i})
		}
		t := &turns[len(turns)-1]
		t.messages = append(t.messages, m)
	}
	return turns
}

func callIDs(message *jsonx.Object) ([]any, error) {
	var ids []any
	if present(message.Field("function_call")) {
		ids = append(ids, jsonx.Undefined)
	}
	for _, raw := range array(message.Field("tool_calls")).All() {
		ids = append(ids, object(raw).Field("id"))
	}
	return ids, nil
}

// ReadRequest reads the header immediately and leaves turn conversion to the caller.
func ReadRequest(payload *jsonx.Object) (*composition.SourceReading, error) {
	messages, ok := payload.Array("messages")
	if !ok {
		if _, err := common.ReadableObject(payload.Field("messages"), "flatMap"); err != nil {
			return nil, err
		}
		return nil, jsonx.TypeErrorf("payload.messages.flatMap is not a function")
	}
	ctx, err := newInputContext(messages)
	if err != nil {
		return nil, err
	}
	header, err := requestToIR(payload)
	if err != nil {
		return nil, err
	}
	result := &composition.SourceReading{Request: header}
	for _, turn := range partitionTurns(messages) {
		slot := composition.SourceTurn{ToIR: func() ([]ir.Turn, error) { return turn.toIR(ctx) }}
		if turn.kind == ir.AssistantTurn {
			m := turn.messages[0]
			slot.Assistant = &composition.SourceAssistantTurn{Turn: m, CallIDs: func() ([]any, error) { return callIDs(m) }}
		}
		result.Turns = append(result.Turns, slot)
	}
	return result, nil
}
