package openairesponses

import (
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// HistoryState is the fingerprint of a sequence of input items. Sequences that
// mean the same have the same fingerprint, no matter how assistant messages are
// divided into items, parts and turns, or which details that do not affect the
// model an item has. It is immutable.
type HistoryState struct {
	sealed  HashCheckpoint
	pending *pendingMessage // follows sealed; nil if there is none
}

// NewHistoryState returns the state before the first item. The content of seed
// is hashed in front of the items.
func NewHistoryState(seed HashCheckpoint) *HistoryState { return &HistoryState{sealed: seed} }

// Advance returns the state after further items, which is s if there are none.
func (s *HistoryState) Advance(hasher Hasher, items []*jsonx.Object) (*HistoryState, error) {
	if len(items) == 0 {
		return s, nil
	}
	cursor := NewHistoryCursor(hasher, s)
	for _, item := range items {
		if err := cursor.Feed(item); err != nil {
			return nil, err
		}
	}
	return cursor.State(), nil
}

// Finalize returns the hash of the items.
func (s *HistoryState) Finalize(hasher Hasher) (string, error) {
	if s.pending == nil {
		return hasher.Finalize(s.sealed), nil
	}
	return NewHistoryCursor(hasher, s).FlushAndFinalize()
}

// HistoryCursor advances through a sequence of items. After an error it must not
// be used further.
type HistoryCursor struct {
	hasher  Hasher
	stream  HashStream
	pending *pendingMessage
}

// NewHistoryCursor returns a cursor that starts at state.
func NewHistoryCursor(hasher Hasher, state *HistoryState) *HistoryCursor {
	return &HistoryCursor{hasher: hasher, stream: hasher.NewStream(state.sealed), pending: state.pending}
}

// State returns the current state.
func (c *HistoryCursor) State() *HistoryState {
	return &HistoryState{sealed: c.stream.Checkpoint(), pending: c.pending}
}

// FlushAndFinalize returns the hash of the items so far. An assistant message
// that follows is not merged with one before.
func (c *HistoryCursor) FlushAndFinalize() (string, error) {
	if err := c.flush(); err != nil {
		return "", err
	}
	return c.stream.Finalize(), nil
}

func (c *HistoryCursor) flush() error {
	if c.pending == nil {
		return nil
	}
	f := framer{stream: c.stream}
	c.pending.write(&f)
	if err := f.flush(); err != nil {
		return err
	}
	c.pending = nil
	return nil
}

// Feed appends an item. Reasoning is ignored.
func (c *HistoryCursor) Feed(item *jsonx.Object) error {
	if kind, _ := item.String("type"); kind == "reasoning" {
		return nil
	}
	next, err := newPendingMessage(c.hasher, item)
	if err != nil {
		return err
	}
	if next != nil && c.pending != nil && next.extraKey == c.pending.extraKey {
		c.pending = c.pending.merge(next)
		return nil
	}
	pending := c.pending
	if err := c.flush(); err != nil {
		return err
	}
	if next != nil {
		c.pending = next
		return nil
	}
	f := framer{stream: c.stream}
	f.item(item)
	if err := f.flush(); err != nil {
		c.pending = pending
		return err
	}
	return nil
}

// checkpointOf returns the checkpoint of what emit writes.
func checkpointOf(hasher Hasher, emit func(*framer)) (HashCheckpoint, error) {
	f := framer{stream: hasher.NewStream(nil)}
	emit(&f)
	if err := f.flush(); err != nil {
		return nil, err
	}
	return f.stream.Checkpoint(), nil
}

// pendingMessage is an assistant message that may be merged with the next one.
// It is immutable and keeps no reference to the item.
type pendingMessage struct {
	extras   []pendingMember // members other than type, role and content
	extraKey string          // equal for equal extras
	content  []pendingPart
}

type pendingMember struct {
	key   string
	value HashCheckpoint
}

// pendingPart is a part with nothing but text, or the checkpoint of another one.
type pendingPart struct {
	pureText
	checkpoint HashCheckpoint // if text is nil
}

// newPendingMessage returns nil if item is not an assistant message with content.
func newPendingMessage(hasher Hasher, item *jsonx.Object) (*pendingMessage, error) {
	kind, _ := item.String("type")
	role, _ := item.String("role")
	if kind != "message" || role != "assistant" {
		return nil, nil
	}
	message := &pendingMessage{}
	content := item.Field("content")
	if jsonx.IsText(content) {
		content = jsonx.NewArray(outputTextPart(content))
	}
	parts, ok := content.(*jsonx.Array)
	if !ok {
		return nil, nil
	}
	var failure error
	coalesceParts(parts, true, func(text pureText) {
		message.content = append(message.content, pendingPart{pureText: text})
	}, func(part jsonx.Value) {
		checkpoint, err := checkpointOf(hasher, func(f *framer) { f.part(part, true) })
		if err != nil && failure == nil {
			failure = err
		}
		message.content = append(message.content, pendingPart{checkpoint: checkpoint})
	})
	if failure != nil {
		return nil, failure
	}
	return message, message.captureExtras(hasher, item)
}

func outputTextPart(text jsonx.Value) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("type", "output_text"), jsonx.M("text", text))
}

func (m *pendingMessage) captureExtras(hasher Hasher, item *jsonx.Object) error {
	keys := item.Keys()
	slices.SortFunc(keys, jsonx.Compare)
	var identity *framer
	for _, key := range keys {
		value := item.Field(key)
		if value == jsonx.Undefined || key == "type" || key == "role" || key == "content" || !keepItemKey("message", key, value) {
			continue
		}
		checkpoint, err := checkpointOf(hasher, func(f *framer) { f.value(value) })
		if err != nil {
			return err
		}
		m.extras = append(m.extras, pendingMember{key, checkpoint})
		if identity == nil {
			identity = &framer{stream: hasher.NewStream(nil)}
		}
		identity.string(key)
		identity.checkpoint(checkpoint)
	}
	if identity == nil {
		return nil
	}
	if err := identity.flush(); err != nil {
		return err
	}
	m.extraKey = identity.stream.Finalize()
	return nil
}

// merge returns the message followed by next, which has the same extras.
func (m *pendingMessage) merge(next *pendingMessage) *pendingMessage {
	merged := &pendingMessage{extras: m.extras, extraKey: m.extraKey}
	left, right := m.content, next.content
	if len(left) > 0 && len(right) > 0 {
		if joined, ok := left[len(left)-1].join(right[0].pureText); ok {
			merged.content = slices.Concat(left[:len(left)-1], []pendingPart{{pureText: joined}}, right[1:])
			return merged
		}
	}
	merged.content = slices.Concat(left, right)
	return merged
}

// write writes the same bytes as [framer.item] does for the complete message.
func (m *pendingMessage) write(f *framer) {
	type member struct {
		key   string
		write func()
	}
	members := []member{
		{"content", func() { m.writeContent(f) }},
		{"role", func() { f.string("assistant") }},
		{"type", func() { f.string("message") }},
	}
	for _, extra := range m.extras {
		members = append(members, member{extra.key, func() { f.checkpoint(extra.value) }})
	}
	slices.SortFunc(members, func(a, b member) int { return jsonx.Compare(a.key, b.key) })
	f.tag(tagObject)
	for _, member := range members {
		f.string(member.key)
		member.write()
	}
	f.tag(tagEnd)
}

func (m *pendingMessage) writeContent(f *framer) {
	f.tag(tagArray)
	for _, part := range m.content {
		if part.text != nil {
			f.pureText(part.pureText)
		} else {
			f.checkpoint(part.checkpoint)
		}
	}
	f.tag(tagEnd)
}

// item writes the normalized form of an input item.
func (f *framer) item(item *jsonx.Object) {
	kind, _ := item.String("type")
	keep := func(key string, value jsonx.Value) bool { return keepItemKey(kind, key, value) }
	f.object(item, keep, func(key string, value jsonx.Value) {
		array, isArray := value.(*jsonx.Array)
		text, isString := value.(string)
		switch {
		case kind == "message" && key == "content":
			role, _ := item.String("role")
			assistant := role == "assistant"
			switch {
			case isArray:
				f.parts(array, assistant)
			case jsonx.IsText(value):
				part := outputTextPart(value)
				if !assistant {
					part.Set("type", "input_text")
				}
				f.parts(jsonx.NewArray(part), assistant)
			default:
				f.value(value)
			}
		case kind == "function_call" && key == "arguments" && isString:
			f.jsonText(text)
		case (kind == "function_call_output" || kind == "custom_tool_call_output") && key == "output" && isArray:
			f.parts(array, false)
		case kind == "shell_call_output" && key == "output" && isArray:
			f.value(withoutCreator(array))
		default:
			f.value(value)
		}
	})
}

// withoutCreator removes created_by from every object in list.
func withoutCreator(list *jsonx.Array) *jsonx.Array {
	result := list.ShallowCopy()
	for i, entry := range list.All() {
		if object, ok := entry.(*jsonx.Object); ok {
			result.Set(i, without(object, "created_by"))
		}
	}
	return result
}

// keepItemKey reports whether a member of an item matters. Members are dropped
// if they only describe how the item came about or repeat a default.
func keepItemKey(itemType, key string, value jsonx.Value) bool {
	switch key {
	case "created_at", "created_by", "incomplete_details":
		return false
	case "id":
		return itemType == "item_reference"
	case "status":
		return value != "completed"
	case "phase":
		return itemType != "message"
	case "parsed_arguments":
		return itemType != "function_call"
	case "results":
		return itemType != "web_search_call" && (value != nil || itemType != "file_search_call")
	case "outputs":
		return value != nil || itemType != "code_interpreter_call"
	case "namespace":
		return value != nil || itemType != "function_call" && itemType != "custom_tool_call"
	case "caller":
		switch itemType {
		case "function_call", "custom_tool_call", "function_call_output", "custom_tool_call_output":
			return value != nil
		}
	}
	return true
}

// jsonText writes text so that white space and the order of members do not
// matter if it is JSON.
func (f *framer) jsonText(text string) {
	member := jsonx.M("raw", text)
	if value, err := jsonx.Parse(text); err == nil {
		member = jsonx.M("parsed", value)
	}
	f.value(jsonx.NewObject(member))
}

// pureText is a content part that has only a type and a text.
type pureText struct {
	kind string // output_text, input_text or refusal
	text jsonx.Value
}

// join appends next if it has the same type. Neither may be the zero value.
func (t pureText) join(next pureText) (pureText, bool) {
	if t.text == nil || next.text == nil || t.kind != next.kind {
		return pureText{}, false
	}
	return pureText{t.kind, jsonx.ConcatText(t.text, next.text)}, true
}

// textMember returns the name of the member that has the text.
func (t pureText) textMember() string {
	if t.kind == "refusal" {
		return "refusal"
	}
	return "text"
}

// asPureText returns part as pure text if no other member of it matters.
func asPureText(part *jsonx.Object, assistant bool) (pureText, bool) {
	kind, _ := partType(part, assistant).(string)
	switch kind {
	case "output_text", "input_text", "refusal":
	default:
		return pureText{}, false
	}
	result := pureText{kind: kind}
	var ok bool
	if result.text, ok = part.Text(result.textMember()); !ok {
		return pureText{}, false
	}
	for key, value := range part.All() {
		if value != jsonx.Undefined && key != "type" && key != result.textMember() && keepPartKey(kind, key, value) {
			return pureText{}, false
		}
	}
	return result, true
}

// partType returns the type of a part. For the assistant, input_text is another
// name of output_text.
func partType(part *jsonx.Object, assistant bool) jsonx.Value {
	kind := part.Field("type")
	if assistant && kind == "input_text" {
		return "output_text"
	}
	return kind
}

// keepPartKey is [keepItemKey] for content parts.
func keepPartKey(partType jsonx.Value, key string, value jsonx.Value) bool {
	switch key {
	case "id", "created_at", "created_by", "incomplete_details":
		return false
	case "status":
		return value != "completed"
	case "parsed":
		return partType != "output_text" && partType != "refusal"
	case "logprobs", "annotations":
		return partType != "output_text"
	case "detail":
		return partType != "input_image" || value != nil && value != "auto"
	}
	return true
}

// coalesceParts passes on the parts of a message in order. Empty texts are left
// out, and adjacent ones of the same type joined.
func coalesceParts(parts *jsonx.Array, assistant bool, onText func(pureText), onOther func(part jsonx.Value)) {
	var current pureText
	flush := func() {
		if current.text != nil {
			onText(current)
			current = pureText{}
		}
	}
	for _, value := range parts.All() {
		part, _ := value.(*jsonx.Object)
		text, ok := asPureText(part, assistant)
		if !ok {
			flush()
			onOther(value)
			continue
		}
		if !jsonx.IsTextNonEmpty(text.text) {
			continue
		}
		if joined, ok := current.join(text); ok {
			current = joined
			continue
		}
		flush()
		current = text
	}
	flush()
}

// parts writes the normalized content of a message or tool output.
func (f *framer) parts(parts *jsonx.Array, assistant bool) {
	f.tag(tagArray)
	coalesceParts(parts, assistant, f.pureText, func(part jsonx.Value) { f.part(part, assistant) })
	f.tag(tagEnd)
}

func (f *framer) pureText(text pureText) {
	f.value(jsonx.NewObject(jsonx.M(text.textMember(), text.text), jsonx.M("type", text.kind)))
}

// part writes a part that is not pure text.
func (f *framer) part(value jsonx.Value, assistant bool) {
	part, ok := value.(*jsonx.Object)
	if !ok {
		f.value(value)
		return
	}
	kind := partType(part, assistant)
	keep := func(key string, value jsonx.Value) bool { return keepPartKey(kind, key, value) }
	f.object(part, keep, func(key string, value jsonx.Value) {
		if key == "type" {
			value = kind
		}
		f.value(value)
	})
}
