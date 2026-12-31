package anthropicmessages

import (
	"errors"
	"iter"
	"maps"
	"math"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
)

var knownMessageKeys = []string{
	"id", "type", "role", "content", "model", "stop_reason", "stop_details", "stop_sequence", "usage",
}

var knownMessageDeltaEventKeys = append(slices.Clone(knownMessageKeys), "delta")

// EventAccumulator reassembles the events of a stream into a response. An event
// that fails may have been applied in part; later ones are still accepted.
type EventAccumulator struct {
	started     bool
	id, model   jsonx.Value
	stopReason  jsonx.Value
	stopDetails jsonx.Value
	stopSeq     jsonx.Value
	usage       *jsonx.Object
	blocks      map[int64]*contentBlock
	extras      *jsonx.Object
}

// NewEventAccumulator returns an accumulator for one response.
func NewEventAccumulator() *EventAccumulator {
	return &EventAccumulator{blocks: map[int64]*contentBlock{}, extras: jsonx.NewObject()}
}

// Accept applies one event. Unknown events are ignored. An error event is
// returned as a [*common.EventError].
func (a *EventAccumulator) Accept(event *jsonx.Object) error {
	if event == nil {
		return jsonx.TypeErrorf("Cannot read properties of null (reading 'type')")
	}
	switch kind, _ := event.String("type"); kind {
	case "message_start":
		return a.startMessage(event)
	case "content_block_start":
		index, err := blockIndex(event, kind)
		if err != nil {
			return err
		}
		block, err := newContentBlock(event.Field("content_block"))
		if err != nil {
			return err
		}
		a.blocks[index] = block
	case "content_block_delta":
		index, err := blockIndex(event, kind)
		if err != nil {
			return err
		}
		if block := a.blocks[index]; block != nil {
			return block.applyDelta(event.Field("delta"))
		}
	case "content_block_stop":
		index, err := blockIndex(event, kind)
		if err != nil {
			return err
		}
		if block := a.blocks[index]; block != nil {
			return block.parseInput()
		}
	case "message_delta":
		return a.updateMessage(event)
	case "message_stop":
		for _, block := range a.orderedBlocks() {
			if err := block.parseInput(); err != nil {
				return err
			}
		}
	case "error":
		message := "Upstream SSE error: " + common.JSONText(event)
		if IsErrorBody(event) {
			detail, _ := event.Object("error")
			errorType, _ := detail.String("type")
			text, _ := detail.String("message")
			message = errorType + ": " + text
		}
		return &common.EventError{Message: message, Event: event}
	}
	return nil
}

func blockIndex(event *jsonx.Object, kind string) (int64, error) {
	return jsonx.RequireNonNegativeSafeInteger(event.Field("index"), "Anthropic "+kind+" index")
}

func (a *EventAccumulator) startMessage(event *jsonx.Object) error {
	message, err := common.ReadableObject(event.Field("message"), "id")
	if err != nil {
		return err
	}
	message, _ = jsvalue.OwnProperties(event.Field("message"))
	a.started = true
	a.id, a.model, a.stopDetails = message.Field("id"), message.Field("model"), message.Field("stop_details")
	usage, _ := jsvalue.OwnProperties(message.Field("usage"))
	a.usage = jsonx.NewObject()
	a.usage.Assign(usage)
	common.CaptureExtras(message, knownMessageKeys, a.extras)
	return nil
}

func (a *EventAccumulator) updateMessage(event *jsonx.Object) error {
	delta, err := common.ReadableObject(event.Field("delta"), "stop_reason")
	if err != nil {
		return err
	}
	if reason := delta.Field("stop_reason"); present(reason) {
		a.stopReason = reason
	}
	if value := event.Field("delta"); delta == nil && !jsonx.IsRawNumber(value) {
		if _, array := value.(*jsonx.Array); !array {
			return jsonx.TypeErrorf("Cannot use 'in' operator to search for 'stop_details' in %s", common.StringOf(value))
		}
	}
	if details, ok := delta.Get("stop_details"); ok {
		a.stopDetails = details
	}
	if sequence, ok := delta.Get("stop_sequence"); ok {
		a.stopSeq = sequence
	}
	deltaProperties, _ := jsvalue.OwnProperties(event.Field("delta"))
	common.CaptureExtras(deltaProperties, knownMessageKeys, a.extras)
	common.CaptureExtras(event, knownMessageDeltaEventKeys, a.extras)
	if !a.started {
		return errors.New("Messages message_delta arrived before message_start")
	}
	usage, _ := event.Object("usage")
	return a.updateUsage(usage)
}

func (a *EventAccumulator) updateUsage(delta *jsonx.Object) error {
	for _, key := range UsageDeltaKeys {
		value := delta.Field(key)
		if key == "iterations" {
			value = jsonx.Clone(value)
		}
		setPresent(a.usage, key, value)
	}
	if creation := delta.Field("cache_creation"); creation == nil {
		a.usage.Set("cache_creation", nil)
	} else if creation != jsonx.Undefined {
		counts := jsonx.NewObject(jsonx.M("cache_creation", creation))
		setPresent(counts, "cache_creation_input_tokens", a.usage.Field("cache_creation_input_tokens"))
		split, err := SplitCacheCreationTokens(counts)
		if err != nil {
			return err
		}
		a.usage.Set("cache_creation", jsonx.NewObject(
			jsonx.M("ephemeral_5m_input_tokens", jsonx.Int(split.FiveMinutes)),
			jsonx.M("ephemeral_1h_input_tokens", jsonx.Int(split.OneHour)),
		))
	}
	for _, key := range []string{"service_tier", "speed", "inference_geo"} {
		setPresent(a.usage, key, delta.Field(key))
	}
	return nil
}

// orderedBlocks returns the blocks in order of index. An index that JavaScript
// arrays do not have is left out.
func (a *EventAccumulator) orderedBlocks() []*contentBlock {
	blocks := make([]*contentBlock, 0, len(a.blocks))
	for _, index := range slices.Sorted(maps.Keys(a.blocks)) {
		if index < math.MaxUint32 {
			blocks = append(blocks, a.blocks[index])
		}
	}
	return blocks
}

// ContentBlock returns a new object with the current state of a block. The input
// of a tool call is only updated when the block stops.
func (a *EventAccumulator) ContentBlock(index int64) (*jsonx.Object, bool) {
	block := a.blocks[index]
	if block == nil {
		return nil, false
	}
	return block.snapshot(), true
}

// Result returns the response as far as it has been received. Later events
// change its usage and the citations in it, but no other part.
func (a *EventAccumulator) Result() (*jsonx.Object, error) {
	if !a.started {
		return nil, errors.New("Messages stream ended without message_start")
	}
	content := jsonx.NewArray()
	for _, block := range a.orderedBlocks() {
		content.Append(block.snapshot())
	}
	result := jsonx.NewObject(
		jsonx.M("id", a.id),
		jsonx.M("type", "message"),
		jsonx.M("role", "assistant"),
		jsonx.M("content", content),
		jsonx.M("model", a.model),
		jsonx.M("stop_reason", a.stopReason),
		jsonx.M("stop_details", a.stopDetails),
		jsonx.M("container", nil),
		jsonx.M("diagnostics", nil),
		jsonx.M("stop_sequence", a.stopSeq),
		jsonx.M("usage", a.usage),
	)
	result.Assign(a.extras)
	return result, nil
}

// Reassemble returns the response described by events. It does not require a
// message_stop event; see [CollectResult].
func Reassemble(events iter.Seq2[*jsonx.Object, error]) (*jsonx.Object, error) {
	accumulator := NewEventAccumulator()
	for event, err := range events {
		if err != nil {
			return nil, err
		}
		if err := accumulator.Accept(event); err != nil {
			return nil, err
		}
	}
	return accumulator.Result()
}
