package openairesponses

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
)

// EventReader tracks a single upstream stream and its native text fragments.
type EventReader struct {
	b         *ir.Builder
	native    *wire.EventAccumulator
	turns     roundtrip.TurnReader
	choice    *ir.ChoiceHandle
	model     string
	items     map[int]*readItem
	opened    []int
	hasTools  bool
	groups    int
	audio     *ir.ItemHandle
	audioPart *ir.PartHandle
	audioDone map[string]bool
}

// ReadEvents stops at the terminal envelope. Each frame's records are committed together.
func ReadEvents(frames composition.Frames, turns roundtrip.TurnReader) composition.Records {
	return NewEventReader(turns).Records(frames)
}

func NewEventReader(turns roundtrip.TurnReader) *EventReader {
	return &EventReader{
		b: ir.NewBuilder(), native: wire.NewEventAccumulator(), turns: turns,
		items: map[int]*readItem{}, audioDone: map[string]bool{},
	}
}

// Fragments returns the registered values in arrival order, including a malformed final delta.
func (r *EventReader) Fragments() *jsonx.Array {
	return jsonx.NewArray(slices.Clone(r.turns.Builder().Fragments())...)
}

// Records returns the single-use sequence of records for this reader.
func (r *EventReader) Records(frames composition.Frames) composition.Records {
	return func(yield func(ir.Record, error) bool) {
		for frame, err := range frames {
			if err != nil {
				yield(nil, err)
				return
			}
			if frame.Done {
				yield(nil, errors.New("Responses done arrived without a terminal response"))
				return
			}
			done, err := r.accept(frame.Event)
			if err != nil {
				yield(nil, err)
				return
			}
			for _, record := range r.b.Drain() {
				if !yield(record, nil) {
					return
				}
			}
			if done {
				return
			}
		}
		yield(nil, errors.New("Responses stream ended without a terminal response"))
	}
}

func (r *EventReader) accept(event *jsonx.Object) (bool, error) {
	if err := r.native.Accept(event); err != nil {
		return false, err
	}
	k := kind(event)
	if k == "error" {
		return true, r.b.Event(ir.Failure{Error: ErrorFromEvent(event)})
	}
	if event.Has("response") || k == "response.failed" {
		property := "id"
		if k == "response.failed" {
			property = "error"
		}
		response, err := common.ReadableObject(event.Field("response"), property)
		if err != nil {
			return false, err
		}
		policy := ""
		failure, _ := response.Object("error")
		switch failure.Field("code") {
		case "cyber_policy":
			policy = "cyber"
		case "bio_policy":
			policy = "bio"
		}
		if k == "response.failed" && policy == "" {
			var payload *jsonx.Object
			if present(response.Field("error")) {
				payload = ErrorFromFailed(response.Field("error"))
			} else {
				payload = jsonx.NewObject(jsonx.M("message", "Response failed due to unknown error."))
			}
			return true, r.b.Event(ir.Failure{Error: payload})
		}
		if err := r.metadata(response); err != nil {
			return false, err
		}
		if wire.IsTerminalEvent(event) {
			return true, r.terminal(k, policy)
		}
		return false, nil
	}
	if r.choice == nil {
		return false, errors.New("Responses event arrived before the initial response envelope")
	}
	switch k {
	case "response.audio.delta", "response.audio.done", "response.audio.transcript.delta", "response.audio.transcript.done":
		return false, r.audioEvent(event)
	case "response.output_item.added", "response.output_item.done":
	default:
		if !event.Has("output_index") {
			return false, nil
		}
	}
	index, err := requireIndex(event, "output_index")
	if err != nil {
		return false, err
	}
	item := r.items[index]
	if k == "response.output_item.added" {
		if item != nil {
			return false, fmt.Errorf("Duplicate Responses output_item.added at index %d", index)
		}
		item, err = r.open(index, event.Field("item"))
		if err != nil {
			return false, err
		}
		return false, item.reconcile(item.original)
	}
	if item == nil {
		return false, fmt.Errorf("Responses event arrived before its output item at index %d", index)
	}
	if item.closed != nil {
		return false, fmt.Errorf("Responses event arrived after output item %d closed", index)
	}
	if k == "response.output_item.done" {
		return false, item.complete(event.Field("item"))
	}
	if item.handle == nil && item.kind != "reasoning" {
		return false, nil
	}
	return false, item.event(event)
}

func requireIndex(o *jsonx.Object, key string) (int, error) {
	n, err := jsonx.RequireNonNegativeSafeInteger(o.Field(key), "Responses "+key)
	return int(n), err
}

func (r *EventReader) metadata(response *jsonx.Object) error {
	id, ok := response.String("id")
	if !ok {
		return jsonx.TypeErrorf("Responses response envelope requires an id")
	}
	model, ok := response.String("model")
	if !ok {
		return jsonx.TypeErrorf("Responses response envelope requires a model")
	}
	if r.choice == nil {
		r.model = model
		if err := r.b.Assign(ir.Path{"model"}, model); err != nil {
			return err
		}
	} else if model != r.model {
		return jsonx.TypeErrorf("Responses response model changed from %s to %s", r.model, model)
	}
	if tier, ok := response.String("service_tier"); ok {
		if err := r.b.Assign(ir.Path{"service_tier"}, tier); err != nil {
			return err
		}
	}
	if present(response.Field("usage")) {
		usage, _ := response.Object("usage")
		fields, err := UsageToIR(usage)
		if err != nil {
			return err
		}
		if err := r.b.Usage(fields); err != nil {
			return err
		}
	}
	if r.choice != nil {
		return nil
	}
	choice, err := r.b.Choice(0)
	if err != nil {
		return err
	}
	r.choice = choice
	start := ir.Start{ID: &id}
	if created, ok := jsonx.ReadSafeInteger(response.Field("created_at")); ok {
		start.Created = &created
	}
	return r.b.Event(start)
}

func messageSeed() *jsonx.Object {
	return jsonx.NewObject(jsonx.M("type", "message"), jsonx.M("content", jsonx.NewArray()))
}

func (r *EventReader) audioEvent(event *jsonx.Object) error {
	field := "data"
	if strings.Contains(kind(event), ".transcript.") {
		field = "transcript"
	}
	if strings.HasSuffix(kind(event), ".done") {
		r.audioDone[field] = true
		return nil
	}
	if r.audio == nil {
		item, err := r.b.Item(0, messageSeed())
		if err != nil {
			return err
		}
		part, err := item.Part(jsonx.NewObject(jsonx.M("type", "audio"), jsonx.M("audio", jsonx.NewObject())))
		if err != nil {
			return err
		}
		r.audio, r.audioPart = item, part
	}
	path := ir.Path{"audio", field}
	if err := r.audioPart.Ensure(path, ""); err != nil {
		return err
	}
	return r.audioPart.Append(path, event.Field("delta"), nil)
}

func (r *EventReader) terminal(k, policy string) error {
	result, err := r.native.Result()
	if err != nil {
		return err
	}
	response := result.(*jsonx.Object)
	output, ok := response.Array("output")
	if !ok && present(response.Field("output")) {
		return jsonx.TypeErrorf("Responses terminal envelope output must be an array")
	}
	if output.Len() == 0 {
		output = jsonx.NewArray()
		for _, i := range slices.Sorted(slices.Values(r.opened)) {
			snapshot := r.items[i].closed
			if snapshot == nil {
				return fmt.Errorf("Responses terminal envelope omitted output indexes: %d", i)
			}
			output.Append(snapshot)
		}
	}
	state := jsonx.NewArray()
	for i, v := range output.All() {
		item := r.items[i]
		if item == nil {
			item, err = r.open(i, v)
			if err != nil {
				return err
			}
		}
		if err := item.complete(v); err != nil {
			return err
		}
		if item.fields == nil {
			state.Append(jsonx.Undefined)
		} else {
			state.Append(item.fields)
		}
	}
	if len(r.items) > output.Len() {
		var missing []string
		for _, index := range r.opened {
			if index >= output.Len() {
				missing = append(missing, strconv.Itoa(index))
			}
		}
		return errors.New("Responses terminal envelope omitted output indexes: " + strings.Join(missing, ", "))
	}
	if r.audio != nil {
		for _, field := range []string{"data", "transcript"} {
			if r.audioPart.Current("audio", field) != jsonx.Undefined && !r.audioDone[field] {
				return errors.New("Responses audio stream ended without its done event")
			}
		}
		if err := r.audio.End(""); err != nil {
			return err
		}
	}
	status, reason := ir.Completed, ir.FinishStop
	if k == "response.incomplete" {
		status = ir.Incomplete
	}
	switch {
	case policy != "":
		failure, _ := response.Object("error")
		details := jsonx.NewObject(jsonx.M("category", policy), jsonx.M("explanation", ir.Require(failure, "message")))
		if err := r.choice.Assign(ir.Path{"refusal_details"}, details); err != nil {
			return err
		}
		reason = ir.FinishContentFilter
	case status == ir.Incomplete:
		reason = ir.FinishLength
		if details, _ := response.Object("incomplete_details"); details.Field("reason") == "content_filter" {
			reason = ir.FinishContentFilter
		}
	case r.hasTools:
		reason = ir.FinishToolCalls
	}
	turn, states, err := ToInputAssistantTurn(output, state)
	if err != nil {
		return err
	}
	r.turns.OnAssistantTurn(0, turn, states)
	if err := r.choice.End(reason); err != nil {
		return err
	}
	return r.b.Event(ir.Finish{Status: status})
}
