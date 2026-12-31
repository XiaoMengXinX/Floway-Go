package openaichatcompletions

import (
	"fmt"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
)

func isCall(kind string) bool { return kind == "function_call" || kind == "custom_tool_call" }
func itemType(value any) (string, error) {
	kind, _ := object(value).String("type")
	if !isCall(kind) && kind != "message" && kind != "reasoning" {
		return "", jsonx.TypeErrorf("ChatCompletions item initialization requires an item")
	}
	return kind, nil
}

func partType(value any) (string, error) {
	kind, _ := object(value).String("type")
	switch kind {
	case "audio", "text", "refusal", "image":
		return kind, nil
	}
	return "", jsonx.TypeErrorf("ChatCompletions part initialization requires a content part")
}

func (c *writeChoice) write(r ir.Write) error {
	path := r.Path
	if len(path) < 4 || (path[2] != "logprobs" && path[2] != "items") {
		return nil
	}
	index := path[3].(int)
	if path[2] == "logprobs" {
		if r.Kind == ir.Initialize && len(path) == 4 {
			return c.logprobMetadata(index, object(r.Value))
		}
		if r.Kind == ir.Assign && len(path) == 6 && path[4] == "tokens" {
			return c.logprob(index, object(r.Value))
		}
		return nil
	}
	if r.Kind == ir.Initialize && len(path) == 4 {
		kind, err := itemType(r.Value)
		if err != nil {
			return err
		}
		c.items[index] = kind
		if isCall(kind) {
			ordinal, err := c.tools.Open(path)
			if err != nil {
				return err
			}
			return c.toolStart(index, ordinal, object(r.Value))
		}
		return nil
	}
	kind := c.items[index]
	if r.Kind == ir.Initialize && len(path) == 6 && path[4] == "content" && kind == "message" {
		part, err := partType(r.Value)
		if err != nil {
			return err
		}
		c.parts.Set(path, part)
		if part == "audio" {
			c.audio.Set(path, &audioState{})
		}
		return nil
	}
	if len(path) == 5 {
		if r.Kind == ir.Assign && (path[4] == "call_id" || path[4] == "name") {
			if !isCall(kind) {
				return jsonx.TypeErrorf("ChatCompletions tool metadata requires a tool item")
			}
			ordinal, err := c.tools.Get(path[:4])
			if err != nil {
				return err
			}
			return c.toolStart(index, ordinal, object(c.writer.collector.Value(path[:4])))
		}
		if r.Kind == ir.Append && (path[4] == "arguments" || path[4] == "input") {
			return c.toolInput(r, kind)
		}
	}
	if r.Kind != ir.Append {
		return nil
	}
	text := r.Value.(string)
	switch {
	case len(path) == 6 && (path[4] == "summary" || path[4] == "content"):
		return c.text(c.writer.reasoningField(), text, r.FragmentIDs)
	case len(path) == 7 && path[6] == "text":
		return c.text("content", text, r.FragmentIDs)
	case len(path) == 7 && path[6] == "refusal":
		return c.text("refusal", text, r.FragmentIDs)
	case len(path) == 8 && path[6] == "audio":
		return c.audioDelta(r)
	}
	return nil
}

func (c *writeChoice) toolStart(index, ordinal int, item *jsonx.Object) error {
	kind := "function"
	if item.Field("type") == "custom_tool_call" {
		kind = "custom"
	}
	id := item.Field("call_id")
	if id == jsonx.Undefined || id == ir.Absent {
		id = fmt.Sprintf("%s_%d_%d", c.writer.id, c.index, index)
	}
	call := jsonx.NewObject(
		jsonx.M("index", jsonx.Int(int64(ordinal))),
		jsonx.M("id", id),
		jsonx.M("type", kind),
		jsonx.M(kind, jsonx.NewObject(jsonx.M("name", item.Field("name")))),
	)
	return c.delta("tool_calls", jsonx.NewArray(call))
}

func (c *writeChoice) toolInput(r ir.Write, kind string) error {
	key, field := "function", "arguments"
	if kind == "custom_tool_call" {
		key, field = "custom", "input"
	} else if kind != "function_call" {
		return jsonx.TypeErrorf("ChatCompletions tool delta requires a tool item")
	}
	ordinal, err := c.tools.Get(r.Path[:4])
	if err != nil {
		return err
	}
	states, ok := c.state.Array("tool_calls")
	if !ok {
		states = jsonx.NewArray()
		c.state.Set("tool_calls", states)
	}
	var state *roundtrip.EmittedField
	if ordinal < states.Len() && states.At(ordinal) != jsonx.Undefined {
		body := object(object(states.At(ordinal)).Field(key))
		if body == nil {
			return jsonx.TypeErrorf("ChatCompletions tool state kind changed at ordinal %d", ordinal)
		}
		state = body.Field(field).(*roundtrip.EmittedField)
	} else {
		state = c.writer.turns.Builder().NewEmittedField(roundtrip.TextField)
		roundtrip.SetElement(states, ordinal, jsonx.NewObject(jsonx.M(key, jsonx.NewObject(jsonx.M(field, state)))))
	}
	if err := c.writer.turns.Builder().AppendEmitted(state, r.Value.(string), r.FragmentIDs); err != nil {
		return err
	}
	call := jsonx.NewObject(jsonx.M("index", jsonx.Int(int64(ordinal))), jsonx.M(key, jsonx.NewObject(jsonx.M(field, r.Value))))
	return c.delta("tool_calls", jsonx.NewArray(call))
}

func (c *writeChoice) logprobMetadata(index int, group *jsonx.Object) error {
	switch group.Field("scope") {
	case "choice":
		c.logprobRefusal[index] = false
	case "text_part":
		item, ok := jsonx.ReadSafeInteger(group.Field("item_index"))
		part, valid := jsonx.ReadSafeInteger(group.Field("content_index"))
		if !jsonx.IsNumber(group.Field("item_index")) || !jsonx.IsNumber(group.Field("content_index")) {
			return jsonx.TypeErrorf("ChatCompletions logprob initialization requires a group")
		}
		kind, _ := c.parts.Get(ir.PartPath(c.index, int(item), int(part)))
		if !ok || !valid || kind != "text" && kind != "refusal" {
			return jsonx.TypeErrorf("Text-part logprobs require a text or refusal owner")
		}
		c.logprobRefusal[index] = kind == "refusal"
	default:
		return jsonx.TypeErrorf("ChatCompletions logprob initialization requires a group")
	}
	return nil
}

func tokenLogprob(token *jsonx.Object) (*jsonx.Object, error) {
	if _, ok := token.String("token"); !ok || !jsonx.IsNumber(token.Field("logprob")) {
		return nil, jsonx.TypeErrorf("ChatCompletions logprob token requires a token")
	}
	return logprobFields(token, "record.value")
}

func stringElements(data string) *jsonx.Array {
	elements := jsonx.NewArray()
	for data != "" {
		char, rest := jsonx.CutUTF16(data, 1)
		elements.Append(char)
		data = rest
	}
	return elements
}

func logprobFields(token *jsonx.Object, name string) (*jsonx.Object, error) {
	out := jsonx.NewObject()
	copyFields(out, token, "token", "logprob")
	switch data := token.Field("bytes").(type) {
	case nil:
		out.Set("bytes", nil)
	case *jsonx.Array:
		out.Set("bytes", data.ShallowCopy())
	case string:
		out.Set("bytes", stringElements(data))
	default:
		if data != jsonx.Undefined {
			return nil, jsonx.TypeErrorf("%s.bytes is not iterable", name)
		}
	}
	return out, nil
}

func (c *writeChoice) logprob(index int, token *jsonx.Object) error {
	refusal, ok := c.logprobRefusal[index]
	if !ok {
		return jsonx.TypeErrorf("ChatCompletions logprob token requires a group")
	}
	out, err := tokenLogprob(token)
	if err != nil {
		return err
	}
	if raw := token.Field("top_logprobs"); raw != jsonx.Undefined {
		top, err := mapArray(raw, "record.value.top_logprobs")
		if err != nil {
			return err
		}
		alternatives := jsonx.NewArray()
		for _, v := range top.All() {
			entry, err := common.ReadableObject(v, "token")
			if err != nil {
				return err
			}
			alt, err := logprobFields(entry, "alternative")
			if err != nil {
				return err
			}
			alternatives.Append(alt)
		}
		out.Set("top_logprobs", alternatives)
	}
	logprobs := jsonx.NewObject(jsonx.M("content", nil), jsonx.M("refusal", nil))
	if refusal {
		logprobs.Set("refusal", jsonx.NewArray(out))
	} else {
		logprobs.Set("content", jsonx.NewArray(out))
	}
	return c.emit(jsonx.NewObject(), logprobs, nil)
}
