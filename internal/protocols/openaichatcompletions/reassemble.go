package openaichatcompletions

import (
	"errors"
	"iter"
	"maps"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaicommon"
)

// Members that are not listed here are accumulated by [common.CaptureExtras].
var (
	knownChunkKeys = []string{
		"id", "object", "created", "model", "choices", "usage", "system_fingerprint", "service_tier",
	}
	knownChoiceKeys = []string{"index", "delta", "finish_reason", "logprobs"}
	knownDeltaKeys  = []string{
		"audio", "function_call", "content", "role", "reasoning_text", "reasoning_content", "reasoning", "reasoning_opaque", "reasoning_items",
		"reasoning_details", "thinking_blocks", "refusal", "tool_calls",
	}
	knownToolCallKeys = []string{"index", "id", "type", "function", "custom"}
)

// EventAccumulator reassembles the chunks of a stream into a response. It must
// not be used further after Accept has failed.
type EventAccumulator struct {
	envelope          openaicommon.Envelope
	systemFingerprint string
	serviceTier       string
	choices           map[int64]*choice
	extras            *jsonx.Object
}

// NewEventAccumulator returns an accumulator for one response.
func NewEventAccumulator() *EventAccumulator {
	return &EventAccumulator{choices: map[int64]*choice{}, extras: jsonx.NewObject()}
}

// Accept applies one chunk.
func (a *EventAccumulator) Accept(chunk *jsonx.Object) error {
	if message, ok := common.OpenAIErrorPayloadMessage(chunk); ok {
		return errors.New("Upstream OpenAI Chat Completions SSE error: " + message)
	}
	a.envelope.Accept(chunk)
	if text, _ := chunk.String("system_fingerprint"); a.systemFingerprint == "" {
		a.systemFingerprint = text
	}
	if text, _ := chunk.String("service_tier"); a.serviceTier == "" {
		a.serviceTier = text
	}
	common.CaptureExtras(chunk, knownChunkKeys, a.extras)
	fragments, ok := elements(chunk.Field("choices"))
	if !ok {
		return jsonx.TypeErrorf("chunk.choices is not iterable")
	}
	for _, value := range fragments {
		fragment, index, err := indexed(value, "Chat Completions choice index")
		if err != nil {
			return err
		}
		if a.choices[index] == nil {
			a.choices[index] = newChoice()
		}
		if err := a.choices[index].accept(fragment); err != nil {
			return err
		}
	}
	return nil
}

// Result returns the response as far as it has been received. It fails if the
// data of an audio response is not complete.
func (a *EventAccumulator) Result() (*jsonx.Object, error) {
	choices := jsonx.NewArray()
	for _, index := range slices.Sorted(maps.Keys(a.choices)) {
		result, err := a.choices[index].result(index)
		if err != nil {
			return nil, err
		}
		choices.Append(result)
	}
	result := a.envelope.Result("chat.completion", choices)
	if a.systemFingerprint != "" {
		result.Set("system_fingerprint", a.systemFingerprint)
	}
	if a.serviceTier != "" {
		result.Set("service_tier", a.serviceTier)
	}
	result.Set("usage", a.envelope.Usage())
	result.Assign(a.extras)
	return result, nil
}

// Reassemble returns the response described by chunks.
func Reassemble(chunks iter.Seq2[*jsonx.Object, error]) (*jsonx.Object, error) {
	accumulator := NewEventAccumulator()
	for chunk, err := range chunks {
		if err != nil {
			return nil, err
		}
		if err := accumulator.Accept(chunk); err != nil {
			return nil, err
		}
	}
	return accumulator.Result()
}

// elements returns what JavaScript iterates over in value: the elements of an
// array or the code points of a string. ok is false if it is not iterable.
func elements(value jsonx.Value) (items []jsonx.Value, ok bool) {
	switch value := value.(type) {
	case *jsonx.Array:
		return value.Items(), true
	case string:
		for value != "" {
			var character string
			character, value = jsonx.CutUTF16(value, 1)
			items = append(items, character)
		}
		return items, true
	}
	return nil, false
}

// indexed returns an element of a list of fragments and its index member.
func indexed(value jsonx.Value, label string) (*jsonx.Object, int64, error) {
	fragment, err := common.ReadableObject(value, "index")
	if err != nil {
		return nil, 0, err
	}
	index, err := jsonx.RequireNonNegativeSafeInteger(fragment.Field("index"), label)
	return fragment, index, err
}

// choice is a choice that is being received. Fields that are nil have not
// occurred.
type choice struct {
	content          common.TextAccumulator
	reasoningText    common.TextAccumulator
	reasoningContent common.TextAccumulator
	reasoning        common.TextAccumulator
	refusal          *common.TextAccumulator
	reasoningOpaque  *string
	reasoningItems   *jsonx.Array
	reasoningDetails jsonx.Value
	thinkingBlocks   jsonx.Value
	functionCall     *functionCall
	toolCalls        map[int64]*toolCall
	audio            *audio
	logprobs         *jsonx.Object
	finishReason     string
	messageExtras    *jsonx.Object
	extras           *jsonx.Object
}

func newChoice() *choice {
	return &choice{
		reasoningItems: jsonx.NewArray(),
		toolCalls:      map[int64]*toolCall{}, finishReason: "stop",
		messageExtras: jsonx.NewObject(), extras: jsonx.NewObject(),
	}
}

func (c *choice) accept(fragment *jsonx.Object) error {
	common.CaptureExtras(fragment, knownChoiceKeys, c.extras)
	delta, ok := jsvalue.OwnProperties(fragment.Field("delta"))
	if !ok {
		return jsonx.TypeErrorf("Cannot convert undefined or null to object")
	}
	common.CaptureExtras(delta, knownDeltaKeys, c.messageExtras)
	if text, ok := delta.String("content"); ok {
		c.content.Append(text)
	}
	if text, ok := delta.String("reasoning_text"); ok {
		c.reasoningText.Append(text)
	}
	if text, ok := delta.String("reasoning_content"); ok {
		c.reasoningContent.Append(text)
	}
	if text, ok := delta.String("reasoning"); ok {
		c.reasoning.Append(text)
	}
	if text, ok := delta.String("reasoning_opaque"); ok {
		c.reasoningOpaque = &text
	}
	if text, ok := delta.String("refusal"); ok {
		if c.refusal == nil {
			c.refusal = &common.TextAccumulator{}
		}
		c.refusal.Append(text)
	}
	if items, ok := delta.Array("reasoning_items"); ok {
		c.reasoningItems.Append(items.Items()...)
	}
	if details, _ := delta.Get("reasoning_details"); details != nil && details != jsonx.Undefined {
		c.reasoningDetails = accumulateReasoningDetails(c.reasoningDetails, details)
	}
	if blocks, _ := delta.Get("thinking_blocks"); blocks != nil && blocks != jsonx.Undefined {
		c.thinkingBlocks = accumulateReasoningBlocks(c.thinkingBlocks, blocks, true)
	}
	if value, _ := delta.Get("function_call"); value != nil && value != jsonx.Undefined {
		if err := c.acceptFunctionCall(value); err != nil {
			return err
		}
	}
	if logprobs, _ := fragment.Get("logprobs"); logprobs != nil && logprobs != jsonx.Undefined {
		if err := c.acceptLogprobs(logprobs); err != nil {
			return err
		}
	}
	if err := c.acceptToolCalls(delta.Field("tool_calls")); err != nil {
		return err
	}
	if value, _ := delta.Get("audio"); value != nil && value != jsonx.Undefined {
		if c.audio == nil {
			c.audio = &audio{members: jsonx.NewObject()}
		}
		if err := c.audio.accept(value); err != nil {
			return err
		}
	}
	if reason := fragment.Field("finish_reason"); IsTerminalFinishReason(reason) {
		c.finishReason = reason.(string)
	}
	return nil
}

func (c *choice) acceptLogprobs(value jsonx.Value) error {
	if c.logprobs == nil {
		c.logprobs = jsonx.NewObject(jsonx.M("content", nil), jsonx.M("refusal", nil))
	}
	logprobs, _ := value.(*jsonx.Object)
	for _, key := range []string{"content", "refusal"} {
		incoming, _ := logprobs.Get(key)
		if incoming == nil || incoming == jsonx.Undefined {
			continue
		}
		existing, _ := c.logprobs.Array(key)
		if existing == nil {
			existing = jsonx.NewArray()
			c.logprobs.Set(key, existing)
		}
		tokens, ok := elements(incoming)
		if !ok {
			return jsonx.TypeErrorf("Spread syntax requires ...iterable[Symbol.iterator] to be a function")
		}
		existing.Append(tokens...)
	}
	return nil
}

func (c *choice) result(index int64) (*jsonx.Object, error) {
	message := jsonx.NewObject(jsonx.M("role", "assistant"), jsonx.M("content", nil), jsonx.M("refusal", nil))
	if text := c.content.String(); text != "" {
		message.Set("content", text)
	}
	if c.refusal != nil {
		message.Set("refusal", c.refusal.String())
	}
	if c.audio != nil {
		result, err := c.audio.result()
		if err != nil {
			return nil, err
		}
		message.Set("audio", result)
	}
	if c.functionCall != nil {
		message.Set("function_call", c.functionCall.object)
	}
	if len(c.toolCalls) > 0 {
		calls := jsonx.NewArray()
		for _, index := range slices.Sorted(maps.Keys(c.toolCalls)) {
			calls.Append(c.toolCalls[index].result())
		}
		message.Set("tool_calls", calls)
	}
	if text := c.reasoningText.String(); text != "" {
		message.Set("reasoning_text", text)
	}
	if text := c.reasoningContent.String(); text != "" {
		message.Set("reasoning_content", text)
	}
	if text := c.reasoning.String(); text != "" {
		message.Set("reasoning", text)
	}
	if c.reasoningOpaque != nil {
		message.Set("reasoning_opaque", *c.reasoningOpaque)
	}
	if c.reasoningItems.Len() > 0 {
		message.Set("reasoning_items", c.reasoningItems)
	}
	if c.reasoningDetails != nil {
		message.Set("reasoning_details", c.reasoningDetails)
	}
	if c.thinkingBlocks != nil {
		message.Set("thinking_blocks", c.thinkingBlocks)
	}
	message.Assign(c.messageExtras)

	result := jsonx.NewObject(jsonx.M("index", jsonx.Int(index)), jsonx.M("logprobs", nil))
	if c.logprobs != nil {
		result.Set("logprobs", c.logprobs)
	}
	result.Set("message", message)
	result.Set("finish_reason", c.finishReason)
	result.Assign(c.extras)
	return result, nil
}

// functionCall is a call in the deprecated form.
type functionCall struct {
	object    *jsonx.Object
	arguments common.TextAccumulator
}

func (c *choice) acceptFunctionCall(value jsonx.Value) error {
	if c.functionCall == nil {
		c.functionCall = &functionCall{object: jsonx.NewObject(jsonx.M("name", ""), jsonx.M("arguments", ""))}
	}
	fragment, err := common.ReadableObject(value, "name")
	if err != nil {
		return err
	}
	if name, ok := fragment.Get("name"); ok && name != jsonx.Undefined {
		c.functionCall.object.Set("name", name)
	}
	if err := appendMember(&c.functionCall.arguments, fragment, "arguments"); err != nil {
		return err
	}
	if fragment.Has("arguments") {
		c.functionCall.object.Set("arguments", c.functionCall.arguments.String())
	}
	return nil
}

// appendMember appends the text of a member if it exists. Like JavaScript
// concatenation it makes "null" of null and fails for raw numbers.
func appendMember(text *common.TextAccumulator, fragment *jsonx.Object, key string) error {
	value, ok := fragment.Get(key)
	if !ok || value == jsonx.Undefined {
		return nil
	}
	addition, err := common.ToString(value)
	if err != nil {
		return err
	}
	text.Append(addition)
	return nil
}

// audio keeps its members in order of arrival. The object is shared with the
// results that contain it, as in the reference implementation.
type audio struct {
	members          *jsonx.Object
	data, transcript common.TextAccumulator
}

func (a *audio) accept(value jsonx.Value) error {
	fragment, _ := value.(*jsonx.Object)
	for _, key := range []string{"id", "expires_at"} {
		if value, ok := fragment.Get(key); ok && value != jsonx.Undefined {
			a.members.Set(key, value)
		}
	}
	if value, ok := fragment.Get("data"); ok && value != jsonx.Undefined {
		if err := appendMember(&a.data, fragment, "data"); err != nil {
			return err
		}
		a.members.Set("data", a.data.String())
	}
	if value, ok := fragment.Get("transcript"); ok && value != jsonx.Undefined {
		if err := appendMember(&a.transcript, fragment, "transcript"); err != nil {
			return err
		}
		a.members.Set("transcript", a.transcript.String())
	}
	return nil
}

func (a *audio) result() (*jsonx.Object, error) {
	for _, key := range []string{"id", "data", "transcript", "expires_at"} {
		if !a.members.Has(key) {
			return nil, jsonx.TypeErrorf("Upstream Chat Completions audio ended without its complete metadata.")
		}
	}
	return a.members, nil
}
