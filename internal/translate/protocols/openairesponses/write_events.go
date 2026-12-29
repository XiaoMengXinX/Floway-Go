package openairesponses

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

type eventWriter struct {
	opts        WriteOptions
	turns       roundtrip.TurnWriter
	c           *ir.Collector
	yield       func(common.ProtocolFrame[*jsonx.Object], error) bool
	id          string
	created     int64
	sequence    int
	batch       []*jsonx.Object
	reason      ir.FinishReason
	pending     ir.UnitQueue[*outputUnit]
	registry    ir.UnitRegistry[*outputUnit]
	output      []*outputUnit
	byItem      map[int][]*outputUnit
	pendingEnds []*outputUnit
	groups      map[string]int
	owners      map[int]ir.Path
}

var errStopped = errors.New("Responses consumer stopped")
var errChoices = errors.New("Responses cannot represent multiple choices")

// WriteEvents serializes one IR stream and attaches its round-trip sidecar.
func WriteEvents(records composition.Records, turns roundtrip.TurnWriter, opts WriteOptions) composition.Frames {
	if opts.ItemID == nil {
		opts.ItemID = wire.GenerateItemID
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return func(yield func(common.ProtocolFrame[*jsonx.Object], error) bool) {
		c, stream := ir.Consume(records)
		w := eventWriter{
			opts: opts, turns: turns, c: c, yield: yield, reason: ir.FinishStop,
			byItem: map[int][]*outputUnit{}, groups: map[string]int{}, owners: map[int]ir.Path{},
		}
		for record, err := range stream {
			if err == nil {
				if failure, ok := record.(ir.Failure); ok {
					w.send(ErrorEventOf(failure.Error))
					return
				}
				err = w.accept(record)
			}
			if err != nil {
				if err != errStopped {
					yield(common.ProtocolFrame[*jsonx.Object]{}, err)
				}
				return
			}
		}
	}
}

func (w *eventWriter) send(event *jsonx.Object) error {
	if w.batch != nil {
		w.batch = append(w.batch, event)
		return nil
	}
	event.Set("sequence_number", num(w.sequence))
	w.sequence++
	if !w.yield(common.EventFrame(event), nil) {
		return errStopped
	}
	return nil
}

func (w *eventWriter) accept(record ir.Record) error {
	if start, ok := record.(ir.Start); ok {
		return w.start(start)
	}
	if w.id == "" {
		return nil
	}
	if end, ok := record.(ir.ChoiceEnd); ok {
		return w.endChoice(end)
	}
	write, _ := record.(ir.Write)
	if write.Kind == ir.Initialize {
		if err := w.register(write); err != nil {
			return err
		}
	}
	u, _ := w.registry.ForRecord(record, w.c.State())
	opened := u != nil && u.opened
	if write.Kind == ir.Append && u != nil && u.kind != "image" {
		if err := u.noteText(w, write); err != nil {
			return err
		}
	}
	if err := w.openPending(); err != nil {
		return err
	}
	if opened && write.Kind != "" {
		if err := u.write(w, write); err != nil {
			return err
		}
	}
	switch v := record.(type) {
	case ir.Write:
		if v.Kind == ir.Assign {
			return w.logprob(v)
		}
		if v.Kind == ir.Append && len(v.Path) == 8 && v.Path[6] == "audio" {
			return w.send(jsonx.NewObject(jsonx.M("type", audioEvent(v.Path[7], "delta")), jsonx.M("delta", v.Value)))
		}
	case ir.PartEnd:
		path := ir.PartPath(0, v.Item, v.Part)
		if u != nil && u.opened {
			return u.endPart(w, path)
		}
		if audio, ok := w.c.Value(path.Join("audio")).(*jsonx.Object); ok {
			for _, field := range []string{"data", "transcript"} {
				if audio.Has(field) {
					if err := w.send(jsonx.NewObject(jsonx.M("type", audioEvent(field, "done")))); err != nil {
						return err
					}
				}
			}
		}
	case ir.ItemEnd:
		for _, unit := range w.byItem[v.Item] {
			if !unit.opened || unit.kind == "image" {
				continue
			}
			if unit.kind == "function_call" && v.Status == "" {
				complete, err := shared.IsCompleteJSONObject(w.c.Value(unit.path.Join("arguments")).(string))
				if err != nil {
					return err
				}
				if !complete {
					w.pendingEnds = append(w.pendingEnds, unit)
					continue
				}
			}
			if err := unit.end(w, v.Status == ir.Incomplete); err != nil {
				return err
			}
		}
	case ir.Finish:
		return w.finish(v.Status)
	}
	return nil
}

func audioEvent(field any, suffix string) string {
	if field == "transcript" {
		return "response.audio.transcript." + suffix
	}
	return "response.audio." + suffix
}

func (w *eventWriter) start(record ir.Start) error {
	if !w.c.State().Has("model") {
		return jsonx.TypeErrorf("Responses output requires an IR model before start")
	}
	id := w.opts.ID
	if id == nil {
		id = record.ID
	}
	if id != nil && strings.HasPrefix(*id, "resp_") {
		w.id = *id
	} else {
		w.id = w.opts.newResponseID()
	}
	switch {
	case record.Created != nil:
		w.created = *record.Created
	case w.opts.Created != nil:
		w.created = *w.opts.Created
	default:
		w.created = w.opts.Now().Unix()
	}
	for _, k := range []string{"created", "in_progress"} {
		if err := w.envelope(k, "in_progress", jsonx.NewArray(), nil); err != nil {
			return err
		}
	}
	return nil
}

func (w *eventWriter) envelope(event, status string, output *jsonx.Array, failure *jsonx.Object) error {
	state := w.c.State()
	var usage, details any
	if value, ok := state.Object("usage"); ok {
		converted, err := UsageFromIR(value)
		if err != nil {
			return err
		}
		usage = converted
	}
	if status == "incomplete" {
		reason := "max_output_tokens"
		if w.reason == ir.FinishContentFilter {
			reason = "content_filter"
		}
		details = jsonx.NewObject(jsonx.M("reason", reason))
	}
	response := jsonx.NewObject(
		jsonx.M("id", w.id), jsonx.M("object", "response"),
		jsonx.M("created_at", jsonx.Int(w.created)), jsonx.M("model", state.Field("model")),
		jsonx.M("status", status), jsonx.M("output", output),
		jsonx.M("usage", usage), jsonx.M("error", nil),
		jsonx.M("incomplete_details", details), jsonx.M("service_tier", state.Field("service_tier")),
	)
	if failure != nil {
		response.Set("error", failure)
	}
	if w.opts.EchoedTools != nil {
		response.Set("tools", w.opts.EchoedTools)
	}
	if present(w.opts.EchoedToolChoice) {
		response.Set("tool_choice", w.opts.EchoedToolChoice)
	}
	return w.send(jsonx.NewObject(jsonx.M("type", "response."+event), jsonx.M("response", response)))
}

func (w *eventWriter) endChoice(record ir.ChoiceEnd) error {
	if record.Choice != 0 {
		return errChoices
	}
	w.reason = record.FinishReason
	truncated := w.reason == ir.FinishLength
	for _, u := range w.pendingEnds {
		args := w.c.Value(u.path.Join("arguments")).(string)
		if _, err := shared.ParseJSONObjectUnlessTruncated(args, truncated, nil); err != nil {
			return err
		}
		if err := u.end(w, truncated); err != nil {
			return err
		}
	}
	w.pendingEnds = nil
	return nil
}

func (w *eventWriter) finish(status ir.Status) error {
	choice, ok := w.c.Value(ir.ChoicePath(0)).(*jsonx.Object)
	if !ok {
		return jsonx.TypeErrorf("Cannot read properties of undefined (reading 'refusal_details')")
	}
	output, state := jsonx.NewArray(), jsonx.NewArray()
	for _, unit := range w.output {
		item, err := unit.snapshot(w, false)
		if err != nil {
			return err
		}
		output.Append(item)
		if unit.state == nil {
			state.Append(jsonx.Undefined)
		} else {
			state.Append(unit.state)
		}
	}
	refusal, _ := choice.Object("refusal_details")
	if category, _ := refusal.String("category"); category == "bio" || category == "cyber" {
		message, _ := refusal.String("explanation")
		if jsonx.Trim(message) == "" {
			message = fmt.Sprintf("The upstream declined this request under the %s policy category.", category)
		}
		if err := w.envelope("failed", "failed", output, jsonx.NewObject(jsonx.M("code", category+"_policy"), jsonx.M("message", message))); err != nil {
			return err
		}
		return errStopped
	}
	if w.reason == ir.FinishContentFilter {
		status = ir.Incomplete
	}
	digest, err := ComputeTurnDigest(output)
	if err != nil {
		return err
	}
	turn, states, err := ToInputAssistantTurn(output, state)
	if err != nil {
		return err
	}
	placements, err := CollectTextPlacements(turn)
	if err != nil {
		return err
	}
	data, err := w.turns.EncodeSidecar(0, digest, turn, states, placements)
	if err != nil {
		return err
	}
	sidecar := CreateSidecarItem(w.opts.ItemID(wire.ReasoningItem), data)
	sidecar.Set("status", "completed")
	for _, suffix := range []string{"added", "done"} {
		if err := w.itemEvent(suffix, len(w.output), sidecar); err != nil {
			return err
		}
	}
	output.Append(sidecar)
	return w.envelope(string(status), string(status), output, nil)
}

func (w *eventWriter) itemEvent(suffix string, index int, item *jsonx.Object) error {
	return w.send(jsonx.NewObject(jsonx.M("type", "response.output_item."+suffix), jsonx.M("output_index", num(index)), jsonx.M("item", item)))
}
