package openaichatcompletions

import (
	"errors"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaichatcompletions"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
	"github.com/google/uuid"
)

// WriteOptions supplies response metadata and optional sources of generated values.
type WriteOptions struct {
	ID                   *string
	Created              *int64
	AudioMetadata        func(choice int) *jsonx.Object
	ContinuousUsageStats bool
	ReasoningField       string
	SidecarCarrier       string
	RandomUUID           func() string
	Now                  func() time.Time
}

type eventWriter struct {
	options   WriteOptions
	turns     roundtrip.TurnWriter
	collector *ir.Collector
	yield     func(common.ProtocolFrame[*jsonx.Object], error) bool
	started   bool
	id        string
	created   int64
	usage     any
	choices   map[int]*writeChoice
}

type writeChoice struct {
	writer         *eventWriter
	index          int
	acc            *wire.EventAccumulator
	state          *jsonx.Object
	tools          ir.UnitIndexAllocator
	items          map[int]string
	parts          ir.UnitRegistry[string]
	audio          ir.UnitRegistry[*audioState]
	logprobRefusal map[int]bool
}

var errStopped = errors.New("iteration stopped")

// WriteEvents translates IR records lazily and emits the carrier before the finish reason.
func WriteEvents(records composition.Records, turns roundtrip.TurnWriter, options WriteOptions) composition.Frames {
	return func(yield func(common.ProtocolFrame[*jsonx.Object], error) bool) {
		collector, seq := ir.Consume(records)
		w := eventWriter{options: options, turns: turns, collector: collector, yield: yield, choices: map[int]*writeChoice{}}
		for record, err := range seq {
			if err == nil {
				err = w.write(record)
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

func (w *eventWriter) chunk(choices *jsonx.Array) *jsonx.Object {
	root := w.collector.State()
	result := jsonx.NewObject(
		jsonx.M("id", w.id),
		jsonx.M("object", "chat.completion.chunk"),
		jsonx.M("model", root.Field("model")),
		jsonx.M("created", jsonx.Int(w.created)),
		jsonx.M("choices", choices),
	)
	if choices.Len() == 0 || w.options.ContinuousUsageStats {
		result.Set("usage", w.usage)
	}
	result.Set("service_tier", root.Field("service_tier"))
	return result
}

func (c *writeChoice) emit(delta, logprobs *jsonx.Object, finish any) error {
	entry := jsonx.NewObject(jsonx.M("index", jsonx.Int(int64(c.index))), jsonx.M("delta", delta))
	if logprobs != nil {
		entry.Set("logprobs", logprobs)
	}
	entry.Set("finish_reason", finish)
	chunk := c.writer.chunk(jsonx.NewArray(entry))
	if err := c.acc.Accept(chunk); err != nil {
		return err
	}
	if !c.writer.yield(common.EventFrame(chunk), nil) {
		return errStopped
	}
	return nil
}

func (c *writeChoice) delta(key string, value any) error {
	return c.emit(jsonx.NewObject(jsonx.M(key, value)), nil, nil)
}

func (w *eventWriter) ensureChoice(index int) (*writeChoice, error) {
	if c := w.choices[index]; c != nil {
		return c, nil
	}
	c := &writeChoice{writer: w, index: index, state: jsonx.NewObject(), acc: wire.NewEventAccumulator(), items: map[int]string{}, logprobRefusal: map[int]bool{}}
	w.choices[index] = c
	return c, c.emit(jsonx.NewObject(jsonx.M("role", "assistant"), jsonx.M("content", "")), nil, nil)
}

func (w *eventWriter) start(start ir.Start) error {
	root := w.collector.State()
	if !root.Has("model") {
		return jsonx.TypeErrorf("ChatCompletions output requires an IR model before start")
	}
	id := w.options.ID
	if id == nil {
		id = start.ID
	}
	if id == nil || *id == "" {
		random := w.options.RandomUUID
		if random == nil {
			random = uuid.NewString
		}
		w.id = "chatcmpl-" + random()
	} else {
		w.id = *id
	}
	switch {
	case start.Created != nil:
		w.created = *start.Created
	case w.options.Created != nil:
		w.created = *w.options.Created
	default:
		now := w.options.Now
		if now == nil {
			now = time.Now
		}
		w.created = now().Unix()
	}
	w.started = true
	for i := range array(root.Field("choices")).Len() {
		if _, err := w.ensureChoice(i); err != nil {
			return err
		}
	}
	return nil
}

func (w *eventWriter) write(record ir.Record) error {
	switch r := record.(type) {
	case ir.Failure:
		w.yield(common.EventFrame(jsonx.NewObject(jsonx.M("error", ErrorFromIR(r.Error)))), nil)
		return errStopped
	case ir.Start:
		return w.start(r)
	case ir.Write:
		if r.Path[0] == "usage" {
			usage, err := UsageFromIR(object(w.collector.State().Field("usage")))
			w.usage = usage
			return err
		}
		if !w.started || r.Path[0] != "choices" || len(r.Path) < 2 {
			return nil
		}
		c, err := w.ensureChoice(r.Path[1].(int))
		if err != nil {
			return err
		}
		return c.write(r)
	}
	if !w.started {
		return nil
	}
	switch r := record.(type) {
	case ir.ItemEnd:
		c := w.choices[r.Choice]
		if isCall(c.items[r.Item]) {
			return c.tools.Close(ir.ItemPath(r.Choice, r.Item))
		}
	case ir.PartEnd:
		return w.choices[r.Choice].endPart(ir.PartPath(r.Choice, r.Item, r.Part))
	case ir.ChoiceEnd:
		return w.choices[r.Choice].end(string(r.FinishReason))
	case ir.Finish:
		if w.usage != nil && !w.yield(common.EventFrame(w.chunk(jsonx.NewArray())), nil) {
			return errStopped
		}
		if !w.yield(common.DoneFrame[*jsonx.Object](), nil) {
			return errStopped
		}
	}
	return nil
}

func (c *writeChoice) textState(key string) *roundtrip.EmittedField {
	state, ok := c.state.Field(key).(*roundtrip.EmittedField)
	if !ok {
		state = c.writer.turns.Builder().NewEmittedField(roundtrip.TextField)
		c.state.Set(key, state)
	}
	return state
}

func (c *writeChoice) text(key, text string, ids []int) error {
	if err := c.writer.turns.Builder().AppendEmitted(c.textState(key), text, ids); err != nil {
		return err
	}
	return c.delta(key, text)
}

func (w *eventWriter) reasoningField() string {
	switch w.options.ReasoningField {
	case "reasoning_content", "reasoning":
		return w.options.ReasoningField
	default:
		return "reasoning_text"
	}
}
func (c *writeChoice) end(reason string) error {
	choice := object(c.writer.collector.Value(ir.ChoicePath(c.index)))
	annotations, err := writeAnnotations(choice)
	if err != nil {
		return err
	}
	if annotations.Len() > 0 {
		if err := c.delta("annotations", annotations); err != nil {
			return err
		}
	}
	if explanation, ok := object(choice.Field("refusal_details")).String("explanation"); ok {
		if err := c.text("refusal", explanation, nil); err != nil {
			return err
		}
	}
	carrier := c.writer.options.SidecarCarrier
	if carrier == "off" {
		return c.emit(jsonx.NewObject(), nil, reason)
	}
	if field, ok := c.state.Field(c.writer.reasoningField()).(*roundtrip.EmittedField); ok && field.Text() != "" && (carrier == "" || carrier == "reasoning_details") {
		summary := jsonx.NewObject(
			jsonx.M("type", "reasoning.summary"),
			jsonx.M("summary", field.Text()),
			jsonx.M("format", "unknown"),
			jsonx.M("index", jsonx.Int(0)),
		)
		if err := c.delta("reasoning_details", jsonx.NewArray(summary)); err != nil {
			return err
		}
	}
	message, err := accumulatedMessage(c.acc, c.index)
	if err != nil {
		return err
	}
	digest, err := ComputeTurnDigest(message)
	if err != nil {
		return err
	}
	turn, state := ToInputAssistantTurn(message, c.state)
	data, err := c.writer.turns.EncodeSidecar(c.index, digest, turn, state, CollectTextPlacements(turn))
	if err != nil {
		return err
	}
	var emitErr error
	switch carrier {
	case "reasoning_opaque":
		emitErr = c.delta("reasoning_opaque", data)
	case "thinking_blocks":
		emitErr = c.delta("thinking_blocks", jsonx.NewArray(jsonx.NewObject(jsonx.M("type", "redacted_thinking"), jsonx.M("data", data))))
	default:
		emitErr = c.delta("reasoning_details", CreateSidecarDetails(data))
	}
	if emitErr != nil {
		return emitErr
	}
	return c.emit(jsonx.NewObject(), nil, reason)
}
