package geminigeneratecontent

import (
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/geminigeneratecontent"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/lowering"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

func (c *readChoice) endText() error {
	if c.text == nil {
		return nil
	}
	err := c.text.part.End()
	c.text = nil
	return err
}

func (c *readChoice) endItem(status ir.Status) error {
	item := c.message
	if c.reasoning != nil {
		item = c.reasoning
	}
	if item == nil {
		return nil
	}
	c.text = nil
	c.message = nil
	c.reasoning = nil
	return item.End(status)
}

func (c *readChoice) ensureMessage() error {
	if c.message != nil {
		return nil
	}
	if err := c.endItem(ir.Completed); err != nil {
		return err
	}
	item, err := c.reader.builder.Item(c.Index(), jsonx.NewObject(jsonx.M("type", "message"), jsonx.M("content", jsonx.NewArray())))
	c.message = item
	return err
}

func (c *readChoice) readPart(value jsonx.Value) error {
	index, err := c.native.Append(value)
	if err != nil {
		return err
	}
	part, err := common.ReadableObject(value, "thought")
	if err != nil {
		return err
	}
	if index == c.states.Len() {
		c.states.Append(jsonx.Undefined)
	}
	text, isText := part.String("text")
	if part.Field("thought") == true {
		if err := c.endText(); err != nil {
			return err
		}
		if !c.thought {
			c.logical++
			c.thought = true
		}
		if text == "" {
			return nil
		}
		if c.reasoning == nil {
			if err := c.endItem(ir.Completed); err != nil {
				return err
			}
			c.reasoning, err = c.reader.builder.Item(c.Index(), jsonx.NewObject(
				jsonx.M("type", "reasoning"),
				jsonx.M("summary", jsonx.NewArray("")),
			))
			if err != nil {
				return err
			}
		}
		return c.appendText(index, c.reasoning.AbsolutePath("summary", 0), text)
	}
	if isText {
		if text == "" {
			return nil
		}
		c.thought = false
		if err := c.ensureMessage(); err != nil {
			return err
		}
		if c.text == nil {
			p, err := c.message.Part(textPart(""))
			if err != nil {
				return err
			}
			c.text = &textRun{part: p, logical: c.logical}
			c.logical++
			c.runs = append(c.runs, c.text)
		}
		if c.text.index != nil {
			c.text.index.Append(text)
		}
		return c.appendText(index, c.text.part.AbsolutePath("text"), text)
	}
	if !wire.HasPartData(part) {
		return nil
	}
	if err := c.endText(); err != nil {
		return err
	}
	c.thought = false
	c.logical++
	if call := part.Field("functionCall"); call != jsonx.Undefined {
		return c.readCall(index, call)
	}
	if data := part.Field("inlineData"); data != jsonx.Undefined {
		blob, err := common.ReadableObject(data, "mimeType")
		if err != nil {
			return err
		}
		rawTranscript := part.Field("audioTranscription")
		transcript, _ := rawTranscript.(*jsonx.Object)
		return c.readMedia(index, blob, transcript, rawTranscript != jsonx.Undefined)
	}
	return nil
}

func (c *readChoice) appendText(index int, path ir.Path, text string) error {
	state, _ := c.states.At(index).(*jsonx.Object)
	if state == nil {
		state = jsonx.NewObject(jsonx.M("text", roundtrip.NewReadField(roundtrip.TextField)))
		c.states.Set(index, state)
	}
	return c.appendField(path, text, state.Field("text").(*roundtrip.ReadField))
}

func (c *readChoice) appendField(path ir.Path, text string, field *roundtrip.ReadField) error {
	var ids []int
	if field != nil {
		id, err := c.reader.turns.Builder().AppendRead(field, text)
		if err != nil {
			return err
		}
		ids = []int{id}
	}
	return c.reader.builder.Append(path, text, ids)
}

func (c *readChoice) readCall(index int, value jsonx.Value) error {
	if err := c.endItem(ir.Completed); err != nil {
		return err
	}
	call, err := common.ReadableObject(value, "name")
	if err != nil {
		return err
	}
	name, _ := call.String("name")
	if name == "" {
		return jsonx.TypeErrorf("Gemini GenerateContent functionCall requires a non-empty name")
	}
	id := ir.Absent
	if s, _ := call.String("id"); s != "" {
		id = s
	}
	argValue := call.Field("args")
	if argValue == nil || argValue == jsonx.Undefined {
		argValue = jsonx.NewObject()
	}
	args, err := shared.RequireJSONObject(argValue)
	if err != nil {
		return err
	}
	c.hasCalls = true
	original, ok := c.reader.Names.Original[name]
	if !ok {
		original.Name = name
	}
	kind, key := "function_call", "arguments"
	custom := c.reader.Names.Custom[name]
	if custom {
		kind, key = "custom_tool_call", "input"
	}
	initial := jsonx.NewObject(jsonx.M("type", kind), jsonx.M("call_id", id), jsonx.M("name", original.Name))
	if original.Namespace != nil {
		initial.Set("namespace", original.Namespace)
	}
	initial.Set(key, "")
	item, err := c.reader.builder.Item(c.Index(), initial)
	if err != nil {
		return err
	}
	text := common.JSONText(args)
	var field *roundtrip.ReadField
	nested := ""
	if custom {
		if args.Len() == 0 {
			text = ""
		} else {
			text = lowering.UnwrapCustomToolInput(text, c.reader.Logger)
		}
		if text != "" && args.Field("input") == text {
			field = roundtrip.NewReadField(roundtrip.TextField)
			nested = "input"
		}
	} else {
		reference := call.Field("args") != jsonx.Undefined
		if c.reader.Enveloped.Has(call.Field("name")) {
			var object bool
			text, object = composition.UnwrapToolArguments(text)
			reference = reference && object
			nested = "arguments"
		}
		if reference {
			field = roundtrip.NewReadField(roundtrip.JSONField)
		}
	}
	if field != nil {
		var state jsonx.Value = field
		if nested != "" {
			state = jsonx.NewObject(jsonx.M(nested, field))
		}
		c.states.Set(index, jsonx.NewObject(jsonx.M("functionCall", jsonx.NewObject(jsonx.M("args", state)))))
	}
	if text != "" {
		if err := c.appendField(item.AbsolutePath(key), text, field); err != nil {
			return err
		}
	}
	return item.End(ir.Completed)
}

func (c *readChoice) readMedia(index int, blob, transcript *jsonx.Object, transcriptionPresent bool) error {
	mime, ok := blob.String("mimeType")
	if !ok {
		if _, err := common.ReadableObject(blob.Field("mimeType"), "toLowerCase"); err != nil {
			return err
		}
		return jsonx.TypeErrorf("part.inlineData.mimeType.toLowerCase is not a function")
	}
	lower := shared.LowerCase(mime)
	audio := transcriptionPresent || strings.HasPrefix(lower, "audio/")
	if !audio && !strings.HasPrefix(lower, "image/") {
		return nil
	}
	if err := c.ensureMessage(); err != nil {
		return err
	}
	if !audio {
		image := jsonx.NewObject(jsonx.M("data", ir.Require(blob, "data")), jsonx.M("media_type", mime))
		part, err := c.message.Part(jsonx.NewObject(jsonx.M("type", "image"), jsonx.M("image", image)))
		if err != nil {
			return err
		}
		return part.End()
	}
	initial := jsonx.NewObject(jsonx.M("media_type", mime), jsonx.M("data", ""))
	if transcript != nil && transcript.Field("text") != jsonx.Undefined {
		initial.Set("transcript", "")
	}
	part, err := c.message.Part(jsonx.NewObject(jsonx.M("type", "audio"), jsonx.M("audio", initial)))
	if err != nil {
		return err
	}
	state := jsonx.NewObject()
	for _, field := range []struct {
		obj                 *jsonx.Object
		parent, key, target string
	}{{blob, "inlineData", "data", "data"}, {transcript, "audioTranscription", "text", "transcript"}} {
		text, ok := field.obj.String(field.key)
		if !ok && (field.obj == blob || field.obj.Has(field.key)) {
			return part.Append(ir.Path{"audio", field.target}, field.obj.Field(field.key), nil)
		}
		if text == "" {
			continue
		}
		ref := roundtrip.NewReadField(roundtrip.TextField)
		if err := c.appendField(part.AbsolutePath("audio", field.target), text, ref); err != nil {
			return err
		}
		state.Set(field.parent, jsonx.NewObject(jsonx.M(field.key, ref)))
	}
	if state.Len() > 0 {
		c.states.Set(index, state)
	}
	return part.End()
}
