package lowering

import (
	"log/slog"
	"maps"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

// Assigning __proto__ to an ordinary JS object creates no own property.
var knownToolCallDeltaKeys = []string{"index", "id", "type", "function", "custom", "__proto__"}

// NewStreamRestorer returns a restorer for a response to the lowered request.
//
// The input of a custom tool call is only known once its wrapper is complete.
// The restorer therefore announces a call with empty input and delivers all of
// the input when the choice ends.
func (t *ChatCustomTools) NewStreamRestorer(logger *slog.Logger) StreamRestorer {
	return &chatRestorer{t.originalByWire, logger, map[int64]*chatChoice{}}
}

type chatRestorer struct {
	originalByWire map[string]string
	logger         *slog.Logger
	choices        map[int64]*chatChoice
}

type chatChoice struct {
	tracked      map[int64]*chatCustomCall // known to be custom tool calls
	passthrough  map[int64]bool            // known to be something else
	unresolved   map[int64][]*jsonx.Object // deltas of calls without a name so far
	lastEnvelope *jsonx.Object
}

type chatCustomCall struct {
	arguments common.TextAccumulator
	flushed   bool
}

func (r *chatRestorer) Push(event *jsonx.Object) ([]*jsonx.Object, error) {
	if _, isError := common.OpenAIErrorPayloadMessage(event); isError {
		clear(r.choices)
		return []*jsonx.Object{event}, nil
	}
	choices, _ := event.Array("choices")
	if choices.Len() == 0 {
		return []*jsonx.Object{event}, nil
	}

	envelope := without(event, "usage", "choices")
	preFinish, main := jsonx.NewArray(), jsonx.NewArray()
	modified := false
	for _, value := range choices.All() {
		choice, err := common.ReadableObject(value, "index")
		if err != nil {
			return nil, err
		}
		index, err := jsonx.RequireNonNegativeSafeInteger(choice.Field("index"), "Chat Completions choice index")
		if err != nil {
			return nil, err
		}
		state := r.choice(index)
		state.lastEnvelope = envelope
		delta, _ := choice.Object("delta")
		calls, callsModified, err := r.restoreToolCalls(state, delta)
		if err != nil {
			return nil, err
		}

		finishReason, _ := choice.String("finish_reason")
		if finishReason != "" {
			if pending := r.drain(state); len(pending) > 0 {
				if !callsModified && !chatIterable(delta.Field("tool_calls")) {
					return nil, jsonx.TypeErrorf("openingNonTerminal is not iterable")
				}
				modified = true
				preFinish.Append(flushedChoice(choice.Field("index"), without(delta, "tool_calls"), mergeCalls(calls, pending)))
				if deltaToolCalls(delta).Len() > 0 || hasOtherFields(delta) {
					choice = with(choice, jsonx.M("delta", jsonx.NewObject()))
				}
				main.Append(choice)
				continue
			}
		}
		if !callsModified {
			main.Append(choice)
			continue
		}
		modified = true
		if finishReason == "" && isNullish(choice.Field("logprobs")) && !hasOtherFields(delta) && len(calls) == 0 {
			continue
		}
		main.Append(with(choice, jsonx.M("delta", withToolCalls(without(delta, "tool_calls"), calls))))
	}

	if !modified {
		return []*jsonx.Object{event}, nil
	}
	var events []*jsonx.Object
	if preFinish.Len() > 0 {
		events = append(events, with(envelope, jsonx.M("choices", preFinish)))
	}
	if main.Len() > 0 || !isNullish(event.Field("usage")) {
		events = append(events, with(event, jsonx.M("choices", main)))
	}
	return events, nil
}

func (r *chatRestorer) Flush() []*jsonx.Object {
	var events []*jsonx.Object
	for _, index := range slices.Sorted(maps.Keys(r.choices)) {
		state := r.choices[index]
		if pending := r.drain(state); len(pending) > 0 {
			choice := flushedChoice(jsonx.Int(index), jsonx.NewObject(), pending)
			events = append(events, with(state.lastEnvelope, jsonx.M("choices", jsonx.NewArray(choice))))
		}
	}
	return events
}

func (r *chatRestorer) choice(index int64) *chatChoice {
	state := r.choices[index]
	if state == nil {
		state = &chatChoice{
			tracked:     map[int64]*chatCustomCall{},
			passthrough: map[int64]bool{},
			unresolved:  map[int64][]*jsonx.Object{},
		}
		r.choices[index] = state
	}
	return state
}

func deltaToolCalls(delta *jsonx.Object) *jsonx.Array {
	calls, _ := delta.Array("tool_calls")
	return calls
}

// restoreToolCalls returns the calls to send in place of those in delta.
// modified is false if they are the same.
func (r *chatRestorer) restoreToolCalls(state *chatChoice, delta *jsonx.Object) (calls []*jsonx.Object, modified bool, err error) {
	for _, value := range deltaToolCalls(delta).All() {
		call, err := common.ReadableObject(value, "index")
		if err != nil {
			return nil, false, err
		}
		index, err := jsonx.RequireNonNegativeSafeInteger(call.Field("index"), "Chat Completions tool call index")
		if err != nil {
			return nil, false, err
		}
		if state.passthrough[index] {
			calls = append(calls, call)
			continue
		}
		function, _ := call.Object("function")
		if tracked := state.tracked[index]; tracked != nil {
			modified = true
			arguments, _ := function.String("arguments")
			tracked.arguments.Append(arguments)
			extras := toolCallExtras(call)
			if call.Has("id") || extras.Len() > 0 {
				calls = append(calls, with(extras,
					jsonx.M("index", jsonx.Int(index)), jsonx.M("id", call.Field("id"))))
			}
			continue
		}
		name, _ := function.String("name")
		originalName, isCustom := r.originalByWire[name]
		isNative := typeOf(call) == "custom" || call.Has("custom")
		if !isNative && name == "" {
			modified = true
			state.unresolved[index] = append(state.unresolved[index], call)
			continue
		}
		earlier := state.unresolved[index]
		delete(state.unresolved, index)
		if isNative || !isCustom {
			modified = modified || len(earlier) > 0
			state.passthrough[index] = true
			calls = append(append(calls, earlier...), call)
			continue
		}

		modified = true
		tracked := &chatCustomCall{}
		state.tracked[index] = tracked
		opening, id := jsonx.NewObject(), jsonx.Undefined
		for _, piece := range append(earlier, call) {
			opening.Assign(toolCallExtras(piece))
			if value, ok := piece.Get("id"); ok {
				id = value
			}
			function, _ := piece.Object("function")
			arguments, _ := function.String("arguments")
			tracked.arguments.Append(arguments)
		}
		calls = append(calls, with(opening,
			jsonx.M("index", jsonx.Int(index)),
			jsonx.M("id", id),
			jsonx.M("type", "custom"),
			jsonx.M("custom", jsonx.NewObject(jsonx.M("name", originalName), jsonx.M("input", ""))),
		))
	}
	return calls, modified, nil
}

func toolCallExtras(call *jsonx.Object) *jsonx.Object {
	return without(call, knownToolCallDeltaKeys...)
}

func hasOtherFields(delta *jsonx.Object) bool { return without(delta, "tool_calls").Len() > 0 }

func isNullish(value jsonx.Value) bool { return value == nil || value == jsonx.Undefined }

// drain returns everything that has been held back in a choice.
func (r *chatRestorer) drain(state *chatChoice) []*jsonx.Object {
	var pending []*jsonx.Object
	for _, index := range slices.Sorted(maps.Keys(state.unresolved)) {
		pending = append(pending, state.unresolved[index]...)
	}
	clear(state.unresolved)
	for _, index := range slices.Sorted(maps.Keys(state.tracked)) {
		call := state.tracked[index]
		if call.flushed {
			continue
		}
		call.flushed = true
		if input := UnwrapCustomToolInput(call.arguments.String(), r.logger); input != "" {
			pending = append(pending, jsonx.NewObject(
				jsonx.M("index", jsonx.Int(index)),
				jsonx.M("custom", jsonx.NewObject(jsonx.M("input", input))),
			))
		}
	}
	return pending
}

// mergeCalls adds pending deltas to calls, combining the input of a custom call
// with an earlier delta of the same call.
func mergeCalls(calls, pending []*jsonx.Object) []*jsonx.Object {
	merged := slices.Clone(calls)
	for _, delta := range pending {
		at := -1
		if delta.Has("custom") {
			at = slices.IndexFunc(merged, func(call *jsonx.Object) bool { return call.Field("index") == delta.Field("index") })
		}
		if at < 0 {
			merged = append(merged, delta)
			continue
		}
		addition, _ := delta.Object("custom")
		custom, _ := merged[at].Object("custom")
		custom = custom.ShallowCopy()
		custom.Assign(addition)
		merged[at] = with(merged[at], jsonx.M("custom", custom))
	}
	return merged
}

func flushedChoice(index jsonx.Value, delta *jsonx.Object, calls []*jsonx.Object) *jsonx.Object {
	return jsonx.NewObject(
		jsonx.M("index", index),
		jsonx.M("delta", withToolCalls(delta, calls)),
		jsonx.M("finish_reason", nil),
		jsonx.M("logprobs", nil),
	)
}

// withToolCalls adds calls to delta, if there are any, and returns it.
func withToolCalls(delta *jsonx.Object, calls []*jsonx.Object) *jsonx.Object {
	if len(calls) > 0 {
		array := jsonx.NewArray()
		for _, call := range calls {
			array.Append(call)
		}
		delta.Set("tool_calls", array)
	}
	return delta
}
