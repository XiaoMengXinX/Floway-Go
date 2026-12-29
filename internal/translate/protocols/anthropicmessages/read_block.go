package anthropicmessages

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/lowering"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

type readBlock struct {
	open    bool
	item    *ir.ItemHandle
	part    *ir.PartHandle
	tool    string
	wrapped common.TextAccumulator
	field   *roundtrip.ReadField
}

func (b *readBlock) state() jsonx.Value {
	if b.field == nil {
		return jsonx.Undefined
	}
	key := "thinking"
	var state jsonx.Value = b.field
	if b.part != nil {
		key = "text"
	} else if b.tool != "" {
		key = "input"
		switch b.tool {
		case "custom":
			state = jsonx.NewObject(jsonx.M("input", state))
		case "enveloped":
			state = jsonx.NewObject(jsonx.M("arguments", state))
		}
	}
	return jsonx.NewObject(jsonx.M(key, state))
}

func (r *messageReader) appendField(b *readBlock, path ir.Path, value jsonx.Value, kind roundtrip.FieldKind) error {
	if value == "" {
		return nil
	}
	if b.field == nil {
		b.field = roundtrip.NewReadField(kind)
	}
	// Fragment registration precedes IR validation, including failed writes.
	id, err := r.turns.Builder().AppendRead(b.field, value)
	if err != nil {
		return err
	}
	return b.item.Append(path, value, []int{id})
}

func unknownMessagesType(label string, obj *jsonx.Object) error {
	name, err := common.ToString(obj.Field("type"))
	if err != nil {
		return err
	}
	return jsonx.TypeErrorf("Cannot translate Messages %s %s", label, name)
}

func (r *messageReader) openBlock(b *readBlock, block *jsonx.Object) error {
	var err error
	switch block.Field("type") {
	case "fallback":
		to, err := common.ReadableObject(block.Field("to"), "model")
		if err != nil {
			return err
		}
		return r.output.Assign(ir.Path{"model"}, to.Field("model"))
	case "text":
		b.item, err = r.output.Item(0, jsonx.NewObject(jsonx.M("type", "message"), jsonx.M("content", jsonx.NewArray())))
		if err != nil {
			return err
		}
		part := jsonx.NewObject(jsonx.M("type", "text"), jsonx.M("text", ""))
		if citations, ok := block.Array("citations"); ok {
			annotations := jsonx.NewArray()
			for _, c := range citations.All() {
				a, err := readCitation(c)
				if err != nil {
					return err
				}
				if a != nil {
					annotations.Append(a)
				}
			}
			part.Set("annotations", annotations)
		} else if block.Field("citations") == nil {
			part.Set("annotations", nil)
		} else if block.Field("citations") != jsonx.Undefined {
			if _, ok := block.String("citations"); !ok {
				return jsonx.TypeErrorf("value is not iterable")
			}
			return jsonx.TypeErrorf("block.citations.flatMap is not a function")
		}
		b.part, err = b.item.Part(part)
		if err != nil {
			return err
		}
		text := block.Field("text")
		return r.appendField(b, ir.Path{"content", 0, "text"}, text, roundtrip.TextField)
	case "thinking":
		b.item, err = r.output.Item(0, jsonx.NewObject(jsonx.M("type", "reasoning"), jsonx.M("summary", jsonx.NewArray(""))))
		if err != nil {
			return err
		}
		text := block.Field("thinking")
		return r.appendField(b, ir.Path{"summary", 0}, text, roundtrip.TextField)
	case "tool_use":
		wireName, _ := block.String("name")
		kind, field := "function_call", "arguments"
		b.tool = "function"
		if r.names.Custom[wireName] {
			b.tool = "custom"
			kind, field = "custom_tool_call", "input"
		} else if r.enveloped.Has(block.Field("name")) {
			b.tool = "enveloped"
		}
		call := jsonx.NewObject(jsonx.M("type", kind), jsonx.M("call_id", ir.Require(block, "id")), jsonx.M("name", ir.Require(block, "name")))
		if original, ok := r.names.Original[wireName]; ok {
			call.Set("name", original.Name)
			if original.Namespace != nil {
				call.Set("namespace", original.Namespace)
			}
		}
		call.Set(field, "")
		b.item, err = r.output.Item(0, call)
		return err
	case "redacted_thinking", "server_tool_use", "web_search_tool_result", "web_fetch_tool_result", "code_execution_tool_result", "bash_code_execution_tool_result", "text_editor_code_execution_tool_result", "tool_search_tool_result", "container_upload":
		return nil
	default:
		return unknownMessagesType("content block", block)
	}
}

func (r *messageReader) applyDelta(b *readBlock, delta *jsonx.Object) error {
	switch delta.Field("type") {
	case "text_delta":
		text := delta.Field("text")
		return r.appendField(b, ir.Path{"content", 0, "text"}, text, roundtrip.TextField)
	case "thinking_delta":
		text := delta.Field("thinking")
		return r.appendField(b, ir.Path{"summary", 0}, text, roundtrip.TextField)
	case "signature_delta":
		return nil
	case "input_json_delta":
		text := delta.Field("partial_json")
		if b.tool == "custom" || b.tool == "enveloped" {
			chunk, err := common.ToString(text)
			if err != nil {
				return err
			}
			b.wrapped.Append(chunk)
			return nil
		}
		return r.appendField(b, ir.Path{"arguments"}, text, roundtrip.JSONField)
	case "citations_delta":
		if b.part == nil {
			return jsonx.TypeErrorf("Messages citation requires a text block")
		}
		annotation, err := readCitation(delta.Field("citation"))
		if err != nil || annotation == nil {
			return err
		}
		if list, ok := b.part.Current("annotations").(*jsonx.Array); ok {
			return b.part.Assign(ir.Path{"annotations", list.Len()}, annotation)
		}
		return b.part.Assign(ir.Path{"annotations"}, jsonx.NewArray(annotation))
	default:
		return unknownMessagesType("delta", delta)
	}
}

func (r *messageReader) closeTool(b *readBlock, native *jsonx.Object) error {
	if b.tool == "function" && b.field != nil {
		return nil
	}
	wrapped := b.wrapped.String()
	var input *jsonx.Object
	if wrapped == "" || b.tool == "custom" {
		var err error
		input, err = shared.RequireJSONObject(native.Field("input"))
		if err != nil {
			return err
		}
	}
	if wrapped == "" && (b.tool != "custom" || input.Len() > 0) {
		wrapped = common.JSONText(input)
	}
	switch b.tool {
	case "custom":
		text := lowering.UnwrapCustomToolInput(wrapped, r.logger)
		if text == "" {
			return nil
		}
		if input.Field("input") == text {
			return r.appendField(b, ir.Path{"input"}, text, roundtrip.TextField)
		}
		return b.item.Append(ir.Path{"input"}, text, nil)
	case "enveloped":
		arguments, object := composition.UnwrapToolArguments(wrapped)
		if object {
			return r.appendField(b, ir.Path{"arguments"}, arguments, roundtrip.JSONField)
		}
		return b.item.Append(ir.Path{"arguments"}, arguments, nil)
	default:
		return b.item.Append(ir.Path{"arguments"}, wrapped, nil)
	}
}

func readCitation(value jsonx.Value) (*jsonx.Object, error) {
	c, err := common.ReadableObject(value, "type")
	if err != nil {
		return nil, err
	}
	kind, label, src := "document", "document_title", "file_id"
	switch c.Field("type") {
	case "web_search_result_location":
		kind, label, src = "url", "title", "url"
	case "search_result_location":
		kind, label, src = "search_result", "title", "source"
	}
	text, _ := c.String("cited_text")
	source := c.Field(src)
	if kind == "document" && source == nil {
		source = jsonx.Undefined
	}
	if kind != "url" && source == jsonx.Undefined && text == "" {
		return nil, nil
	}
	out := jsonx.NewObject(jsonx.M("type", "source_citation"), jsonx.M("source_label", present(c, label)))
	if c.Field("type") == "page_location" {
		start, ok := jsonx.ReadSafeInteger(c.Field("start_page_number"))
		end, valid := jsonx.ReadSafeInteger(c.Field("end_page_number"))
		if ok && valid {
			out.Set("source_page_range", jsonx.NewObject(jsonx.M("start_one_based", jsonx.Int(start)), jsonx.M("end_one_based_exclusive", jsonx.Int(end))))
		}
	}
	out.Set("source_kind", kind)
	if kind == "url" {
		out.Define("source", source)
	} else {
		out.Set("source", source)
	}
	if text != "" {
		out.Set("source_text", text)
	}
	return out, nil
}
