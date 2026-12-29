package lowering

import (
	"log/slog"
	"math"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

// NewStreamRestorer returns a restorer for a response to the lowered request.
// newItemID creates the ID of a custom_tool_call item for which the upstream
// states none.
func (t *ResponsesCustomTools) NewStreamRestorer(newItemID func() string, logger *slog.Logger) StreamRestorer {
	return &responsesRestorer{
		plan: t.plan, newItemID: newItemID, logger: logger,
		byIndex: map[int64]*responsesCall{}, byID: map[string]*responsesCall{}, clientIDs: map[string]string{},
	}
}

type responsesRestorer struct {
	plan      *responsesPlan
	newItemID func() string
	logger    *slog.Logger
	byIndex   map[int64]*responsesCall
	byID      map[string]*responsesCall // by upstream item ID
	clientIDs map[string]string         // by upstream item ID

	// Events are renumbered once one has had a number, because their count
	// changes.
	numbered     bool
	nextSequence int64
}

// responsesCall is a function call that stands for a custom tool call.
type responsesCall struct {
	upstreamID      string // the ID when it is a string; may be empty
	upstreamIDValue jsonx.Value
	hasUpstreamID   bool
	clientID        string
	tool            *responsesTool
	arguments       jsonx.Value
	inputDone       bool         // the input events have been sent
	input           *jsonx.Value // set once known
}

func (r *responsesRestorer) Flush() []*jsonx.Object { return nil }

func (r *responsesRestorer) Push(event *jsonx.Object) ([]*jsonx.Object, error) {
	if jsonx.IsNumber(event.Field("sequence_number")) {
		r.numbered = true
	}
	events, err := r.restore(event)
	if err != nil {
		return nil, err
	}
	if r.numbered {
		for i, event := range events {
			events[i] = with(event, jsonx.M("sequence_number", jsonx.Int(r.nextSequence)))
			r.nextSequence++
		}
	}
	return events, nil
}

func (r *responsesRestorer) restore(event *jsonx.Object) ([]*jsonx.Object, error) {
	unchanged := []*jsonx.Object{event}
	var item *jsonx.Object
	var index int64
	switch typeOf(event) {
	case "response.output_item.added", "response.output_item.done":
		var err error
		if index, err = outputIndex(event); err != nil {
			return nil, err
		}
		if item, err = common.ReadableObject(event.Field("item"), "type"); err != nil {
			return nil, err
		}
	}
	switch typeOf(event) {
	case "response.output_item.added":
		if isToolList(item) {
			return r.restoreToolList(event, item)
		}
		if typeOf(item) != "function_call" {
			return unchanged, nil
		}
		tool, err := r.plan.resolveCall(item)
		if err != nil {
			return nil, err
		}
		if tool == nil {
			return unchanged, nil
		}
		call, err := r.track(index, item.Field("id"), tool)
		if err != nil {
			return nil, err
		}
		arguments := item.Field("arguments")
		if isNullish(arguments) {
			arguments = ""
		}
		call.arguments = arguments
		return []*jsonx.Object{with(event, jsonx.M("item", toClientCustomToolCall(item, call.clientID, tool, "")))}, nil

	case "response.output_item.done":
		if isToolList(item) {
			return r.restoreToolList(event, item)
		}
		if typeOf(item) != "function_call" {
			return unchanged, nil
		}
		return r.finishItem(event, item, index)

	case "response.function_call_arguments.delta":
		call, err := r.lookupEvent(event)
		if err != nil {
			return nil, err
		}
		if call == nil {
			return unchanged, nil
		}
		if err := call.appendArguments(event.Field("delta")); err != nil {
			return nil, err
		}
		return nil, nil

	case "response.function_call_arguments.done":
		call, err := r.lookupEvent(event)
		if err != nil {
			return nil, err
		}
		if call == nil {
			name, ok := event.String("name")
			if !ok {
				return unchanged, nil
			}
			tool, err := r.plan.resolveCall(jsonx.NewObject(jsonx.M("name", name)))
			if err != nil {
				return nil, err
			}
			if tool == nil {
				return unchanged, nil
			}
			index, err := outputIndex(event)
			if err != nil {
				return nil, err
			}
			call, err = r.track(index, event.Field("item_id"), tool)
			if err != nil {
				return nil, err
			}
		}
		input, err := r.unwrap(event, call)
		if err != nil {
			return nil, err
		}
		call.setInput(input)
		return call.inputEvents(event.Field("output_index")), nil

	case "response.output_item.interrupted":
		call, err := r.lookupEvent(event)
		if err != nil {
			return nil, err
		}
		if call == nil {
			return unchanged, nil
		}
		return []*jsonx.Object{with(event, jsonx.M("item_id", call.clientID))}, nil

	case "response.queued", "response.created", "response.in_progress",
		"response.completed", "response.incomplete", "response.failed":
		response, err := common.ReadableObject(event.Field("response"), "output")
		if err != nil {
			return nil, err
		}
		if response == nil {
			return nil, jsonx.TypeErrorf("Cannot read properties of undefined (reading 'map')")
		}
		if response, err = r.restoreResponse(response); err != nil {
			return nil, err
		}
		return []*jsonx.Object{with(event, jsonx.M("response", response))}, nil
	}
	return unchanged, nil
}

func outputIndex(event *jsonx.Object) (int64, error) {
	return jsonx.RequireNonNegativeSafeInteger(event.Field("output_index"), "OpenAI Responses output_index")
}

func (r *responsesRestorer) track(index int64, upstreamID jsonx.Value, tool *responsesTool) (*responsesCall, error) {
	clientID, err := r.clientID(upstreamID)
	if err != nil {
		return nil, err
	}
	id, isString := upstreamID.(string)
	call := &responsesCall{
		upstreamID: id, upstreamIDValue: upstreamID, hasUpstreamID: upstreamID != jsonx.Undefined,
		clientID: clientID, tool: tool, arguments: "",
	}
	r.byIndex[index] = call
	if isString && id != "" {
		r.byID[id] = call
	}
	return call, nil
}

func (r *responsesRestorer) clientID(value jsonx.Value) (string, error) {
	if value == nil {
		return "", jsonx.TypeErrorf("Cannot read properties of null (reading 'startsWith')")
	}
	upstreamID, ok := value.(string)
	if !ok && value != jsonx.Undefined {
		return "", jsonx.TypeErrorf("id.startsWith is not a function")
	}
	if id, ok := r.clientIDs[upstreamID]; ok {
		return id, nil
	}
	id := toClientCustomToolCallID(upstreamID, r.newItemID)
	if upstreamID != "" {
		r.clientIDs[upstreamID] = id
	}
	return id, nil
}

func (r *responsesRestorer) lookup(index int64, upstreamID jsonx.Value) *responsesCall {
	if upstreamID == jsonx.Undefined || upstreamID == "" {
		return r.byIndex[index]
	}
	if id, ok := upstreamID.(string); ok {
		if call := r.byID[id]; call != nil {
			return call
		}
	}
	call := r.byIndex[index]
	if call == nil {
		return nil
	}
	if call.hasUpstreamID && !strictEqual(upstreamID, call.upstreamIDValue) {
		return nil
	}
	return call
}

func strictEqual(a, b jsonx.Value) bool {
	switch a := a.(type) {
	case nil:
		return b == nil
	case bool:
		other, ok := b.(bool)
		return ok && a == other
	case string:
		other, ok := b.(string)
		return ok && a == other
	case jsonx.Number:
		other, ok := b.(jsonx.Number)
		return ok && a.Float64() == other.Float64()
	case *jsonx.Object:
		other, ok := b.(*jsonx.Object)
		return ok && a == other
	case *jsonx.Array:
		other, ok := b.(*jsonx.Array)
		return ok && a == other
	}
	return false
}

// lookupEvent finds the call that an event with output_index and item_id
// concerns, or nil.
func (r *responsesRestorer) lookupEvent(event *jsonx.Object) (*responsesCall, error) {
	index, err := outputIndex(event)
	if err != nil {
		return nil, err
	}
	return r.lookup(index, event.Field("item_id")), nil
}

// unwrap returns the input of a call according to the complete arguments in
// holder or, if they are the empty string, to those received in pieces.
func (r *responsesRestorer) unwrap(holder *jsonx.Object, call *responsesCall) (jsonx.Value, error) {
	arguments := holder.Field("arguments")
	if arguments == "" && call != nil {
		arguments = call.arguments
	}
	if _, err := common.ReadableObject(arguments, "length"); err != nil {
		return nil, err
	}
	if zeroLength(arguments) {
		return "", nil
	}
	if text, ok := arguments.(string); ok {
		return UnwrapCustomToolInput(text, r.logger), nil
	}
	return arguments, nil
}

// zeroLength reports whether arguments.length === 0.
func zeroLength(arguments jsonx.Value) bool {
	switch arguments := arguments.(type) {
	case *jsonx.Array:
		return arguments != nil && arguments.Len() == 0
	case *jsonx.Object:
		if arguments == nil {
			return false
		}
		length, ok := arguments.Field("length").(jsonx.Number)
		return ok && length.Float64() == 0
	}
	return false
}

// appendArguments adds a piece of arguments as JavaScript's += does.
func (c *responsesCall) appendArguments(value jsonx.Value) error {
	left, err := toPrimitive(c.arguments)
	if err != nil {
		return err
	}
	right, err := toPrimitive(value)
	if err != nil {
		return err
	}
	leftText, leftIsString := left.(string)
	rightText, rightIsString := right.(string)
	if !leftIsString && !rightIsString {
		c.arguments = jsonx.Float(toNumber(left) + toNumber(right))
		return nil
	}
	if !leftIsString {
		if leftText, err = common.ToString(left); err != nil {
			return err
		}
	}
	if !rightIsString {
		if rightText, err = common.ToString(right); err != nil {
			return err
		}
	}
	c.arguments = jsonx.Concat(leftText, rightText)
	return nil
}

func toPrimitive(value jsonx.Value) (jsonx.Value, error) {
	switch value.(type) {
	case *jsonx.Object, *jsonx.Array, common.NativeFunction:
		text, err := common.ToString(value)
		if err != nil {
			return nil, err
		}
		return text, nil
	}
	return value, nil
}

func toNumber(value jsonx.Value) float64 {
	switch value := value.(type) {
	case jsonx.Number:
		return value.Float64()
	case bool:
		if value {
			return 1
		}
		return 0
	case nil:
		return 0
	}
	return math.NaN()
}

func (c *responsesCall) setInput(input jsonx.Value) { c.input = &input }

// inputEvents returns the events that deliver the input. outputIndex is that of
// the event that they replace or precede, as written.
func (c *responsesCall) inputEvents(outputIndex jsonx.Value) []*jsonx.Object {
	c.inputDone = true
	event := func(kind, field string) *jsonx.Object {
		return jsonx.NewObject(
			jsonx.M("type", kind),
			jsonx.M("item_id", c.clientID),
			jsonx.M("output_index", outputIndex),
			jsonx.M(field, *c.input),
		)
	}
	done := event("response.custom_tool_call_input.done", "input")
	if *c.input == "" {
		return []*jsonx.Object{done}
	}
	return []*jsonx.Object{event("response.custom_tool_call_input.delta", "delta"), done}
}

func (r *responsesRestorer) finishItem(event, item *jsonx.Object, index int64) ([]*jsonx.Object, error) {
	upstreamID := item.Field("id")
	call := r.lookup(index, upstreamID)
	var events []*jsonx.Object
	switch {
	case call == nil:
		tool, err := r.plan.resolveCall(item)
		if err != nil {
			return nil, err
		}
		if tool == nil {
			return []*jsonx.Object{event}, nil
		}
		call, err = r.track(index, upstreamID, tool)
		if err != nil {
			return nil, err
		}
		input, err := r.unwrap(item, call)
		if err != nil {
			return nil, err
		}
		call.setInput(input)
	case !call.inputDone:
		input, err := r.unwrap(item, call)
		if err != nil {
			return nil, err
		}
		call.setInput(input)
		if call.arguments != "" {
			events = call.inputEvents(event.Field("output_index"))
		}
	}
	return append(events, with(event, jsonx.M("item", toClientCustomToolCall(item, call.clientID, call.tool, *call.input)))), nil
}

func (r *responsesRestorer) restoreToolList(event, item *jsonx.Object) ([]*jsonx.Object, error) {
	item, err := r.withRestoredTools(item)
	if err != nil {
		return nil, err
	}
	return []*jsonx.Object{with(event, jsonx.M("item", item))}, nil
}

func (r *responsesRestorer) withRestoredTools(item *jsonx.Object) (*jsonx.Object, error) {
	tools, err := r.plan.restoreTools(item.Field("tools"))
	if err != nil {
		return nil, err
	}
	return with(item, jsonx.M("tools", tools)), nil
}

func (r *responsesRestorer) restoreResponse(response *jsonx.Object) (*jsonx.Object, error) {
	value := response.Field("output")
	if _, err := common.ReadableObject(value, "map"); err != nil {
		return nil, err
	}
	output, ok := value.(*jsonx.Array)
	if !ok {
		return nil, jsonx.TypeErrorf("response.output.map is not a function")
	}
	output, err := mapElements(output, func(i int, item *jsonx.Object) (*jsonx.Object, error) {
		return r.restoreOutputItem(item, int64(i))
	})
	if err != nil {
		return nil, err
	}
	restored := response.ShallowCopy()
	restored.Set("output", output)
	if tools := response.Field("tools"); !isNullish(tools) {
		tools, err := r.plan.restoreTools(tools)
		if err != nil {
			return nil, err
		}
		restored.Set("tools", tools)
	}
	if choice, ok := response.Get("tool_choice"); ok {
		choice, err := r.plan.restoreToolChoice(choice)
		if err != nil {
			return nil, err
		}
		restored.Set("tool_choice", choice)
	}
	return restored, nil
}

func (r *responsesRestorer) restoreOutputItem(item *jsonx.Object, index int64) (*jsonx.Object, error) {
	if isToolList(item) {
		return r.withRestoredTools(item)
	}
	if typeOf(item) != "function_call" {
		return item, nil
	}
	rawID := item.Field("id")
	if call := r.lookup(index, rawID); call != nil {
		input := call.input
		if input == nil {
			unwrapped, err := r.unwrap(item, call)
			if err != nil {
				return nil, err
			}
			input = &unwrapped
		}
		return toClientCustomToolCall(item, call.clientID, call.tool, *input), nil
	}
	tool, err := r.plan.resolveCall(item)
	if tool == nil || err != nil {
		return item, err
	}
	input, err := r.unwrap(item, nil)
	if err != nil {
		return nil, err
	}
	id, err := r.clientID(rawID)
	if err != nil {
		return nil, err
	}
	return toClientCustomToolCall(item, id, tool, input), nil
}
