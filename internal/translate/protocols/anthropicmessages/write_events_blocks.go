package anthropicmessages

import (
	"strconv"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

const translatedThinkingSignature = "AA=="

type outputUnit struct {
	path  ir.Path
	kind  string
	index int
	field *roundtrip.EmittedField
	spans map[string]*roundtrip.Provenance
}

func (u *outputUnit) opened() bool { return u.index >= 0 }

func unitKind(value jsonx.Value) string {
	object, _ := value.(*jsonx.Object)
	kind, _ := object.String("type")
	switch kind {
	case "reasoning", "function_call", "custom_tool_call":
		return kind
	}
	if isPartKind(kind) {
		return kind
	}
	return ""
}

func isPartKind(kind string) bool {
	return kind == "text" || kind == "refusal" || kind == "audio" || kind == "image"
}

func (w *messageWriter) register(write ir.Write) error {
	kind := unitKind(write.Value)
	if kind == "" {
		return nil
	}
	if isPartKind(kind) {
		if !ir.IsPartPath(write.Path, w.output.State()) {
			return nil
		}
	} else if !ir.IsItemPath(write.Path, w.output.State()) {
		return nil
	}
	if kind == "custom_tool_call" {
		return jsonx.TypeErrorf("Messages cannot represent custom tool calls")
	}
	unit := &outputUnit{path: write.Path, kind: kind, index: -1}
	w.units.Set(unit.path, unit)
	w.pending.Enqueue(unit)
	return nil
}

// The IR schema restricts append targets to the text fields and audio data.
func (u *outputUnit) outputTextKind(write ir.Write) string {
	switch u.kind {
	case "text", "refusal":
		return "text"
	case "audio":
		if write.Path[len(write.Path)-1] == "transcript" {
			return "text"
		}
	case "reasoning":
		return "thinking"
	case "function_call":
		return "input"
	}
	return ""
}

func (w *messageWriter) trackAppend(unit *outputUnit, write ir.Write, kind string) error {
	if kind == "" {
		return nil
	}
	text := write.Value.(string)
	if unit.opened() && kind != "input" {
		return w.turns.Builder().AppendEmitted(unit.field, text, write.FragmentIDs)
	}
	if unit.spans == nil {
		unit.spans = make(map[string]*roundtrip.Provenance)
	}
	key := write.Path.Key()
	if unit.spans[key] == nil {
		unit.spans[key] = &roundtrip.Provenance{}
	}
	_, err := unit.spans[key].Append(w.output.Value(write.Path).(string), text, write.FragmentIDs)
	return err
}

func (w *messageWriter) replay(unit *outputUnit, path ir.Path, text string) error {
	builder := w.turns.Builder()
	if spans := unit.spans[path.Key()]; spans != nil {
		return spans.Replay(text, func(piece string, ids []int) error {
			return builder.AppendEmitted(unit.field, piece, ids)
		})
	}
	return builder.AppendEmitted(unit.field, text, nil)
}

func (w *messageWriter) openPending() error {
	// One record can unblock several units. Validate the whole batch before
	// releasing any events, including the previous block's deferred stop.
	var batch []*jsonx.Object
	for {
		unit, ok := w.pending.Head()
		if !ok {
			break
		}
		value := w.output.Value(unit.path).(*jsonx.Object)
		block, err := w.blockFor(unit, value)
		if err != nil {
			return err
		}
		if block == nil && unit.kind != "image" && w.output.IsOpen(unit.path) {
			break
		}
		w.pending.DropHead()
		if block == nil {
			continue
		}
		unit.index = w.contentState.Len()
		w.contentState.Append(jsonx.Undefined)
		batch = append(batch, blockStart(unit.index, block))
		delta, err := w.initialDelta(unit, value)
		if err != nil {
			return err
		}
		if delta != nil {
			batch = append(batch, delta)
		}
	}
	if len(batch) == 0 {
		return nil
	}
	if err := w.flushStop(); err != nil {
		return err
	}
	for _, event := range batch {
		if err := w.emit(event); err != nil {
			return err
		}
	}
	return nil
}

// A nil block waits for more data until the unit ends. Images are discarded immediately.
func (w *messageWriter) blockFor(unit *outputUnit, value *jsonx.Object) (*jsonx.Object, error) {
	switch unit.kind {
	case "image":
		return nil, nil
	case "audio":
		audio, err := common.ReadableObject(value.Field("audio"), "transcript")
		if err != nil {
			return nil, err
		}
		if !audio.Has("transcript") {
			return nil, nil
		}
	case "reasoning":
		if !value.Has("summary") && !value.Has("content") {
			return nil, nil
		}
		return jsonx.NewObject(jsonx.M("type", "thinking"), jsonx.M("thinking", ""), jsonx.M("signature", "")), nil
	case "function_call":
		name := value.Field("name")
		if name == "" {
			return nil, jsonx.TypeErrorf("Completed tool calls require a name")
		}
		id := w.output.ValueOrAbsent(unit.path.Join("call_id"))
		if id == jsonx.Undefined {
			return nil, nil
		}
		if id == ir.Absent {
			id = w.id + "_" + strconv.Itoa(unit.path[3].(int))
		}
		return jsonx.NewObject(jsonx.M("type", "tool_use"), jsonx.M("id", id),
			jsonx.M("name", name), jsonx.M("input", jsonx.NewObject())), nil
	}
	block := textBlock("")
	block.Set("citations", jsonx.NewArray())
	return block, nil
}

func (w *messageWriter) initialDelta(unit *outputUnit, value *jsonx.Object) (*jsonx.Object, error) {
	if unit.kind == "function_call" {
		args := value.Field("arguments")
		if args == "" {
			return nil, nil
		}
		return w.delta(unit, "input", args), nil
	}
	unit.field = w.turns.Builder().NewEmittedField(roundtrip.TextField)
	field := "text"
	if unit.kind == "reasoning" {
		field = "thinking"
		for _, key := range []string{"summary", "content"} {
			parts, _ := value.Array(key)
			for i, part := range parts.All() {
				if err := w.replay(unit, unit.path.Join(key, i), part.(string)); err != nil {
					return nil, err
				}
			}
		}
	} else {
		path := unit.path.Join(unit.kind)
		if unit.kind == "audio" {
			path = path.Join("transcript")
		}
		value := w.output.Value(path)
		if _, err := common.ReadableObject(value, "length"); err != nil {
			return nil, err
		}
		text := value.(string)
		if err := w.replay(unit, path, text); err != nil {
			return nil, err
		}
	}
	unit.spans = nil
	w.contentState.Set(unit.index, jsonx.NewObject(jsonx.M(field, unit.field)))
	if unit.field.Text() == "" {
		return nil, nil
	}
	return w.delta(unit, field, unit.field.Text()), nil
}

func (w *messageWriter) delta(unit *outputUnit, kind string, text jsonx.Value) *jsonx.Object {
	if kind == "" {
		return nil
	}
	if kind == "input" {
		if w.options.parseToolArguments != nil {
			return nil
		}
		return blockDelta(unit.index, "input_json_delta", "partial_json", text)
	}
	return blockDelta(unit.index, kind+"_delta", kind, text)
}

func (w *messageWriter) closeBlock(unit *outputUnit, record ir.Record) error {
	var inputText, arguments string
	switch unit.kind {
	case "function_call":
		arguments = w.output.Value(unit.path.Join("arguments")).(string)
		parse := w.options.parseToolArguments
		truncated := parse == nil && record.(ir.ItemEnd).Status == ir.Incomplete
		input, err := shared.ParseJSONObjectUnlessTruncated(arguments, truncated, parse)
		if err != nil {
			return err
		}
		if input != nil {
			inputText = common.JSONText(input)
		}
		if parse != nil {
			if err := w.emit(blockDelta(unit.index, "input_json_delta", "partial_json", inputText)); err != nil {
				return err
			}
		}
	case "reasoning":
		if err := w.emit(blockDelta(unit.index, "signature_delta", "signature", translatedThinkingSignature)); err != nil {
			return err
		}
	}
	// The accumulator parses partial input at stop, even if delivery of the stop waits.
	stop := blockStop(unit.index)
	if err := w.native.Accept(stop); err != nil {
		return err
	}
	if unit.kind == "function_call" {
		if err := w.trackInput(unit, arguments, inputText); err != nil {
			return err
		}
	}
	if unit.index < w.contentState.Len()-1 {
		return w.send(stop)
	}
	w.pendingStop = stop
	return nil
}

func (w *messageWriter) trackInput(unit *outputUnit, arguments, text string) error {
	if text == "" {
		block, _ := w.native.ContentBlock(int64(unit.index))
		input, err := shared.RequireJSONObject(block.Field("input"))
		if err != nil {
			return err
		}
		text = common.JSONText(input)
	}
	builder := w.turns.Builder()
	unit.field = builder.NewEmittedField(roundtrip.JSONField)
	w.contentState.Set(unit.index, jsonx.NewObject(jsonx.M("input", unit.field)))
	if text == arguments {
		return w.replay(unit, unit.path.Join("arguments"), text)
	}
	return builder.AppendEmitted(unit.field, text, nil)
}

func (w *messageWriter) flushStop() error {
	if w.pendingStop == nil {
		return nil
	}
	stop := w.pendingStop
	w.pendingStop = nil
	return w.send(stop)
}

func blockStart(index int, block *jsonx.Object) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("type", "content_block_start"), jsonx.M("index", jsonx.Int(int64(index))),
		jsonx.M("content_block", block))
}

func blockDelta(index int, kind, key string, value jsonx.Value) *jsonx.Object {
	delta := jsonx.NewObject(jsonx.M("type", kind), jsonx.M(key, value))
	return jsonx.NewObject(jsonx.M("type", "content_block_delta"), jsonx.M("index", jsonx.Int(int64(index))),
		jsonx.M("delta", delta))
}

func blockStop(index int) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("type", "content_block_stop"), jsonx.M("index", jsonx.Int(int64(index))))
}
