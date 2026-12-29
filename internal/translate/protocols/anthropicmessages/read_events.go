package anthropicmessages

import (
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/anthropicmessages"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

type readContext struct {
	names     composition.ToolNames
	enveloped composition.NameSet
	logger    *slog.Logger
}

type messageReader struct {
	readContext
	turns  roundtrip.TurnReader
	native *wire.EventAccumulator
	output *ir.Builder
	choice *ir.ChoiceHandle
	reason ir.FinishReason
	counts inputCounts
	blocks map[int64]*readBlock
}

func readEvents(frames composition.Frames, ctx readContext, turns roundtrip.TurnReader) composition.Records {
	if ctx.logger == nil {
		ctx.logger = slog.Default()
	}
	return func(yield func(ir.Record, error) bool) {
		r := messageReader{readContext: ctx, turns: turns, native: wire.NewEventAccumulator(), output: ir.NewBuilder(), reason: ir.FinishStop, blocks: make(map[int64]*readBlock)}
		for frame, err := range frames {
			if err != nil {
				yield(nil, err)
				return
			}
			if frame.Done {
				yield(nil, errors.New("Messages done arrived without message_stop"))
				return
			}
			kind, _ := frame.Event.String("type")
			if err := r.accept(kind, frame.Event); err != nil {
				yield(nil, err)
				return
			}
			// A frame commits all of its writes together, including its usage updates.
			for _, record := range r.output.Drain() {
				if !yield(record, nil) {
					return
				}
			}
			if kind == "message_stop" || kind == "error" {
				return
			}
		}
		yield(nil, errors.New("Messages stream ended without message_stop"))
	}
}

func (r *messageReader) accept(kind string, event *jsonx.Object) error {
	if kind == "error" {
		return r.output.Event(ir.Failure{Error: readErrorEvent(event)})
	}
	if kind == "message_delta" {
		switch delta := event.Field("delta"); delta.(type) {
		case string, bool, jsonx.Number:
			if !jsonx.IsRawNumber(delta) {
				return jsonx.TypeErrorf("Cannot use 'in' operator to search for 'stop_details' in %s", common.StringOf(delta))
			}
		}
	}
	if err := r.native.Accept(event); err != nil {
		return err
	}
	index, _ := jsonx.ReadSafeInteger(event.Field("index"))
	switch kind {
	case "ping":
		return r.output.Event(ir.Ping{})
	case "message_start":
		if r.choice != nil {
			return errors.New("Duplicate Messages message_start")
		}
		message, _ := event.Object("message")
		id, ok := message.String("id")
		if !ok {
			return jsonx.TypeErrorf("Messages message_start requires an id")
		}
		model, ok := message.String("model")
		if !ok {
			return jsonx.TypeErrorf("Messages message_start requires a model")
		}
		choice, err := r.output.Choice(0)
		if err != nil {
			return err
		}
		r.choice = choice
		if err := r.output.Assign(ir.Path{"model"}, model); err != nil {
			return err
		}
		if err := r.assignUsage(message); err != nil {
			return err
		}
		return r.output.Event(ir.Start{ID: &id})
	case "content_block_start":
		if r.choice == nil {
			return errors.New("Messages content_block_start arrived before message_start")
		}
		if b := r.blocks[index]; b != nil && b.open {
			return fmt.Errorf("Duplicate Messages content_block_start at index %d", index)
		}
		block, _ := event.Object("content_block")
		b := &readBlock{open: true}
		r.blocks[index] = b
		return r.openBlock(b, block)
	case "content_block_delta":
		b := r.blocks[index]
		if b == nil || !b.open {
			return errors.New("Messages delta arrived before content_block_start")
		}
		if b.item == nil {
			return nil
		}
		delta, _ := event.Object("delta")
		return r.applyDelta(b, delta)
	case "content_block_stop":
		b := r.blocks[index]
		if b == nil || !b.open {
			return errors.New("Messages content_block_stop arrived before content_block_start")
		}
		b.open = false
		if b.item == nil {
			return nil
		}
		if b.tool != "" {
			native, _ := r.native.ContentBlock(index)
			if err := r.closeTool(b, native); err != nil {
				return err
			}
		}
		return b.item.End("")
	case "message_delta":
		if err := r.assignUsage(event); err != nil {
			return err
		}
		delta, _ := event.Object("delta")
		switch present(delta, "stop_reason") {
		case jsonx.Undefined:
			return nil
		case "compaction":
			return jsonx.TypeErrorf("Cannot translate Messages compaction stop")
		case "max_tokens", "model_context_window_exceeded":
			r.reason = ir.FinishLength
		case "tool_use":
			r.reason = ir.FinishToolCalls
		case "refusal":
			r.reason = ir.FinishContentFilter
			details, _ := delta.Object("stop_details")
			category, _ := details.Get("category")
			explanation, _ := details.Get("explanation")
			return r.choice.Assign(ir.Path{"refusal_details"}, jsonx.NewObject(jsonx.M("category", category), jsonx.M("explanation", explanation)))
		default:
			r.reason = ir.FinishStop
		}
	case "message_stop":
		return r.finish()
	}
	return nil
}

func (r *messageReader) assignUsage(event *jsonx.Object) error {
	usage, _ := event.Object("usage")
	fields, err := readUsage(usage, &r.counts)
	if err != nil {
		return err
	}
	if err := r.output.Usage(fields); err != nil {
		return err
	}
	if usage.Field("speed") == "fast" {
		return r.output.Assign(ir.Path{"service_tier"}, "fast")
	}
	if tier, ok := usage.String("service_tier"); ok {
		return r.output.Assign(ir.Path{"service_tier"}, tier)
	}
	return nil
}

func (r *messageReader) finish() error {
	if r.choice == nil {
		return errors.New("Messages message_stop arrived before message_start")
	}
	states := jsonx.NewArray()
	for _, idx := range slices.Sorted(maps.Keys(r.blocks)) {
		b := r.blocks[idx]
		if b.open {
			return errors.New("Messages message_stop arrived with open content blocks")
		}
		if idx < math.MaxUint32 || b.field != nil {
			states.Append(b.state())
		}
	}
	message, err := r.native.Result()
	if err != nil {
		return err
	}
	content, _ := message.Array("content")
	for _, v := range content.All() {
		block, _ := v.(*jsonx.Object)
		if block.Field("type") == "tool_use" {
			if _, err := shared.RequireJSONObject(block.Field("input")); err != nil {
				return err
			}
		}
	}
	turn := jsonx.NewObject(jsonx.M("role", "assistant"), jsonx.M("content", content))
	r.turns.OnAssistantTurn(0, turn, jsonx.NewObject(jsonx.M("content", states)))
	if err := r.choice.End(r.reason); err != nil {
		return err
	}
	status := ir.Completed
	if r.reason == ir.FinishLength {
		status = ir.Incomplete
	}
	return r.output.Event(ir.Finish{Status: status})
}
