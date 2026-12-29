package openaichatcompletions

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
)

type readTool struct {
	item                  *ir.ItemHandle
	name, id, emittedName any
	kind                  string
	assigned              bool
	pending               common.TextAccumulator
	ids                   []int
	field                 *roundtrip.ReadField
	customField           bool
}

func (t *readTool) fieldState() any {
	if t.field == nil {
		return jsonx.Undefined
	}
	if t.customField {
		return jsonx.NewObject(jsonx.M("custom", jsonx.NewObject(jsonx.M("input", t.field))))
	}
	return jsonx.NewObject(jsonx.M("function", jsonx.NewObject(jsonx.M("arguments", t.field))))
}

func (t *readTool) close(status ir.Status) error {
	if t.item == nil {
		return jsonx.TypeErrorf("Completed tool calls require a name")
	}
	if !t.item.IsOpen() {
		return nil
	}
	if t.kind == "enveloped" && t.pending.String() != "" {
		text, _ := composition.UnwrapToolArguments(t.pending.String())
		if err := t.item.Append(ir.Path{"arguments"}, text, nil); err != nil {
			return err
		}
	}
	return t.item.End(status)
}

func (c *readChoice) startTool(index int) (*readTool, error) {
	if prev := c.current; prev != nil && prev.kind != "custom" {
		if err := prev.close(ir.Completed); err != nil {
			return nil, err
		}
	}
	if err := c.closeMessage(ir.Completed); err != nil {
		return nil, err
	}
	if err := c.closeReasoning(ir.Completed); err != nil {
		return nil, err
	}
	t := &readTool{id: jsonx.Undefined, name: ""}
	if index == -1 {
		t.id = ir.Absent
	} else if !c.state.Has("tool_calls") {
		// Reserve this key now. The accumulator compacts sparse indexes at the end.
		c.state.Set("tool_calls", jsonx.NewArray())
	}
	c.tools[index] = t
	c.toolOrder = append(c.toolOrder, t)
	c.current = t
	return t, nil
}

func (c *readChoice) readToolCall(index int, call *jsonx.Object) error {
	t := c.tools[index]
	if t == nil {
		var err error
		t, err = c.startTool(index)
		if err != nil {
			return err
		}
	} else if t.item != nil && !t.item.IsOpen() {
		c.reader.Logger.Warn("Ignoring ChatCompletions update for a closed tool call", "choice", c.index, "tool", index)
		return nil
	}
	fn := call.Field("custom")
	custom := fn != jsonx.Undefined
	if !present(fn) {
		fn = call.Field("function")
	}
	body := object(fn)
	if id, ok := call.Get("id"); ok {
		t.id = id
	}
	if name, ok := body.Get("name"); ok && name != "" {
		t.name = name
	}
	fragment := body.Field("arguments")
	if !present(fragment) {
		fragment = body.Field("input")
	}
	text, _ := fragment.(string)
	var ids []int
	if text != "" {
		// The wire field can change even after the IR item kind is fixed.
		if t.field == nil || t.customField != custom {
			t.customField = custom
			t.field = roundtrip.NewReadField(roundtrip.TextField)
			if index == -1 {
				c.state.Set("function_call", jsonx.NewObject(jsonx.M("arguments", t.field)))
			}
		}
		id, err := c.reader.turns.Builder().AppendRead(t.field, text)
		if err != nil {
			return err
		}
		ids = []int{id}
	}
	if t.item == nil {
		switch {
		case t.kind == "custom" || call.Field("type") == "custom" || call.Has("custom"):
			t.kind = "custom"
		case c.reader.EnvelopedFunctionToolNames.Has(t.name):
			t.kind = "enveloped"
		default:
			t.kind = "function"
		}
		if fragment != jsonx.Undefined {
			s, err := common.ToString(fragment)
			if err != nil {
				return err
			}
			t.pending.Append(s)
			t.ids = append(t.ids, ids...)
		}
		if t.name == "" {
			return nil
		}
	}
	return t.write(c, fragment, ids)
}

func (t *readTool) write(c *readChoice, fragment any, ids []int) error {
	flat, _ := t.name.(string)
	name, namespace := t.name, jsonx.Undefined
	if original, ok := c.reader.OriginalToolNames[flat]; ok && t.name != nil {
		name = original.Name
		if original.Namespace != nil {
			namespace = original.Namespace
		}
	}
	kind, field := "function_call", "arguments"
	if t.kind == "custom" {
		kind, field = "custom_tool_call", "input"
	}
	if t.item == nil {
		init := jsonx.NewObject(
			jsonx.M("type", kind),
			jsonx.M("call_id", t.id),
			jsonx.M("name", name),
			jsonx.M("namespace", namespace),
			jsonx.M(field, ""),
		)
		item, err := c.reader.builder.Item(c.index, init)
		if err != nil {
			return err
		}
		t.item = item
		t.emittedName = t.name
		t.assigned = t.id != jsonx.Undefined
		if t.kind != "enveloped" && t.pending.String() != "" {
			return item.Append(ir.Path{field}, t.pending.String(), t.ids)
		}
		return nil
	}
	if t.name != t.emittedName {
		if err := t.item.Assign(ir.Path{"name"}, name); err != nil {
			return err
		}
		if namespace == jsonx.Undefined {
			namespace = nil
		}
		if err := t.item.Assign(ir.Path{"namespace"}, namespace); err != nil {
			return err
		}
		t.emittedName = t.name
	}
	if !t.assigned && t.id != jsonx.Undefined {
		if err := t.item.Assign(ir.Path{"call_id"}, t.id); err != nil {
			return err
		}
		t.assigned = true
	}
	if t.kind == "enveloped" {
		if fragment != jsonx.Undefined {
			s, err := common.ToString(fragment)
			if err != nil {
				return err
			}
			t.pending.Append(s)
		}
	} else if fragment != jsonx.Undefined {
		return t.item.Append(ir.Path{field}, fragment, ids)
	}
	return nil
}
