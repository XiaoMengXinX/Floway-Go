package anthropicmessages

import (
	"errors"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/anthropicmessages"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

type eventOptions struct {
	id                 *string
	generateID         func(wire.IDPrefix) string
	parseToolArguments shared.JSONParser
}

func (source) WriteEvents(_ *jsonx.Object, records composition.Records, turns roundtrip.TurnWriter, _ composition.Options) composition.Frames {
	return writeEvents(records, turns, eventOptions{generateID: wire.GenerateID})
}

type messageWriter struct {
	options eventOptions
	output  *ir.Collector
	turns   roundtrip.TurnWriter
	native  *wire.EventAccumulator
	yield   func(common.ProtocolFrame[*jsonx.Object], error) bool

	id, stopReason string
	units          ir.UnitRegistry[*outputUnit]
	pending        ir.UnitQueue[*outputUnit]
	contentState   *jsonx.Array
	pendingStop    *jsonx.Object
}

var errConsumerStopped = errors.New("Messages consumer stopped")

func writeEvents(records composition.Records, turns roundtrip.TurnWriter, options eventOptions) composition.Frames {
	return func(yield func(common.ProtocolFrame[*jsonx.Object], error) bool) {
		output, stream := ir.Consume(records)
		w := messageWriter{
			options: options, output: output, turns: turns, yield: yield,
			native: wire.NewEventAccumulator(), contentState: jsonx.NewArray(), stopReason: "end_turn",
		}
		for record, err := range stream {
			if failure, ok := record.(ir.Failure); ok {
				event := jsonx.NewObject(jsonx.M("type", "error"), jsonx.M("error", writeError(failure.Error)))
				yield(common.EventFrame(event), nil)
				return
			}
			if err == nil {
				err = w.accept(record)
			}
			if err != nil {
				if err != errConsumerStopped {
					yield(common.ProtocolFrame[*jsonx.Object]{}, err)
				}
				return
			}
		}
	}
}

func (w *messageWriter) send(event *jsonx.Object) error {
	if !w.yield(common.EventFrame(event), nil) {
		return errConsumerStopped
	}
	return nil
}

func (w *messageWriter) emit(event *jsonx.Object) error {
	if err := w.native.Accept(event); err != nil {
		return err
	}
	return w.send(event)
}

func (w *messageWriter) accept(record ir.Record) error {
	if start, ok := record.(ir.Start); ok {
		return w.start(start)
	}
	if w.id == "" {
		return nil
	}
	switch r := record.(type) {
	case ir.Write:
		if r.Path[0] == "choices" && (len(r.Path) == 1 || r.Path[1] != 0) {
			return errors.New("Messages cannot represent multiple choices")
		}
		if r.Kind == ir.Initialize {
			if err := w.register(r); err != nil {
				return err
			}
		}
	case ir.Ping:
		return w.emit(jsonx.NewObject(jsonx.M("type", "ping")))
	case ir.ChoiceEnd:
		return w.endChoice(r)
	}
	unit, _ := w.units.ForRecord(record, w.output.State())
	write, isWrite := record.(ir.Write)
	var textKind string
	if unit != nil && write.Kind == ir.Append {
		textKind = unit.outputTextKind(write)
		if err := w.trackAppend(unit, write, textKind); err != nil {
			return err
		}
	}
	if err := w.openPending(); err != nil {
		return err
	}
	if unit != nil {
		if write.Kind == ir.Append && unit.opened() {
			if delta := w.delta(unit, textKind, write.Value.(string)); delta != nil {
				return w.emit(delta)
			}
			return nil
		}
		if _, ended := ir.EndedUnit(record); ended {
			// A blocked unit stays in the queue, but its end is handled only once.
			w.units.Delete(unit.path)
			if unit.opened() {
				return w.closeBlock(unit, record)
			}
		}
	}
	if isWrite && write.Path[0] == "usage" {
		return w.messageDelta(nil, nil)
	}
	if _, ok := record.(ir.Finish); ok {
		return w.finish()
	}
	return nil
}

func (w *messageWriter) usage() (*jsonx.Object, error) {
	state := w.output.State()
	usage, _ := state.Object("usage")
	result, err := writeUsage(usage)
	if err != nil {
		return nil, err
	}
	if tier, ok := state.String("service_tier"); ok {
		if tier == "fast" {
			result.Set("speed", tier)
		} else {
			result.Set("service_tier", tier)
		}
	}
	return result, nil
}

func (w *messageWriter) start(start ir.Start) error {
	model, ok := w.output.State().String("model")
	if !ok {
		return jsonx.TypeErrorf("Messages output requires an IR model before start")
	}
	id := w.options.id
	if id == nil {
		id = start.ID
	}
	if id == nil || *id == "" {
		w.id = w.options.generateID(wire.MessageID)
	} else {
		w.id = *id
	}
	usage, err := w.usage()
	if err != nil {
		return err
	}
	message := jsonx.NewObject(
		jsonx.M("id", w.id), jsonx.M("type", "message"), jsonx.M("role", "assistant"),
		jsonx.M("model", model), jsonx.M("content", jsonx.NewArray()),
		jsonx.M("stop_reason", nil), jsonx.M("stop_sequence", nil), jsonx.M("stop_details", nil),
		jsonx.M("container", nil), jsonx.M("usage", usage),
	)
	return w.emit(jsonx.NewObject(jsonx.M("type", "message_start"), jsonx.M("message", message)))
}

func (w *messageWriter) endChoice(end ir.ChoiceEnd) error {
	if end.Choice != 0 {
		return errors.New("Messages cannot represent multiple choices")
	}
	switch end.FinishReason {
	case ir.FinishLength:
		w.stopReason = "max_tokens"
	case ir.FinishToolCalls:
		w.stopReason = "tool_use"
	case ir.FinishContentFilter:
		w.stopReason = "refusal"
	}
	items := w.output.Value(ir.ChoicePath(0).Join("items")).(*jsonx.Array)
	for _, value := range items.All() {
		item := value.(*jsonx.Object)
		if item.Field("type") == "function_call" {
			args, _ := item.String("arguments")
			if _, err := shared.ParseJSONObjectUnlessTruncated(args, end.FinishReason == ir.FinishLength, w.options.parseToolArguments); err != nil {
				return err
			}
		}
	}
	return nil
}

func (w *messageWriter) messageDelta(reason, details jsonx.Value) error {
	usage, err := w.usage()
	if err != nil {
		return err
	}
	delta := jsonx.NewObject(
		jsonx.M("stop_reason", reason), jsonx.M("stop_sequence", nil),
		jsonx.M("stop_details", details), jsonx.M("container", nil),
	)
	return w.emit(jsonx.NewObject(jsonx.M("type", "message_delta"), jsonx.M("delta", delta), jsonx.M("usage", usage)))
}

func (w *messageWriter) encodeSidecar() (string, error) {
	result, err := w.native.Result()
	if err != nil {
		return "", err
	}
	content, _ := result.Array("content")
	turn := jsonx.NewObject(jsonx.M("role", "assistant"), jsonx.M("content", content))
	messages := jsonx.NewArray(turn)
	digest, err := computeDigest(messages)
	if err != nil {
		return "", err
	}
	placements, err := textPlacements(messages)
	if err != nil {
		return "", err
	}
	state := jsonx.NewObject(jsonx.M("content", w.contentState))
	return w.turns.EncodeSidecar(0, digest, turn, state, placements)
}

func (w *messageWriter) finish() error {
	handle, err := w.encodeSidecar()
	if err != nil {
		return err
	}
	index := w.contentState.Len()
	if err := w.emit(blockStart(index, sidecarBlock(handle))); err != nil {
		return err
	}
	if err := w.emit(blockStop(index)); err != nil {
		return err
	}
	if err := w.flushStop(); err != nil {
		return err
	}
	var details jsonx.Value
	if refusal, ok := w.output.Value(ir.ChoicePath(0).Join("refusal_details")).(*jsonx.Object); ok {
		stop := jsonx.NewObject(jsonx.M("type", "refusal"))
		stop.Assign(refusal)
		details = stop
	}
	if err := w.messageDelta(w.stopReason, details); err != nil {
		return err
	}
	return w.emit(jsonx.NewObject(jsonx.M("type", "message_stop")))
}
