package geminigeneratecontent

import (
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

func (c *writeChoice) emitField(kind roundtrip.FieldKind, text string, provenance *roundtrip.Provenance) (*roundtrip.EmittedField, error) {
	builder := c.writer.turns.Builder()
	field := builder.NewEmittedField(kind)
	err := provenance.Replay(text, func(s string, ids []int) error { return builder.AppendEmitted(field, s, ids) })
	return field, err
}

func (c *writeChoice) emitMedia(unit *writeUnit, media *jsonx.Object) error {
	mime, ok := media.String("media_type")
	if !ok {
		return jsonx.TypeErrorf("GenerateContent inline data requires a MIME type")
	}
	data, _ := media.String("data")
	field, err := c.emitField(roundtrip.TextField, data, &unit.data)
	if err != nil {
		return err
	}
	part := inlineBlob(data, mime)
	state := jsonx.NewObject(jsonx.M("inlineData", jsonx.NewObject(jsonx.M("data", field))))
	if transcript, ok := media.String("transcript"); ok {
		c.pending = slices.DeleteFunc(c.pending, func(p pendingText) bool { return p.unit == unit })
		field, err := c.emitField(roundtrip.TextField, transcript, &unit.transcript)
		if err != nil {
			return err
		}
		state.Set("audioTranscription", jsonx.NewObject(jsonx.M("text", field)))
		part.Set("audioTranscription", wireText(transcript))
	}
	c.lastText = nil
	c.states.Append(state)
	return c.part(part)
}

func (c *writeChoice) emitCall(unit *writeUnit, obj *jsonx.Object, text string) error {
	args, err := shared.ParseJSONObject(text, c.writer.ParseToolArguments)
	if err != nil {
		return err
	}
	call := jsonx.NewObject(jsonx.M("name", obj.Field("name")))
	if id, ok := obj.String("call_id"); ok {
		call.Set("id", id)
	}
	call.Set("args", args)
	encoded := common.JSONText(args)
	provenance := &unit.data
	if encoded != text {
		provenance = &roundtrip.Provenance{}
	}
	field, err := c.emitField(roundtrip.JSONField, encoded, provenance)
	if err != nil {
		return err
	}
	c.lastText = nil
	c.states.Append(jsonx.NewObject(jsonx.M("functionCall", jsonx.NewObject(jsonx.M("args", field)))))
	return c.part(jsonx.NewObject(jsonx.M("functionCall", call)))
}

// start and end are in the IR field, offset is in the native part, all in UTF-16.
type textSegment struct{ start, end, part, offset int }

func (s textSegment) adjacent(part, offset int) bool {
	return s.part == part && s.offset+s.end-s.start == offset
}

func (c *writeChoice) emitText(p pendingText) error {
	part := wireText(p.text)
	if p.unit.kind == "reasoning" {
		part.Set("thought", true)
		c.lastText = nil
		c.states.Append(jsonx.Undefined)
		return c.part(part)
	}
	builder := c.writer.turns.Builder()
	if c.lastText == nil {
		c.lastText = builder.NewEmittedField(roundtrip.TextField)
		c.textLength = 0
		c.states.Append(jsonx.NewObject(jsonx.M("text", c.lastText)))
	}
	if err := builder.AppendEmitted(c.lastText, p.text, p.ids); err != nil {
		return err
	}
	length := jsonx.UTF16Len(p.text)
	if p.unit.kind == "text" {
		key := p.path.Key()
		segments := c.segments[key]
		index := c.states.Len() - 1
		if n := len(segments); n > 0 && segments[n-1].adjacent(index, c.textLength) {
			segments[n-1].end = p.start + length
		} else {
			segments = append(segments, textSegment{p.start, p.start + length, index, c.textLength})
		}
		c.segments[key] = segments
	}
	c.textLength += length
	return c.part(part)
}

func (c *writeChoice) finish(reason ir.FinishReason) error {
	w := c.writer
	candidate, _ := w.native.Candidate(int64(c.index))
	content, _ := candidate.Object("content")
	parts := partsOf(content).ShallowCopy()
	turn := jsonx.NewArray(wireContent("model", parts))
	digest, err := ComputeTurnDigest(turn)
	if err != nil {
		return err
	}
	state := jsonx.NewArray(jsonx.NewObject(jsonx.M("parts", c.states)))
	data, err := w.turns.EncodeSidecar(c.index, digest, turn, state, TextPlacements(turn))
	if err != nil {
		return err
	}
	if err := c.part(SidecarPart(data)); err != nil {
		return err
	}
	choice := w.output.Value(ir.ChoicePath(c.index)).(*jsonx.Object)
	refusal, _ := choice.Object("refusal_details")
	finish := "STOP"
	switch reason {
	case ir.FinishLength:
		finish = "MAX_TOKENS"
	case ir.FinishContentFilter:
		finish = "SAFETY"
	}
	terminal := jsonx.NewObject(
		jsonx.M("finishMessage", nonNull(refusal, "explanation")),
		jsonx.M("index", jsonx.Int(int64(c.index))),
		jsonx.M("finishReason", finish),
	)
	metadata, err := c.grounding(choice, parts)
	if err != nil {
		return err
	}
	if metadata != nil {
		terminal.Set("groundingMetadata", metadata)
	}
	if groups, ok := choice.Array("logprobs"); ok {
		probs, err := logprobsResult(groups)
		if err != nil {
			return err
		}
		terminal.Set("logprobsResult", probs)
	}
	return w.emit("candidates", jsonx.NewArray(terminal), false)
}

func wireToken(token *jsonx.Object) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("token", token.Field("token")), jsonx.M("logProbability", token.Field("logprob")))
}

func logprobsResult(groups *jsonx.Array) (*jsonx.Object, error) {
	chosen, top := jsonx.NewArray(), jsonx.NewArray()
	for _, group := range groups.All() {
		tokens, _ := group.(*jsonx.Object).Array("tokens")
		for _, v := range tokens.All() {
			token, err := common.ReadableObject(v, "token")
			if err != nil {
				return nil, err
			}
			chosen.Append(wireToken(token))
		}
	}
	for _, group := range groups.All() {
		tokens, _ := group.(*jsonx.Object).Array("tokens")
		for _, v := range tokens.All() {
			token, _ := v.(*jsonx.Object)
			candidates := jsonx.NewArray()
			alternatives, ok := token.Array("top_logprobs")
			if !ok && nonNull(token, "top_logprobs") != jsonx.Undefined {
				return nil, jsonx.TypeErrorf("(token.top_logprobs ?? []).map is not a function")
			}
			for _, alt := range alternatives.All() {
				other, err := common.ReadableObject(alt, "token")
				if err != nil {
					return nil, err
				}
				candidates.Append(wireToken(other))
			}
			top.Append(jsonx.NewObject(jsonx.M("candidates", candidates)))
		}
	}
	return jsonx.NewObject(jsonx.M("chosenCandidates", chosen), jsonx.M("topCandidates", top)), nil
}
