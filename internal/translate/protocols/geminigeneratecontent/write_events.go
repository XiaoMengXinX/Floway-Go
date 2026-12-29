package geminigeneratecontent

import (
	"errors"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/geminigeneratecontent"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
	"github.com/google/uuid"
)

type WriteOptions struct {
	IncludeThoughts    bool
	ID                 *string
	GenerateID         func() string
	ParseToolArguments shared.JSONParser
}

func (s source) WriteEvents(payload *jsonx.Object, records composition.Records, turns roundtrip.TurnWriter, _ composition.Options) composition.Frames {
	config, _ := payload.Object("generationConfig")
	thinking, _ := config.Object("thinkingConfig")
	return WriteEvents(records, turns, WriteOptions{IncludeThoughts: thinking.Field("includeThoughts") == true, GenerateID: s.generateID})
}

type eventWriter struct {
	WriteOptions
	turns     roundtrip.TurnWriter
	native    *wire.EventAccumulator
	output    *ir.Collector
	yield     func(common.ProtocolFrame[*jsonx.Object], error) bool
	id, model string
	units     ir.UnitRegistry[*writeUnit]
	choices   []*writeChoice
}

type writeChoice struct {
	writer     *eventWriter
	index      int
	queue      ir.UnitQueue[*writeUnit]
	pending    []pendingText
	states     *jsonx.Array
	lastText   *roundtrip.EmittedField
	textLength int
	segments   map[string][]textSegment
}

type writeUnit struct {
	path             ir.Path
	kind             string
	open             bool
	offset           int
	data, transcript roundtrip.Provenance
}

type pendingText struct {
	unit  *writeUnit
	path  ir.Path
	text  string
	ids   []int
	start int
}

var errStopped = errors.New("GenerateContent consumer stopped")

func WriteEvents(records composition.Records, turns roundtrip.TurnWriter, opts WriteOptions) composition.Frames {
	if opts.GenerateID == nil {
		opts.GenerateID = uuid.NewString
	}
	return func(yield func(common.ProtocolFrame[*jsonx.Object], error) bool) {
		collector, stream := ir.Consume(records)
		w := &eventWriter{WriteOptions: opts, turns: turns, output: collector, native: wire.NewEventAccumulator(), yield: yield}
		for record, err := range stream {
			if err == nil {
				if failure, ok := record.(ir.Failure); ok {
					yield(common.EventFrame(jsonx.NewObject(jsonx.M("error", ErrorFromIR(failure.Error)))), nil)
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

func (w *eventWriter) choice(index int) *writeChoice {
	for len(w.choices) <= index {
		w.choices = append(w.choices, &writeChoice{writer: w, index: len(w.choices), states: jsonx.NewArray(), segments: map[string][]textSegment{}})
	}
	return w.choices[index]
}

func (w *eventWriter) emit(field string, value jsonx.Value, hide bool) error {
	event := jsonx.NewObject(jsonx.M("responseId", w.id), jsonx.M("modelVersion", w.model), jsonx.M(field, value))
	if err := w.native.Accept(event); err != nil {
		return err
	}
	if hide {
		candidate := value.(*jsonx.Array).At(0).(*jsonx.Object)
		candidate.Set("content", wireContent("model", jsonx.NewArray(jsonx.NewObject(jsonx.M("text", ""), jsonx.M("thought", true)))))
	}
	if !w.yield(common.EventFrame(event), nil) {
		return errStopped
	}
	return nil
}

func (c *writeChoice) part(part *jsonx.Object) error {
	candidate := jsonx.NewObject(
		jsonx.M("index", jsonx.Int(int64(c.index))),
		jsonx.M("content", wireContent("model", jsonx.NewArray(part))),
	)
	return c.writer.emit("candidates", jsonx.NewArray(candidate), part.Field("thought") == true && !c.writer.IncludeThoughts)
}

func (w *eventWriter) accept(record ir.Record) error {
	state := w.output.State()
	if start, ok := record.(ir.Start); ok {
		if !state.Has("model") {
			return jsonx.TypeErrorf("GenerateContent output requires an IR model before start")
		}
		id := w.ID
		if id == nil {
			id = start.ID
		}
		if id == nil || *id == "" {
			w.id = w.GenerateID()
		} else {
			w.id = *id
		}
		return nil
	}
	write, isWrite := record.(ir.Write)
	if isWrite && len(write.Path) == 1 && write.Path[0] == "model" {
		if model, ok := write.Value.(string); ok {
			w.model = model
		}
	}
	if w.id == "" {
		return nil
	}
	if isWrite && write.Kind == ir.Initialize {
		if err := w.register(write); err != nil {
			return err
		}
	}
	var addition *pendingText
	if isWrite && write.Kind == ir.Append && write.Value != "" {
		if unit, ok := w.units.ForRecord(record, state); ok {
			pending, err := unit.append(write, w.output.Value(write.Path).(string))
			if err != nil {
				return err
			}
			addition = pending
		}
	}
	for _, choice := range w.choices {
		if err := choice.drain(record); err != nil {
			return err
		}
	}
	if addition != nil {
		unit := addition.unit
		c := w.choice(unit.path[1].(int))
		if unit.open {
			return c.emitText(*addition)
		}
		c.pending = append(c.pending, *addition)
	}
	if ended, ok := ir.EndedUnit(record); ok {
		w.units.Delete(ended.Path)
	}
	switch r := record.(type) {
	case ir.ChoiceEnd:
		return w.choice(r.Choice).finish(r.FinishReason)
	case ir.Finish:
		if usage, ok := state.Object("usage"); ok {
			metadata, err := UsageFromIR(usage)
			if err != nil {
				return err
			}
			metadata.Set("serviceTier", ServiceTierFromIR(state.Field("service_tier")))
			return w.emit("usageMetadata", metadata, false)
		}
	}
	return nil
}

func (u *writeUnit) append(write ir.Write, full string) (*pendingText, error) {
	text := write.Value.(string)
	if u.kind == "function_call" || u.kind == "audio" && write.Path[len(write.Path)-1] == "data" {
		_, err := u.data.Append(full, text, write.FragmentIDs)
		return nil, err
	}
	pending := &pendingText{unit: u, path: write.Path, text: text, ids: write.FragmentIDs}
	switch u.kind {
	case "audio":
		if _, err := u.transcript.Append(full, text, write.FragmentIDs); err != nil {
			return nil, err
		}
	case "text":
		pending.start = u.offset
		u.offset += jsonx.UTF16Len(text)
	}
	return pending, nil
}

func (w *eventWriter) register(write ir.Write) error {
	state := w.output.State()
	path := write.Path
	obj, _ := write.Value.(*jsonx.Object)
	kind, _ := obj.String("type")
	switch {
	case ir.IsItemPath(path, state):
		if kind == "custom_tool_call" {
			return jsonx.TypeErrorf("GenerateContent cannot represent custom tool calls")
		}
		if kind != "function_call" && kind != "reasoning" {
			return nil
		}
	case ir.IsPartPath(path, state):
		if kind != "text" && kind != "refusal" && kind != "image" && kind != "audio" {
			return nil
		}
	default:
		return nil
	}
	unit := &writeUnit{path: path, kind: kind}
	if kind == "text" {
		initial, _ := obj.String("text")
		unit.offset = jsonx.UTF16Len(initial)
	}
	w.units.Set(path, unit)
	w.choice(path[1].(int)).queue.Enqueue(unit)
	return nil
}

func (c *writeChoice) drain(record ir.Record) error {
	for {
		unit, ok := c.queue.Head()
		if !ok {
			return nil
		}
		ready, err := c.open(unit, record)
		if !ready || err != nil {
			return err
		}
		unit.open = true
		c.queue.DropHead()
		for len(c.pending) > 0 && c.pending[0].unit.open {
			if err := c.emitText(c.pending[0]); err != nil {
				return err
			}
			c.pending = c.pending[1:]
		}
	}
}

func (c *writeChoice) open(unit *writeUnit, record ir.Record) (bool, error) {
	output := c.writer.output
	obj := output.Value(unit.path).(*jsonx.Object)
	switch unit.kind {
	case "text", "refusal":
		return true, nil
	case "reasoning":
		return obj.Has("summary") || obj.Has("content") || !output.IsOpen(unit.path), nil
	}
	if output.IsOpen(unit.path) {
		return false, nil
	}
	if unit.kind == "function_call" {
		end, choiceEnd := record.(ir.ChoiceEnd)
		choiceEnd = choiceEnd && end.Choice == c.index
		if choiceEnd && end.FinishReason == ir.FinishLength {
			return true, nil
		}
		if item, ok := record.(ir.ItemEnd); ok && item.Choice == c.index && item.Item == unit.path[3] && item.Status == ir.Incomplete {
			return true, nil
		}
		_, finish := record.(ir.Finish)
		text, _ := obj.String("arguments")
		if !choiceEnd && !finish {
			complete, err := shared.IsCompleteJSONObject(text)
			if err != nil || !complete {
				return false, err
			}
		}
		return true, c.emitCall(unit, obj, text)
	}
	media, _ := obj.Object(unit.kind)
	if unit.kind == "audio" && !media.Has("data") {
		return true, nil
	}
	return true, c.emitMedia(unit, media)
}
