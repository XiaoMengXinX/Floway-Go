package openairesponses

import (
	"fmt"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

// ExpandOptions change how [ResultToEvents] describes a response.
type ExpandOptions struct {
	// GenericItems gives every output item just its added and done events, both
	// with the complete item.
	GenericItems bool
	// Terminal is the type of the last event. If empty it follows from the
	// status of the response.
	Terminal string
}

// ResultToEvents returns the events of a stream that would have produced a
// complete response. They share values with it. Errors are those that clients
// of the reference implementation observe for a malformed response.
func ResultToEvents(response jsonx.Value, options ExpandOptions) ([]*jsonx.Object, error) {
	events, err := expand(response, options)
	if err != nil {
		return nil, err
	}
	var sequence sequencer
	for i, event := range events {
		events[i] = sequence.stampNext(event)
	}
	return events, nil
}

// CompactionToEvents is [ResultToEvents] for the result of a compaction, which
// has no status.
func CompactionToEvents(compaction jsonx.Value) ([]*jsonx.Object, error) {
	return ResultToEvents(compaction, ExpandOptions{GenericItems: true, Terminal: "response.completed"})
}

// expand returns the events without sequence numbers.
func expand(value jsonx.Value, options ExpandOptions) ([]*jsonx.Object, error) {
	switch value {
	case nil, (*jsonx.Object)(nil):
		return nil, jsonx.TypeErrorf("Cannot destructure property 'error' of 'response' as it is null.")
	case jsonx.Undefined:
		return nil, jsonx.TypeErrorf("Cannot destructure property 'error' of 'response' as it is undefined.")
	}
	response, _ := value.(*jsonx.Object)
	snapshot := startSnapshot(response)
	events := []*jsonx.Object{
		newEvent("response.created", jsonx.M("response", snapshot)),
		newEvent("response.in_progress", jsonx.M("response", snapshot)),
	}
	output, err := arrayMember(response, "response", "output", "flatMap")
	if err != nil {
		return nil, err
	}
	for i, value := range output.All() {
		expandItem := outputItemEvents
		if options.GenericItems {
			expandItem = genericItemEvents
		}
		itemEvents, err := expandItem(value, i)
		if err != nil {
			return nil, err
		}
		events = append(events, itemEvents...)
	}
	terminal := options.Terminal
	if terminal == "" {
		if terminal, err = terminalEventName(response); err != nil {
			return nil, err
		}
	}
	return append(events, newEvent(terminal, jsonx.M("response", value))), nil
}

func newEvent(kind string, members ...jsonx.Member) *jsonx.Object {
	event := jsonx.NewObject(jsonx.M("type", kind))
	for _, member := range members {
		event.Set(member.Key, member.Value)
	}
	return event
}

// arrayMember returns owner[key] for calling the given array method on it.
func arrayMember(owner *jsonx.Object, name, key, method string) (*jsonx.Array, error) {
	value := owner.Field(key)
	array, ok := value.(*jsonx.Array)
	if ok {
		return array, nil
	}
	if _, err := common.ReadableObject(value, method); err != nil {
		return nil, err
	}
	if name != "" {
		key = name + "." + key
	}
	return nil, jsonx.TypeErrorf("%s.%s is not a function", key, method)
}

// hasLength reports whether text is not empty. It fails like reading the length
// of a missing text does.
func hasLength(text jsonx.Value) (bool, error) {
	object, err := common.ReadableObject(text, "length")
	if object != nil {
		length := object.Field("length")
		if flag, ok := length.(bool); ok {
			return flag, nil
		}
		literal, err := common.ToString(length)
		if err != nil {
			return false, err
		}
		return zodx.ToNumber(literal) > 0, nil
	}
	content, _ := text.(string)
	array, _ := text.(*jsonx.Array)
	return content != "" || array.Len() > 0, err
}

func startSnapshot(response *jsonx.Object) *jsonx.Object {
	snapshot := jsonx.NewObject()
	snapshot.Assign(response)
	for _, key := range []string{"error", "incomplete_details", "output"} {
		snapshot.Delete(key)
	}
	snapshot.Set("status", "in_progress")
	snapshot.Set("output", jsonx.NewArray())
	snapshot.Set("error", nil)
	snapshot.Set("incomplete_details", nil)
	return snapshot
}

func terminalEventName(response *jsonx.Object) (string, error) {
	status := response.Field("status")
	switch status {
	case "completed", "failed", "incomplete":
		return fmt.Sprintf("response.%s", status), nil
	case "queued", "in_progress", "cancelled":
		return "", jsonx.TypeErrorf("Cannot expand nonterminal OpenAI Responses status '%s' into terminal events", status)
	case jsonx.Undefined:
		return "", jsonx.TypeErrorf("OpenAI Responses result states no terminal status (got undefined)")
	}
	return "", jsonx.TypeErrorf("OpenAI Responses result states no terminal status (got %s)", common.JSONText(status))
}

func outputItemEvents(value jsonx.Value, index int) ([]*jsonx.Object, error) {
	item, err := common.ReadableObject(value, "type")
	if err != nil {
		return nil, err
	}
	switch kind, _ := item.String("type"); kind {
	case "message":
		return messageEvents(item, index)
	case "reasoning":
		return reasoningEvents(item, index)
	case "function_call":
		return functionCallEvents(item, index)
	case "custom_tool_call":
		return customToolCallEvents(item, index)
	case "web_search_call":
		start, end := WebSearchCallEvents(item, index)
		return append(start, end...), nil
	case "image_generation_call":
		start, end := ImageGenerationCallEvents(item, index)
		return append(start, end...), nil
	}
	return genericItemEvents(value, index)
}

func genericItemEvents(item jsonx.Value, index int) ([]*jsonx.Object, error) {
	return []*jsonx.Object{itemAdded(item, index), itemDone(item, index)}, nil
}

func itemAdded(item jsonx.Value, index int) *jsonx.Object {
	return newEvent("response.output_item.added", jsonx.M("output_index", jsonx.Int(int64(index))), jsonx.M("item", item))
}

func itemDone(item jsonx.Value, index int) *jsonx.Object {
	return newEvent("response.output_item.done", jsonx.M("output_index", jsonx.Int(int64(index))), jsonx.M("item", item))
}

// itemExpansion collects the events of one output item.
type itemExpansion struct {
	item   *jsonx.Object
	index  int
	events []*jsonx.Object
}

func expandItem(item *jsonx.Object, index int, added *jsonx.Object) *itemExpansion {
	return &itemExpansion{item: item, index: index, events: []*jsonx.Object{itemAdded(added, index)}}
}

// add appends an event about the item.
func (e *itemExpansion) add(kind string, members ...jsonx.Member) {
	members = append([]jsonx.Member{
		jsonx.M("item_id", e.item.Field("id")), jsonx.M("output_index", jsonx.Int(int64(e.index))),
	}, members...)
	e.events = append(e.events, newEvent(kind, members...))
}

func (e *itemExpansion) finish() []*jsonx.Object { return append(e.events, itemDone(e.item, e.index)) }

func messageEvents(item *jsonx.Object, index int) ([]*jsonx.Object, error) {
	content, err := arrayMember(item, "item", "content", "map")
	if err != nil {
		return nil, err
	}
	parts := make([]*jsonx.Object, content.Len())
	shells := jsonx.NewArray()
	for i, value := range content.All() {
		if parts[i], err = common.ReadableObject(value, "type"); err != nil {
			return nil, err
		}
		shells.Append(partShell(parts[i]))
	}
	expansion := expandItem(item, index, jsonx.NewObject(
		jsonx.M("type", item.Field("type")), jsonx.M("id", item.Field("id")), jsonx.M("status", "in_progress"),
		jsonx.M("role", "assistant"), jsonx.M("content", shells),
	))
	for i, value := range content.All() {
		contentIndex := jsonx.M("content_index", jsonx.Int(int64(i)))
		kind, field := partKind(parts[i])
		text := parts[i].Field(field)
		streamed, err := hasLength(text)
		if err != nil {
			return nil, err
		}
		expansion.add("response.content_part.added", contentIndex, jsonx.M("part", partShell(parts[i])))
		if streamed {
			expansion.add("response."+kind+".delta", contentIndex, jsonx.M("delta", text))
		}
		expansion.add("response."+kind+".done", contentIndex, jsonx.M(field, text))
		expansion.add("response.content_part.done", contentIndex, jsonx.M("part", value))
	}
	return expansion.finish(), nil
}

// partKind returns how a part of a message is described and which member has its
// text. Everything but output_text counts as a refusal, so other parts, such as
// those of a user message, fail for lack of a refusal text.
func partKind(part *jsonx.Object) (kind, field string) {
	if kind, _ := part.String("type"); kind == "output_text" {
		return kind, "text"
	}
	return "refusal", "refusal"
}

func partShell(part *jsonx.Object) *jsonx.Object {
	kind, field := partKind(part)
	shell := jsonx.NewObject(jsonx.M("type", kind), jsonx.M(field, ""))
	if kind == "output_text" {
		shell.Set("annotations", jsonx.NewArray())
	}
	return shell
}

func reasoningEvents(item *jsonx.Object, index int) ([]*jsonx.Object, error) {
	expansion := expandItem(item, index, jsonx.NewObject(
		jsonx.M("type", "reasoning"), jsonx.M("id", item.Field("id")), jsonx.M("summary", jsonx.NewArray()),
	))
	summary, err := arrayMember(item, "item", "summary", "forEach")
	if err != nil {
		return nil, err
	}
	for i, value := range summary.All() {
		part, err := common.ReadableObject(value, "text")
		if err != nil {
			return nil, err
		}
		text := part.Field("text")
		streamed, err := hasLength(text)
		if err != nil {
			return nil, err
		}
		summaryIndex := jsonx.M("summary_index", jsonx.Int(int64(i)))
		expansion.add("response.reasoning_summary_part.added", summaryIndex,
			jsonx.M("part", jsonx.NewObject(jsonx.M("type", "summary_text"), jsonx.M("text", ""))))
		if streamed {
			expansion.add("response.reasoning_summary_text.delta", summaryIndex, jsonx.M("delta", text))
			expansion.add("response.reasoning_summary_text.done", summaryIndex, jsonx.M("text", text))
		}
		expansion.add("response.reasoning_summary_part.done", summaryIndex, jsonx.M("part", value))
	}
	return expansion.finish(), nil
}

func functionCallEvents(item *jsonx.Object, index int) ([]*jsonx.Object, error) {
	added := item.ShallowCopy()
	added.Set("arguments", "")
	added.Set("status", "in_progress")
	return callEvents(item, index, added, "response.function_call_arguments", "arguments")
}

func customToolCallEvents(item *jsonx.Object, index int) ([]*jsonx.Object, error) {
	added := item.ShallowCopy()
	added.Set("input", "")
	return callEvents(item, index, added, "response.custom_tool_call_input", "input")
}

// callEvents describes a tool call whose member field is streamed.
func callEvents(item *jsonx.Object, index int, added *jsonx.Object, eventPrefix, field string) ([]*jsonx.Object, error) {
	if item.Field("id") == jsonx.Undefined {
		kind, _ := item.String("type")
		return nil, fmt.Errorf("OpenAI Responses %s output item is missing its id", kind)
	}
	text := item.Field(field)
	streamed, err := hasLength(text)
	if err != nil {
		return nil, err
	}
	expansion := expandItem(item, index, added)
	if streamed {
		expansion.add(eventPrefix+".delta", jsonx.M("delta", text))
	}
	expansion.add(eventPrefix+".done", jsonx.M(field, text))
	return expansion.finish(), nil
}

// WebSearchCallEvents returns the events that announce a finished
// web_search_call item and those that complete it, without sequence numbers. The
// former depend only on the ID and action of the item, so that they can be sent
// before the search has run.
func WebSearchCallEvents(item *jsonx.Object, index int) (start, end []*jsonx.Object) {
	added := jsonx.NewObject(
		jsonx.M("type", "web_search_call"), jsonx.M("id", item.Field("id")), jsonx.M("status", "in_progress"),
		jsonx.M("action", item.Field("action")),
	)
	start = []*jsonx.Object{
		itemAdded(added, index),
		itemProgress("response.web_search_call.in_progress", item, index),
		itemProgress("response.web_search_call.searching", item, index),
	}
	return start, []*jsonx.Object{
		itemProgress("response.web_search_call.completed", item, index),
		itemDone(item, index),
	}
}

// ImageGenerationCallEvents is [WebSearchCallEvents] for image_generation_call
// items. The start events depend only on the ID.
func ImageGenerationCallEvents(item *jsonx.Object, index int) (start, end []*jsonx.Object) {
	added := jsonx.NewObject(
		jsonx.M("type", "image_generation_call"), jsonx.M("id", item.Field("id")), jsonx.M("status", "in_progress"),
		jsonx.M("result", nil),
	)
	start = []*jsonx.Object{
		itemAdded(added, index),
		itemProgress("response.image_generation_call.in_progress", item, index),
		itemProgress("response.image_generation_call.generating", item, index),
	}
	if status, _ := item.String("status"); status == "completed" {
		end = append(end, itemProgress("response.image_generation_call.completed", item, index))
	}
	return start, append(end, itemDone(item, index))
}

func itemProgress(kind string, item *jsonx.Object, index int) *jsonx.Object {
	return newEvent(kind, jsonx.M("output_index", jsonx.Int(int64(index))), jsonx.M("item_id", item.Field("id")))
}
