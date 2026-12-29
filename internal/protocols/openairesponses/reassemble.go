package openairesponses

import (
	"errors"
	"iter"
	"maps"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

// MissingTerminalMessage is the error of a stream that was cut off.
const MissingTerminalMessage = "OpenAI Responses stream ended without a terminal event."

// EventAccumulator collects what the events of a stream say about its result.
type EventAccumulator struct {
	items    map[int64]jsonx.Value
	terminal *jsonx.Object
	failure  *jsonx.Object
}

// NewEventAccumulator returns an accumulator for one response.
func NewEventAccumulator() *EventAccumulator {
	return &EventAccumulator{items: map[int64]jsonx.Value{}}
}

// Accept applies one event. Events that do not affect the result are ignored.
func (a *EventAccumulator) Accept(event *jsonx.Object) error {
	kind, _ := event.String("type")
	switch {
	case IsErrorEvent(event):
		a.failure = event
	case kind == "response.output_item.done":
		index, err := jsonx.RequireNonNegativeSafeInteger(event.Field("output_index"), "OpenAI Responses output_index")
		if err != nil {
			return err
		}
		a.items[index] = event.Field("item")
	case IsTerminalEvent(event) && a.terminal == nil:
		a.terminal = event
	}
	return nil
}

// OutputItem returns the item with an output index once it is done.
func (a *EventAccumulator) OutputItem(index int64) (item jsonx.Value, ok bool) {
	item, ok = a.items[index]
	return item, ok
}

// OutputItems returns the items that are done, in order of their index.
func (a *EventAccumulator) OutputItems() []jsonx.Value {
	items := make([]jsonx.Value, 0, len(a.items))
	for _, index := range slices.Sorted(maps.Keys(a.items)) {
		items = append(items, a.items[index])
	}
	return items
}

// Outcome returns how the stream ended: with a terminal event, or with a failure,
// which is the error event that described it. Of a failed response only the error event is
// returned if there was one. Both are nil if the end is missing. A terminal event
// without a response is a TypeError, unless its type says that the response has
// failed.
func (a *EventAccumulator) Outcome() (terminal *jsonx.Object, failure *jsonx.Object, err error) {
	if a.terminal != nil {
		failed, err := isFailed(a.terminal)
		if err != nil {
			return nil, nil, err
		}
		if failed && a.failure != nil {
			return nil, a.failure, nil
		}
		return a.terminal, nil, nil
	}
	if a.failure != nil {
		return nil, a.failure, nil
	}
	return nil, nil, nil
}

func isFailed(terminal *jsonx.Object) (bool, error) {
	if kind, _ := terminal.String("type"); kind == "response.failed" {
		return true, nil
	}
	response, err := common.ReadableObject(terminal.Field("response"), "status")
	status, _ := response.String("status")
	return status == "failed", err
}

func errorMessage(event *jsonx.Object) (string, error) {
	if message, ok := event.Get("message"); ok {
		if message == jsonx.Undefined {
			return "", nil
		}
		return common.ToString(message)
	}
	detail, err := common.ReadableObject(event.Field("error"), "message")
	if err != nil {
		return "", err
	}
	message := detail.Field("message")
	if message == jsonx.Undefined {
		return "", nil
	}
	return common.ToString(message)
}

// Result returns the response of the terminal event as it is, even if it lacks
// items that [EventAccumulator.OutputItems] has. Upstreams can make it something
// other than an object, or [jsonx.Undefined] by leaving it out. A failure is
// returned as a [*common.EventError].
func (a *EventAccumulator) Result() (jsonx.Value, error) {
	terminal, failure, err := a.Outcome()
	switch {
	case err != nil:
		return nil, err
	case failure != nil:
		message, err := errorMessage(failure)
		if err != nil {
			return nil, err
		}
		return nil, &common.EventError{Message: message, Event: failure}
	case terminal == nil:
		return nil, errors.New(MissingTerminalMessage)
	}
	return terminal.Field("response"), nil
}

// Reassemble returns the response described by events, reading up to the
// terminal event. See [EventAccumulator.Result].
func Reassemble(events iter.Seq2[*jsonx.Object, error]) (jsonx.Value, error) {
	accumulator := NewEventAccumulator()
	for event, err := range events {
		if err != nil {
			return nil, err
		}
		if err := accumulator.Accept(event); err != nil {
			return nil, err
		}
		if IsTerminalEvent(event) {
			break
		}
	}
	return accumulator.Result()
}

// CollectResult is [Reassemble] for frames, whose end marker is ignored.
func CollectResult(frames iter.Seq2[common.ProtocolFrame[*jsonx.Object], error]) (jsonx.Value, error) {
	return Reassemble(func(yield func(*jsonx.Object, error) bool) {
		for frame, err := range frames {
			if err == nil && frame.Done {
				continue
			}
			if !yield(frame.Event, err) || err != nil {
				return
			}
		}
	})
}
