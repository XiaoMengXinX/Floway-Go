package geminigeneratecontent

import (
	"errors"
	"log/slog"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/geminigeneratecontent"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
)

type eventReader struct {
	ReadContext
	turns   roundtrip.TurnReader
	builder *ir.Builder
	choices map[int64]*readChoice
	started bool
}

type readChoice struct {
	*ir.ChoiceHandle
	reader             *eventReader
	native             *wire.PartList
	states             *jsonx.Array
	reason             ir.FinishReason
	hasCalls, thought  bool
	logical, tokens    int
	reasoning, message *ir.ItemHandle
	text               *textRun
	runs               []*textRun
}

func (ctx ReadContext) ReadEvents(frames composition.Frames, turns roundtrip.TurnReader) composition.Records {
	if ctx.Logger == nil {
		ctx.Logger = slog.Default()
	}
	return func(yield func(ir.Record, error) bool) {
		r := &eventReader{ReadContext: ctx, turns: turns, builder: ir.NewBuilder(), choices: map[int64]*readChoice{}}
		flush := func(err error) bool {
			if err != nil {
				yield(nil, err)
				return false
			}
			for _, record := range r.builder.Drain() {
				if !yield(record, nil) {
					return false
				}
			}
			return true
		}
		for frame, err := range frames {
			if err != nil {
				yield(nil, err)
				return
			}
			if frame.Done {
				flush(r.finish())
				return
			}
			stop, err := r.read(frame.Event)
			if !flush(err) || stop {
				return
			}
		}
		flush(r.finish())
	}
}

func (r *eventReader) finish() error {
	if len(r.choices) == 0 {
		return errors.New(wire.MissingTerminalMessage)
	}
	status := ir.Completed
	for _, choice := range r.choices {
		if choice.reason == "" {
			return errors.New(wire.MissingTerminalMessage)
		}
		if choice.reason == ir.FinishLength {
			status = ir.Incomplete
		}
	}
	return r.builder.Event(ir.Finish{Status: status})
}

func (r *eventReader) metadata(event *jsonx.Object) error {
	model, _ := event.String("modelVersion")
	if model == "" && !r.started {
		model = r.FallbackModel
		if model == "" {
			return jsonx.TypeErrorf("Gemini GenerateContent stream arrived before a non-empty model")
		}
	}
	if model != "" {
		if err := r.builder.Assign(ir.Path{"model"}, model); err != nil {
			return err
		}
	}
	if nonNull(event, "usageMetadata") != jsonx.Undefined {
		usage, _ := event.Object("usageMetadata")
		counts, err := UsageToIR(usage)
		if err != nil {
			return err
		}
		if err = r.builder.Usage(counts); err != nil {
			return err
		}
		if tier, ok := usage.String("serviceTier"); ok {
			if err = r.builder.Assign(ir.Path{"service_tier"}, ServiceTierToIR(tier)); err != nil {
				return err
			}
		}
	}
	if !r.started {
		start := ir.Start{}
		if id, _ := event.String("responseId"); id != "" {
			start.ID = &id
		}
		r.started = true
		return r.builder.Event(start)
	}
	return nil
}

func (r *eventReader) read(event *jsonx.Object) (bool, error) {
	if wire.IsErrorEvent(event) {
		return true, r.builder.Event(ir.Failure{Error: ErrorFromEvent(event)})
	}
	if err := r.metadata(event); err != nil {
		return false, err
	}
	feedback, _ := event.Object("promptFeedback")
	if reason := feedback.Field("blockReason"); wire.IsPromptBlockReason(reason) {
		choice, err := r.choice(0)
		if err != nil {
			return false, err
		}
		message, _ := feedback.Get("blockReasonMessage")
		if err = choice.refuse(reason, message); err != nil {
			return false, err
		}
		return true, r.finish()
	}
	candidates, err := iterable(event.Field("candidates"), "")
	if err != nil {
		return false, err
	}
	for _, v := range candidates.All() {
		candidate, err := common.ReadableObject(v, "index")
		if err != nil {
			return false, err
		}
		if stop, err := r.candidate(candidate); stop || err != nil {
			return stop, err
		}
	}
	return false, nil
}

func (r *eventReader) choice(index int64) (*readChoice, error) {
	if c := r.choices[index]; c != nil {
		return c, nil
	}
	handle, err := r.builder.Choice(len(r.choices))
	if err != nil {
		return nil, err
	}
	c := &readChoice{ChoiceHandle: handle, reader: r, native: wire.NewPartList(jsonx.NewArray()), states: jsonx.NewArray()}
	r.choices[index] = c
	return c, nil
}

func failedReason(reason string) bool {
	switch reason {
	case "MALFORMED_FUNCTION_CALL", "UNEXPECTED_TOOL_CALL", "TOO_MANY_TOOL_CALLS", "MISSING_THOUGHT_SIGNATURE", "MALFORMED_RESPONSE":
		return true
	}
	return false
}

func mapFinishReason(reason string, calls bool) ir.FinishReason {
	switch reason {
	case "MAX_TOKENS":
		return ir.FinishLength
	case "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII", "IMAGE_SAFETY", "IMAGE_PROHIBITED_CONTENT", "IMAGE_RECITATION":
		return ir.FinishContentFilter
	case "STOP":
		if calls {
			return ir.FinishToolCalls
		}
	}
	return ir.FinishStop
}

func (r *eventReader) candidate(candidate *jsonx.Object) (bool, error) {
	var index int64
	if v := candidate.Field("index"); v != jsonx.Undefined {
		n, err := jsonx.RequireNonNegativeSafeInteger(v, "Gemini candidate index")
		if err != nil {
			return false, err
		}
		index = n
	}
	reason, _ := candidate.String("finishReason")
	failed := failedReason(reason)
	fail := func() error {
		message := "GenerateContent ended the response with " + reason
		if detail := candidate.Field("finishMessage"); detail != jsonx.Undefined && detail != "" {
			text, err := common.ToString(detail)
			if err != nil {
				return err
			}
			message += ": " + text
		}
		return r.builder.Event(ir.Failure{Error: jsonx.NewObject(
			jsonx.M("message", message),
			jsonx.M("type", "api_error"),
			jsonx.M("code", reason),
		)})
	}
	content, _ := candidate.Object("content")
	parts, err := iterable(content.Field("parts"), "parts")
	if err != nil {
		return false, err
	}
	if failed && parts.Len() == 0 && r.choices[index] == nil {
		return true, fail()
	}
	choice, err := r.choice(index)
	if err != nil {
		return false, err
	}
	for _, value := range parts.All() {
		if err := choice.readPart(value); err != nil {
			return false, err
		}
	}
	if value := candidate.Field("groundingMetadata"); value != jsonx.Undefined {
		grounding, err := common.ReadableObject(value, "groundingChunks")
		if err != nil {
			return false, err
		}
		if err := choice.applyGroundingMetadata(grounding); err != nil {
			return false, err
		}
	}
	if probs, ok := candidate.Object("logprobsResult"); ok {
		if err := choice.readLogprobs(probs); err != nil {
			return false, err
		}
	}
	if failed {
		return true, fail()
	}
	if !wire.IsTerminalFinishReason(reason) {
		return false, nil
	}
	finish := mapFinishReason(reason, choice.hasCalls)
	if finish == ir.FinishContentFilter {
		explanation, _ := candidate.Get("finishMessage")
		return false, choice.refuse(reason, explanation)
	}
	return false, choice.end(finish)
}

func (c *readChoice) refuse(reason, message jsonx.Value) error {
	if err := c.Assign(ir.Path{"refusal_details"}, jsonx.NewObject(
		jsonx.M("category", reason),
		jsonx.M("explanation", message),
	)); err != nil {
		return err
	}
	return c.end(ir.FinishContentFilter)
}

func (c *readChoice) end(reason ir.FinishReason) error {
	c.reason = reason
	status := ir.Completed
	if reason == ir.FinishLength {
		status = ir.Incomplete
	}
	if err := c.endItem(status); err != nil {
		return err
	}
	// A late delta may extend the final plain text part before the IR rejects it.
	parts := c.native.Array().ShallowCopy()
	if last := parts.Len() - 1; last >= 0 {
		part := parts.At(last).(*jsonx.Object)
		if part.Has("text") {
			parts.Set(last, part.ShallowCopy())
		}
	}
	turn := jsonx.NewArray(wireContent("model", parts))
	state := jsonx.NewArray(jsonx.NewObject(jsonx.M("parts", c.states.ShallowCopy())))
	c.reader.turns.OnAssistantTurn(c.Index(), turn, state)
	return c.End(reason)
}

func tokenFromWire(value jsonx.Value) (*jsonx.Object, error) {
	candidate, err := common.ReadableObject(value, "token")
	if err != nil {
		return nil, err
	}
	token, ok := candidate.String("token")
	prob, number := candidate.Number("logProbability")
	if !ok || !number {
		return nil, nil
	}
	return jsonx.NewObject(jsonx.M("token", token), jsonx.M("logprob", prob)), nil
}

func (c *readChoice) readLogprobs(probs *jsonx.Object) error {
	chosen := probs.Field("chosenCandidates")
	if chosen == nil {
		return jsonx.TypeErrorf("Cannot read properties of null (reading 'length')")
	}
	if _, ok := chosen.(string); ok {
		return nil
	}
	length, err := sequenceLength(chosen)
	if err != nil {
		return err
	}
	top := probs.Field("topCandidates")
	for i := 0; float64(i) < length; i++ {
		token, err := tokenFromWire(ir.ValueAt(chosen, ir.Path{i}))
		if err != nil {
			return err
		}
		if token == nil {
			continue
		}
		if group, ok := ir.ValueAt(top, ir.Path{i}).(*jsonx.Object); ok {
			candidates, ok := group.Array("candidates")
			if !ok && nonNull(group, "candidates") != jsonx.Undefined {
				return jsonx.TypeErrorf("top[i]?.candidates?.flatMap is not a function")
			}
			list := jsonx.NewArray()
			for _, value := range candidates.All() {
				other, err := tokenFromWire(value)
				if err != nil {
					return err
				}
				if other != nil {
					list.Append(other)
				}
			}
			if list.Len() > 0 {
				token.Set("top_logprobs", list)
			}
		}
		if c.tokens == 0 {
			if err := c.Initialize(ir.Path{"logprobs"}, jsonx.NewArray()); err != nil {
				return err
			}
			if err := c.Initialize(ir.Path{"logprobs", 0}, jsonx.NewObject(
				jsonx.M("scope", "choice"),
				jsonx.M("tokens", jsonx.NewArray()),
			)); err != nil {
				return err
			}
		}
		if err := c.Assign(ir.Path{"logprobs", 0, "tokens", c.tokens}, token); err != nil {
			return err
		}
		c.tokens++
	}
	return nil
}
