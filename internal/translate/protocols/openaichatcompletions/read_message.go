package openaichatcompletions

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

func (c *readChoice) closeMessage(status ir.Status) error {
	if c.message == nil {
		return nil
	}
	err := c.message.End(status)
	c.message = nil
	c.parts = nil
	return err
}

func (c *readChoice) closeReasoning(status ir.Status) error {
	if c.reasoning == nil {
		return nil
	}
	err := c.reasoning.End(status)
	c.reasoning = nil
	return err
}

func (c *readChoice) appendText(key, text string, h *ir.Handle, path ir.Path) error {
	state, ok := c.state.Field(key).(*roundtrip.ReadField)
	if !ok {
		state = roundtrip.NewReadField(roundtrip.TextField)
		c.state.Set(key, state)
	}
	id, err := c.reader.turns.Builder().AppendRead(state, text)
	if err != nil {
		return err
	}
	return h.Append(path, text, []int{id})
}

func (c *readChoice) readReasoning(delta *jsonx.Object) error {
	text, _ := delta.String(c.reasoningField)
	if c.reasoningField == "" || text == "" {
		return nil
	}
	if err := c.closeMessage(ir.Completed); err != nil {
		return err
	}
	if c.reasoning == nil {
		item, err := c.reader.builder.Item(c.index, jsonx.NewObject(jsonx.M("type", "reasoning"), jsonx.M("summary", jsonx.NewArray(""))))
		if err != nil {
			return err
		}
		c.reasoning = item
	}
	return c.appendText(c.reasoningField, text, &c.reasoning.Handle, ir.Path{"summary", 0})
}

type logprobOwner struct{ item, part, group, next int }

func (c *readChoice) messagePart(kind string) (*ir.PartHandle, error) {
	if part := c.parts[kind]; part != nil {
		return part, nil
	}
	if err := c.closeReasoning(ir.Completed); err != nil {
		return nil, err
	}
	if c.message == nil {
		item, err := c.reader.builder.Item(c.index, jsonx.NewObject(jsonx.M("type", "message"), jsonx.M("content", jsonx.NewArray())))
		if err != nil {
			return nil, err
		}
		c.message = item
		c.parts = map[string]*ir.PartHandle{}
	}
	var initial any = ""
	if kind == "audio" {
		initial = jsonx.NewObject()
	}
	part, err := c.message.Part(typed(kind, initial))
	if err != nil {
		return nil, err
	}
	c.parts[kind] = part
	if kind != "audio" {
		c.owners[kind] = &logprobOwner{item: c.message.Index(), part: part.Index(), group: -1}
	}
	if kind == "text" {
		c.text.start = c.text.end
	}
	return part, nil
}

func (c *readChoice) readMessage(delta *jsonx.Object) error {
	for _, key := range []string{"content", "refusal"} {
		text, _ := delta.String(key)
		if text == "" {
			continue
		}
		kind := key
		if key == "content" {
			kind = "text"
		}
		part, err := c.messagePart(kind)
		if err != nil {
			return err
		}
		if err := c.appendText(key, text, &part.Handle, ir.Path{kind}); err != nil {
			return err
		}
		if kind == "text" {
			c.text.end += jsonx.UTF16Len(text)
			if c.text.index != nil {
				c.text.index.Append(text)
			}
		}
	}
	if raw := delta.Field("audio"); present(raw) {
		part, err := c.messagePart("audio")
		if err != nil {
			return err
		}
		for _, key := range []string{"data", "transcript"} {
			value, ok := object(raw).Get(key)
			if !ok {
				continue
			}
			path := ir.Path{"audio", key}
			if err := part.Ensure(path, ""); err != nil {
				return err
			}
			if err := part.Append(path, value, nil); err != nil {
				return err
			}
		}
	}
	if raw := delta.Field("annotations"); present(raw) {
		annotations, ok := raw.(*jsonx.Array)
		if !ok {
			return jsonx.TypeErrorf("annotations.map is not a function")
		}
		return c.applyAnnotations(annotations)
	}
	return nil
}

// Only the text part of the current message is still writable. Coordinates
// refer to all the text emitted for this choice, including closed messages.
type citationText struct {
	start, end int
	index      *shared.TextCoordinateIndex
}

func (c *readChoice) applyAnnotations(annotations *jsonx.Array) error {
	if c.text.index == nil {
		var text string
		if field, ok := c.state.Field("content").(*roundtrip.ReadField); ok {
			text = field.Text()
		}
		c.text.index = shared.CodePointsToUTF16(text)
	}
	length, err := c.text.index.CodePointLength()
	if err != nil {
		return err
	}
	part := c.parts["text"]
	result := jsonx.NewArray()
	for _, v := range annotations.All() {
		annotation, err := common.ReadableObject(v, "url_citation")
		if err != nil {
			return err
		}
		cite, err := common.ReadableObject(annotation.Field("url_citation"), "start_index")
		if err != nil {
			return err
		}
		start, ok := jsonx.ReadSafeInteger(cite.Field("start_index"))
		end, valid := jsonx.ReadSafeInteger(cite.Field("end_index"))
		if !ok || !valid || start < 0 || end < start {
			return jsonx.RangeErrorf("Invalid code-point range")
		}
		span, err := c.text.index.CodePointRangeToUTF16(min(length, int(start)), min(length, int(end)))
		if err != nil {
			return err
		}
		left, right := max(span.Start, c.text.start), min(span.EndExclusive, c.text.end)
		if part != nil && left < right {
			local := ir.TextRange{Start: left - c.text.start, EndExclusive: right - c.text.start}
			result.Append(jsonx.NewObject(
				jsonx.M("type", "source_citation"),
				jsonx.M("source_kind", "url"),
				jsonx.M("source", ir.Require(cite, "url")),
				jsonx.M("source_label", ir.Require(cite, "title")),
				jsonx.M("output_text_range", local.Object()),
			))
			if left != span.Start || int(end) > length {
				c.reader.Logger.Warn("Clamping ChatCompletions citation to open text", "choice", c.index, "citation", v)
			}
		} else if start != end || int(end) > length {
			c.reader.Logger.Warn("Dropping ChatCompletions citation outside open text", "choice", c.index, "citation", v)
		}
	}
	if part != nil && (result.Len() > 0 || part.Current("annotations") != jsonx.Undefined) {
		return part.Assign(ir.Path{"annotations"}, result)
	}
	return nil
}

func (c *readChoice) readLogprobs(logprobs *jsonx.Object) error {
	if err := c.choice.Ensure(ir.Path{"logprobs"}, jsonx.NewArray()); err != nil {
		return err
	}
	for _, key := range []string{"content", "refusal"} {
		tokens := array(logprobs.Field(key))
		if text, ok := logprobs.String(key); ok {
			tokens = stringElements(text)
		}
		if tokens.Len() == 0 {
			continue
		}
		kind := key
		if key == "content" {
			kind = "text"
		}
		owner := c.owners[kind]
		if owner == nil {
			return jsonx.TypeErrorf("ChatCompletions logprobs require a matching text part")
		}
		if owner.group < 0 {
			owner.group = array(c.choice.Current("logprobs")).Len()
			group := jsonx.NewObject(
				jsonx.M("scope", "text_part"),
				jsonx.M("item_index", jsonx.Int(int64(owner.item))),
				jsonx.M("content_index", jsonx.Int(int64(owner.part))),
				jsonx.M("tokens", jsonx.NewArray()),
			)
			if err := c.choice.Initialize(ir.Path{"logprobs", owner.group}, group); err != nil {
				return err
			}
		}
		for _, v := range tokens.All() {
			if err := c.choice.Assign(ir.Path{"logprobs", owner.group, "tokens", owner.next}, v); err != nil {
				return err
			}
			owner.next++
		}
	}
	return nil
}
