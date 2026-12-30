package openairesponses

import (
	"errors"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/lowering"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

type inputTurn struct {
	role  ir.TurnKind
	items *jsonx.Array
	start int
}

func partitionTurns(input *jsonx.Array) []inputTurn {
	var turns []inputTurn
	for i, v := range input.All() {
		item, _ := v.(*jsonx.Object)
		role := ir.ClientTurn
		if kind(item) != "agent_message" && wire.IsAssistantItem(item) {
			role = ir.AssistantTurn
		}
		if len(turns) == 0 || turns[len(turns)-1].role != role {
			turns = append(turns, inputTurn{role, jsonx.NewArray(), i})
		}
		turns[len(turns)-1].items.Append(v)
	}
	return turns
}

func isCall(t string) bool { return t == "function_call" || t == "custom_tool_call" }
func callField(t string) string {
	if t == "function_call" {
		return "arguments"
	}
	return "input"
}

func (t inputTurn) callIDs() ([]any, error) {
	var ids []any
	for _, v := range t.items.All() {
		item := v.(*jsonx.Object)
		if isCall(kind(item)) {
			ids = append(ids, item.Field("call_id"))
		}
	}
	return ids, nil
}

func instructionsToIR(text any) composition.SourceTurn {
	instruction := jsonx.NewObject(jsonx.M("type", "instruction"), jsonx.M("content", jsonx.NewArray(textPart(text))))
	return composition.SourceTurn{ToIR: func() ([]ir.Turn, error) {
		return []ir.Turn{{Kind: ir.ClientTurn, Items: []*jsonx.Object{instruction}}}, nil
	}}
}

// ReadRequest reads a canonical payload, leaving each turn for restore or conversion.
func ReadRequest(p *jsonx.Object) (*composition.SourceReading, error) {
	inventory, err := toolInventories(p)
	if err != nil {
		return nil, err
	}
	if err := rejectTooling(p, inventory); err != nil {
		return nil, err
	}
	reading := &composition.SourceReading{}
	if text := p.Field("instructions"); present(text) {
		nonempty, err := shared.IsTextNonEmpty(text)
		if err != nil {
			return nil, err
		}
		if nonempty {
			reading.Turns = append(reading.Turns, instructionsToIR(text))
		}
	}
	settings, err := settingsToIR(p)
	if err != nil {
		return nil, err
	}
	reading.Request.Settings = settings
	input, ok := p.Array("input")
	if !ok {
		if _, err := common.ReadableObject(p.Field("input"), "flatMap"); err != nil {
			return nil, err
		}
		return nil, jsonx.TypeErrorf("payload.input.flatMap is not a function or its return value is not iterable")
	}
	if err := toolsToIR(&reading.Request, inventory, p.Field("tool_choice")); err != nil {
		return nil, err
	}
	for _, turn := range partitionTurns(input) {
		slot := composition.SourceTurn{ToIR: turn.toIR}
		if turn.role == ir.AssistantTurn {
			slot.Assistant = &composition.SourceAssistantTurn{Turn: turn.items, CallIDs: turn.callIDs}
		}
		reading.Turns = append(reading.Turns, slot)
	}
	return reading, nil
}

func (t inputTurn) toIR() ([]ir.Turn, error) {
	turn := ir.Turn{Kind: t.role}
	for i, v := range t.items.All() {
		item, ok := v.(*jsonx.Object)
		if !ok {
			if _, array := v.(*jsonx.Array); array {
				return nil, unsupportedItem(v)
			}
			return nil, jsonx.TypeErrorf("Cannot use 'in' operator to search for 'caller' in %s", common.StringOf(v))
		}
		if err := RejectProgramCaller(item); err != nil {
			return nil, err
		}
		var out *jsonx.Object
		var err error
		if t.role == ir.AssistantTurn {
			out, err = readAssistantItem(item)
		} else {
			out, err = readClientItem(item, t.start+i)
		}
		if err != nil {
			return nil, err
		}
		if out != nil {
			turn.Items = append(turn.Items, out)
		}
	}
	return []ir.Turn{turn}, nil
}

func textPart(text any) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("type", "text"), jsonx.M("text", text))
}

func readAssistantItem(item *jsonx.Object) (*jsonx.Object, error) {
	switch k := kind(item); k {
	case "message":
		if item.Field("role") != "assistant" {
			return nil, inputError("Invalid assistant message role '%s'.", item.Field("role"))
		}
		parts, err := readContent(item.Field("content"), "assistant")
		if err != nil {
			return nil, err
		}
		return jsonx.NewObject(jsonx.M("type", k), jsonx.M("content", parts)), nil
	case "reasoning":
		out := pick(item, "type")
		for _, field := range []string{"summary", "content"} {
			if field == "content" && !present(item.Field(field)) {
				continue
			}
			parts, ok := item.Array(field)
			if !ok {
				if _, err := common.ReadableObject(item.Field(field), "flatMap"); err != nil {
					return nil, err
				}
				if field == "content" {
					return nil, jsonx.TypeErrorf("(item.content ?? []).flatMap is not a function")
				}
				return nil, jsonx.TypeErrorf("item.summary.flatMap is not a function")
			}
			texts := jsonx.NewArray()
			for _, v := range parts.All() {
				part, err := common.ReadableObject(v, "text")
				if err != nil {
					return nil, err
				}
				text := part.Field("text")
				nonempty, err := shared.IsTextNonEmpty(text)
				if err != nil {
					return nil, err
				}
				if nonempty {
					texts.Append(text)
				}
			}
			if texts.Len() > 0 {
				out.Set(field, texts)
			}
		}
		if out.Len() == 1 {
			return nil, nil
		}
		return out, nil
	case "function_call", "custom_tool_call":
		out := pick(item, "type", "call_id", "name")
		if ns, ok := item.String("namespace"); ok {
			out.Set("namespace", ns)
		}
		out.Set(callField(k), item.Field(callField(k)))
		return out, nil
	}
	return nil, unsupportedItem(item)
}

func readClientItem(item *jsonx.Object, index int) (*jsonx.Object, error) {
	role := "user"
	var content any
	var err error
	switch kind(item) {
	case "message":
		role, _ = item.String("role")
		if role != "user" && role != "developer" && role != "system" {
			return nil, inputError("Invalid role '%s' in input message.", item.Field("role"))
		}
		content = item.Field("content")
	case "agent_message":
		content, err = lowering.LowerResponsesAgentMessageContent(item, wire.IsCodexAudioReference)
	case "function_call_output", "custom_tool_call_output":
		if kind(item) == "function_call_output" && !present(item.Field("call_id")) {
			content, err = lowering.LowerResponsesStandaloneToolOutputContent(item, index)
			break
		}
		output := item.Field("output")
		if !jsonx.IsText(output) {
			output, err = readContent(output, "tool")
			if err != nil {
				return nil, err
			}
		}
		tool := "function"
		if kind(item) == "custom_tool_call_output" {
			tool = "custom"
		}
		out := jsonx.NewObject(jsonx.M("type", "tool_result"), jsonx.M("call_id", item.Field("call_id")), jsonx.M("output", output), jsonx.M("tool_kind", tool))
		if item.Field("status") == "incomplete" {
			out.Set("is_error", true)
		}
		return out, nil
	case "additional_tools", "tool_search_output":
		return nil, nil
	default:
		return nil, unsupportedItem(item)
	}
	if err != nil {
		if failure, ok := errors.AsType[*lowering.RequestError](err); ok {
			return nil, &shared.InputError{Message: failure.Message, Param: &failure.Param}
		}
		return nil, err
	}
	parts, err := readContent(content, role)
	if err != nil {
		return nil, err
	}
	return jsonx.NewObject(jsonx.M("type", "message"), jsonx.M("role", role), jsonx.M("content", parts)), nil
}

func readContent(content any, role string) (*jsonx.Array, error) {
	out := jsonx.NewArray()
	if jsonx.IsText(content) {
		if role == "assistant" || jsonx.IsTextNonEmpty(content) {
			out.Append(textPart(content))
		}
		return out, nil
	}
	parts, ok := content.(*jsonx.Array)
	if !ok {
		if _, err := common.ReadableObject(content, "map"); err != nil {
			return nil, err
		}
		switch role {
		case "assistant", "system", "developer":
			return nil, jsonx.TypeErrorf("message.content.map is not a function")
		case "tool":
			return nil, jsonx.TypeErrorf("output.map is not a function")
		}
		return nil, jsonx.TypeErrorf("content.map is not a function")
	}
	for _, v := range parts.All() {
		part, err := common.ReadableObject(v, "type")
		if err != nil {
			return nil, err
		}
		k := kind(part)
		switch {
		case k == "input_text" || k == "output_text":
			out.Append(textPart(part.Field("text")))
		case role == "assistant":
			if k != "refusal" {
				return nil, inputError("Cannot translate %s assistant content.", part.Field("type"))
			}
			out.Append(pick(part, "type", "refusal"))
		case role == "system" || role == "developer":
			return nil, inputError("Invalid '%s' content part in %s message. Only 'input_text' content parts are supported in %s messages on this model.", part.Field("type"), role, role)
		default:
			converted, err := readUserPart(part, role == "tool")
			if err != nil {
				return nil, err
			}
			out.Append(converted)
		}
	}
	return out, nil
}

func readUserPart(part *jsonx.Object, tool bool) (any, error) {
	switch kind(part) {
	case "input_image":
		media, err := imageMedia(part)
		if err != nil {
			return nil, err
		}
		out := jsonx.NewObject(jsonx.M("type", "image"), jsonx.M("image", media))
		if d := part.Field("detail"); present(d) {
			out.Set("detail", d)
		}
		return out, nil
	case "input_file":
		media, err := fileMedia(part)
		if err != nil {
			return nil, err
		}
		out := jsonx.NewObject(jsonx.M("type", "file"), jsonx.M("file", media))
		if name, ok := part.String("filename"); ok {
			out.Set("filename", name)
		}
		return out, nil
	case "input_audio":
		if !wire.IsCodexAudioReference(part) {
			return nil, shared.NewInputError("An OpenAI Responses input_audio requires audio_url or file_id.")
		}
		var media *jsonx.Object
		if url, ok := part.Get("audio_url"); ok {
			media = jsonx.NewObject(jsonx.M("source_kind", "url"), jsonx.M("url", url))
		} else {
			media = jsonx.NewObject(jsonx.M("source_kind", "file"), jsonx.M("file_id", part.Field("file_id")))
		}
		return jsonx.NewObject(jsonx.M("type", "audio"), jsonx.M("audio", media)), nil
	}
	if tool {
		return textPart(part.Field("text")), nil
	}
	return jsonx.Undefined, nil
}

func imageMedia(p *jsonx.Object) (*jsonx.Object, error) {
	if url, ok := p.Text("image_url"); ok {
		return jsonx.NewObject(jsonx.M("source_kind", "url"), jsonx.M("url", url)), nil
	}
	if id, ok := p.String("file_id"); ok {
		return jsonx.NewObject(jsonx.M("source_kind", "file"), jsonx.M("file_id", id)), nil
	}
	return nil, shared.NewInputError("An OpenAI Responses input_image requires image_url or file_id.")
}

func fileMedia(p *jsonx.Object) (*jsonx.Object, error) {
	if id, ok := p.String("file_id"); ok {
		return jsonx.NewObject(jsonx.M("source_kind", "file"), jsonx.M("file_id", id)), nil
	}
	if url, ok := p.Text("file_url"); ok {
		return jsonx.NewObject(jsonx.M("source_kind", "url"), jsonx.M("url", url)), nil
	}
	if data, ok := p.Text("file_data"); ok {
		return jsonx.NewObject(jsonx.M("source_kind", "data"), jsonx.M("data", data)), nil
	}
	return nil, shared.NewInputError("An OpenAI Responses input_file requires file_id, file_url, or file_data.")
}

func unsupportedItem(item any) error {
	return shared.NewInputError("Invalid input item: " + common.JSONText(diagnosticValue(item)))
}

func diagnosticValue(value any) any {
	switch v := value.(type) {
	case jsonx.LazyText:
		return "<lazy-text>"
	case *jsonx.Object:
		copy := jsonx.NewObject()
		for key, x := range v.All() {
			copy.Set(key, diagnosticValue(x))
		}
		return copy
	case *jsonx.Array:
		copy := jsonx.NewArray()
		for _, x := range v.All() {
			copy.Append(diagnosticValue(x))
		}
		return copy
	}
	return value
}
