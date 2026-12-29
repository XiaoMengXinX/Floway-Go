package openaichatcompletions

import (
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaichatcompletions"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
)

// ReadOptions describes the tool names and argument envelopes used by the upstream request.
type ReadOptions struct {
	OriginalToolNames          map[string]composition.ToolIdentity
	EnvelopedFunctionToolNames composition.NameSet
	Logger                     *slog.Logger
}

type eventReader struct {
	ReadOptions
	builder             *ir.Builder
	turns               roundtrip.TurnReader
	started, incomplete bool
	choices             map[int]*readChoice
	order               []*readChoice
}

type readChoice struct {
	reader             *eventReader
	index              int
	acc                *wire.EventAccumulator
	state              *jsonx.Object
	ended              bool
	choice             *ir.ChoiceHandle
	reasoningField     string
	reasoning, message *ir.ItemHandle
	parts              map[string]*ir.PartHandle
	owners             map[string]*logprobOwner
	text               citationText
	tools              map[int]*readTool
	toolOrder          []*readTool
	current            *readTool
}

// ReadEvents drains the IR builder once per complete upstream frame.
func ReadEvents(frames composition.Frames, turns roundtrip.TurnReader, options ReadOptions) composition.Records {
	return func(yield func(ir.Record, error) bool) {
		r := eventReader{ReadOptions: options, turns: turns, builder: ir.NewBuilder(), choices: map[int]*readChoice{}}
		if r.Logger == nil {
			r.Logger = slog.Default()
		}
		drain := func(err error) bool {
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
				break
			}
			chunk := frame.Event
			if failure := chunk.Field("error"); present(failure) && failure != "" {
				drain(r.builder.Event(ir.Failure{Error: ErrorFromEvent(failure)}))
				return
			}
			if chunk.Has("choices") && !drain(r.readChunk(chunk)) {
				return
			}
		}
		drain(r.finish())
	}
}

func (r *eventReader) finish() error {
	if !r.started {
		return errors.New("ChatCompletions stream ended without a response")
	}
	for _, c := range r.order {
		if !c.ended {
			return fmt.Errorf("ChatCompletions choice %d ended without finish_reason", c.index)
		}
	}
	status := ir.Completed
	if r.incomplete {
		status = ir.Incomplete
	}
	return r.builder.Event(ir.Finish{Status: status})
}

func (r *eventReader) readChunk(chunk *jsonx.Object) error {
	model, _ := chunk.String("model")
	if model != "" {
		if err := r.builder.Assign(ir.Path{"model"}, model); err != nil {
			return err
		}
	}
	if tier, ok := chunk.String("service_tier"); ok {
		if err := r.builder.Assign(ir.Path{"service_tier"}, tier); err != nil {
			return err
		}
	}
	if raw := chunk.Field("usage"); present(raw) {
		usage, err := UsageToIR(object(raw))
		if err != nil {
			return err
		}
		if !r.started && model == "" {
			return jsonx.TypeErrorf("ChatCompletions usage arrived before a non-empty model")
		}
		if err := r.builder.Usage(usage); err != nil {
			return err
		}
	}
	if !r.started && model != "" {
		start := ir.Start{}
		if id, _ := chunk.String("id"); id != "" {
			start.ID = &id
		}
		if created, ok := jsonx.ReadSafeInteger(chunk.Field("created")); ok {
			start.Created = &created
		}
		if err := r.builder.Event(start); err != nil {
			return err
		}
		r.started = true
	}
	entries, ok := chunk.Array("choices")
	if !ok {
		if s, ok := chunk.String("choices"); ok {
			if s == "" {
				return nil
			}
			return r.readChoice(s)
		}
		return jsonx.TypeErrorf("chunk.choices is not iterable")
	}
	for _, value := range entries.All() {
		if err := r.readChoice(value); err != nil {
			return err
		}
	}
	return nil
}

func reasoningField(delta *jsonx.Object) string {
	for _, key := range reasoningFields {
		if _, ok := delta.String(key); ok {
			return key
		}
	}
	return ""
}

func nonempty(o *jsonx.Object, key string) bool { s, _ := o.String(key); return s != "" }
func hasToolCallContent(call *jsonx.Object) bool {
	fn := call
	if v := call.Field("custom"); present(v) {
		fn = object(v)
	} else if v := call.Field("function"); present(v) {
		fn = object(v)
	}
	return nonempty(call, "id") || nonempty(fn, "name") || nonempty(fn, "arguments") || nonempty(fn, "input")
}

func hasDeltaContent(delta *jsonx.Object) (bool, error) {
	if key := reasoningField(delta); key != "" && nonempty(delta, key) {
		return true, nil
	}
	if nonempty(delta, "content") || nonempty(delta, "refusal") || present(delta.Field("audio")) || array(delta.Field("annotations")).Len() > 0 {
		return true, nil
	}
	for _, raw := range array(delta.Field("tool_calls")).All() {
		call, err := common.ReadableObject(raw, "custom")
		if err != nil {
			return false, err
		}
		if hasToolCallContent(call) {
			return true, nil
		}
	}
	if raw, ok := delta.Get("function_call"); ok {
		call, err := common.ReadableObject(raw, "custom")
		return hasToolCallContent(call), err
	}
	return false, nil
}

func hasLogprobContent(logprobs *jsonx.Object) bool {
	for _, key := range []string{"content", "refusal"} {
		if array(logprobs.Field(key)).Len() > 0 || nonempty(logprobs, key) {
			return true
		}
	}
	return false
}

func (r *eventReader) readChoice(raw any) error {
	entry, err := common.ReadableObject(raw, "index")
	if err != nil {
		return err
	}
	n, err := jsonx.RequireNonNegativeSafeInteger(entry.Field("index"), "ChatCompletions choice index")
	if err != nil {
		return err
	}
	index := int(n)
	delta, ok := entry.Object("delta")
	logprobs := object(entry.Field("logprobs"))
	content, err := hasDeltaContent(delta)
	if err != nil {
		return err
	}
	content = content || hasLogprobContent(logprobs)
	c := r.choices[index]
	if c != nil && c.ended {
		if content {
			r.Logger.Warn("Ignoring ChatCompletions content for a closed choice", "choice", index)
		}
		return nil
	}
	if !ok {
		if present(entry.Field("delta")) {
			return jsonx.TypeErrorf("ChatCompletions choice delta must be an object")
		}
		delta = jsonx.NewObject()
		entry = entry.ShallowCopy()
		entry.Set("delta", delta)
	}
	if c == nil {
		c = &readChoice{reader: r, index: index, acc: wire.NewEventAccumulator(), state: jsonx.NewObject(), owners: map[string]*logprobOwner{}, tools: map[int]*readTool{}}
		r.choices[index] = c
		r.order = append(r.order, c)
	}
	if err := c.acc.Accept(jsonx.NewObject(jsonx.M("choices", jsonx.NewArray(entry)))); err != nil {
		return err
	}
	if c.reasoningField == "" {
		c.reasoningField = reasoningField(delta)
	}
	reason, _ := entry.String("finish_reason")
	terminal := wire.IsTerminalFinishReason(reason)
	if !content && !terminal {
		return nil
	}
	if !r.started {
		return jsonx.TypeErrorf("ChatCompletions content arrived before a non-empty model")
	}
	c.choice, err = r.builder.Choice(index)
	if err != nil {
		return err
	}
	if err := c.readReasoning(delta); err != nil {
		return err
	}
	if err := c.readMessage(delta); err != nil {
		return err
	}
	if present(entry.Field("logprobs")) {
		if err := c.readLogprobs(logprobs); err != nil {
			return err
		}
	}
	for _, v := range array(delta.Field("tool_calls")).All() {
		call := object(v)
		ordinal, err := jsonx.RequireSafeInteger(call.Field("index"), "ChatCompletions tool call index")
		if err != nil {
			return err
		}
		if err := c.readToolCall(int(ordinal), call); err != nil {
			return err
		}
	}
	if delta.Has("function_call") {
		if err := c.readToolCall(-1, typed("function", delta.Field("function_call"))); err != nil {
			return err
		}
	}
	if terminal {
		return c.end(reason)
	}
	return nil
}

func accumulatedMessage(acc *wire.EventAccumulator, index int) (*jsonx.Object, error) {
	result, err := acc.Result()
	if err != nil {
		return nil, err
	}
	choices, _ := result.Array("choices")
	if choices.Len() == 0 {
		return nil, fmt.Errorf("Missing Chat Completions choice %d at choice_end", index)
	}
	return object(object(choices.At(0)).Field("message")), nil
}

func (c *readChoice) end(reason string) error {
	status := ir.Completed
	if reason == "length" {
		status = ir.Incomplete
		c.reader.incomplete = true
	}
	if err := c.closeMessage(status); err != nil {
		return err
	}
	for _, tool := range c.toolOrder {
		if err := tool.close(status); err != nil {
			return err
		}
	}
	if err := c.closeReasoning(status); err != nil {
		return err
	}
	message, err := accumulatedMessage(c.acc, c.index)
	if err != nil {
		return err
	}
	if states, ok := c.state.Array("tool_calls"); ok {
		for _, i := range slices.Sorted(maps.Keys(c.tools)) {
			if i >= 0 {
				states.Append(c.tools[i].fieldState())
			}
		}
	}
	turn, state := ToInputAssistantTurn(message, c.state)
	c.reader.turns.OnAssistantTurn(c.index, turn, state)
	if reason == "function_call" {
		reason = "tool_calls"
	}
	if err := c.choice.End(ir.FinishReason(reason)); err != nil {
		return err
	}
	c.ended = true
	return nil
}
