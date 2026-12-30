package copilot

import (
	"crypto/rand"
	"encoding/hex"
	"slices"
	"strings"
	"unicode/utf8"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	responses "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func WrapItemID(value, id string) (string, error) {
	if id == "" {
		return "", j.TypeErrorf("Cannot carry an empty Copilot item id")
	}
	original := core.DecodeOpaqueValue(value)
	data, err := j.Encode(j.NewObject(j.M("version", j.Int(1)), j.M("origin", string(original.Origin)), j.M("id", id)))
	if err != nil {
		return "", err
	}
	if len(data) > core.MaxOpaqueTrailerBytes {
		return "", j.RangeErrorf("Copilot item id metadata exceeds the 2-byte length marker")
	}
	return core.AppendOpaqueTrailer(&original, data)
}

func parseData(b []byte) *j.Object {
	if !utf8.Valid(b) {
		return nil
	}
	raw, err := zodx.ParseJSON(strings.TrimPrefix(string(b), "\ufeff"))
	o := obj(raw)
	if err != nil || o.Len() != 3 || number(o, "version") != 1 || text(o, "id") == "" {
		return nil
	}
	switch text(o, "origin") {
	case "raw", "base64", "base64url":
		return o
	}
	return nil
}

func UnwrapItemID(value string) *j.Object {
	if original, trailer, ok := core.SplitOpaqueTrailer(value, 0); ok {
		if d := parseData(trailer); d != nil {
			v := core.OpaqueValue{Origin: core.OpaqueOrigin(text(d, "origin")), Bytes: original}
			if restored, err := v.Encode(); err == nil {
				return j.NewObject(j.M("kind", "owned"), j.M("value", restored), j.M("version", j.Int(1)), j.M("origin", string(v.Origin)), j.M("id", d.Field("id")))
			}
		}
	}
	return j.NewObject(j.M("kind", "foreign"), j.M("value", value))
}

var itemPrefixes = map[string]string{
	"message":            "msg",
	"reasoning":          "rs",
	"function_call":      "fc",
	"custom_tool_call":   "ctc",
	"web_search_call":    "ws",
	"tool_search_call":   "tsc",
	"tool_search_output": "tso",
	"program":            "cm",
	"program_output":     "cmo",
	"agent_message":      "amsg",
	"compaction":         "cmp",
	"shell_call":         "sh",
	"shell_call_output":  "sho",
	"apply_patch_call":   "apc",
}

func outputType(item *j.Object) (string, error) {
	if responses.IsCompactionItem(item) {
		return "compaction", nil
	}
	kind := text(item, "type")
	if itemPrefixes[kind] == "" {
		return "", j.TypeErrorf("Unsupported Copilot OpenAI Responses output item type '%s'", zodx.StringOf(item.Field("type")))
	}
	return kind, nil
}

func createPublicItemID(kind string) string {
	var b [16]byte
	rand.Read(b[:])
	return itemPrefixes[kind] + "_" + hex.EncodeToString(b[:])
}

func mapCarrierValues(item *j.Object, transform func(string) (string, error)) (*j.Object, error) {
	key := "encrypted_content"
	switch text(item, "type") {
	case "program":
		key = "fingerprint"
		if !item.Has(key) {
			return nil, j.TypeErrorf("Cannot read properties of undefined (reading 'length')")
		}
	case "agent_message":
		var err error
		next := mapIfChanged(item, "content", func(part *j.Object) *j.Object {
			if part.Field("type") != "encrypted_content" || err != nil {
				return part
			}
			v, ok := part.String(key)
			if !ok {
				return part
			}
			var s string
			s, err = transform(v)
			return with(part, key, s)
		})
		return next, err
	case "reasoning", "compaction", "context_compaction", "compaction_summary":
	default:
		return item, nil
	}
	s, ok := item.String(key)
	if !ok {
		return item, nil
	}
	v, err := transform(s)
	if err != nil {
		return nil, err
	}
	return with(item, key, v), nil
}

func restoreInputItem(m *j.Object) (*j.Object, error) {
	id := ""
	out, err := mapCarrierValues(m, func(v string) (string, error) {
		data := UnwrapItemID(v)
		if data.Field("kind") == "owned" {
			current := text(data, "id")
			if id != "" && current != id {
				return "", j.TypeErrorf("Copilot OpenAI Responses item carries conflicting upstream ids")
			}
			id = current
		}
		return text(data, "value"), nil
	})
	if err != nil {
		return nil, err
	}
	if id != "" {
		out.Set("id", id)
	}
	return out, nil
}

func RestoreInputItemIDs(body *j.Object) (*j.Object, error) {
	a := j.NewArray()
	for _, v := range array(body, "input").All() {
		m, err := restoreInputItem(obj(v))
		if err != nil {
			return nil, err
		}
		a.Append(m)
	}
	return with(body, "input", a), nil
}

func carrierValueCount(item *j.Object) (int, error) {
	switch text(item, "type") {
	case "agent_message":
		content := item.Field("content")
		if err := propertyReadFailure(content, "map"); err != nil {
			return 0, err
		}
		parts, ok := content.(*j.Array)
		if !ok {
			return 0, j.TypeErrorf("record.content.map is not a function")
		}
		count := 0
		for _, v := range parts.All() {
			kind, err := readEntryField(v, "type")
			if err != nil {
				return 0, err
			}
			if _, ok := obj(v).String("encrypted_content"); ok && kind == "encrypted_content" {
				count++
			}
		}
		return count, nil
	case "program":
		// A program always requires an upstream id before reading its fingerprint.
		return 1, nil
	case "reasoning", "compaction", "context_compaction", "compaction_summary":
		if _, ok := item.String("encrypted_content"); ok {
			return 1, nil
		}
	}
	return 0, nil
}

func normalizeObservedItem(m *j.Object, publicID string) (*j.Object, error) {
	count, err := carrierValueCount(m)
	if err != nil {
		return nil, err
	}
	if count == 0 {
		return with(m, "id", publicID), nil
	}
	id := text(m, "id")
	if id == "" {
		return nil, j.TypeErrorf("Copilot OpenAI Responses %s item has replay state but no upstream id", text(m, "type"))
	}
	if m.Field("type") == "program" {
		fingerprint := m.Field("fingerprint")
		if err := propertyReadFailure(fingerprint, "length"); err != nil {
			return nil, err
		}
		if _, ok := fingerprint.(string); !ok {
			// A non-string has no text to keep, but must still carry the upstream id.
			m = with(m, "fingerprint", "")
		}
	}
	out, err := mapCarrierValues(m, func(v string) (string, error) { return WrapItemID(v, id) })
	if err != nil {
		return nil, err
	}
	return with(out, "id", publicID), nil
}

type trackedItem struct {
	kind, id string
	added    bool
}
type StreamItemIDState map[int64]*trackedItem

func NewStreamItemIDState() StreamItemIDState { return make(StreamItemIDState) }
func (state StreamItemIDState) track(index int64, item *j.Object, added bool) (*j.Object, error) {
	kind, err := outputType(item)
	if err != nil {
		return nil, err
	}
	t := state[index]
	if t == nil {
		t = &trackedItem{kind: kind, id: createPublicItemID(kind)}
		state[index] = t
	} else if t.kind != kind {
		return nil, j.TypeErrorf("Copilot OpenAI Responses output_index %d changed type from %s to %s", index, t.kind, text(item, "type"))
	}
	if added {
		if t.added {
			return nil, j.TypeErrorf("Copilot OpenAI Responses emitted output_item.added twice for output_index %d", index)
		}
		t.added = true
	}
	return normalizeObservedItem(item, t.id)
}

func (state StreamItemIDState) lifecycle(event *j.Object, compact bool) (*j.Object, error) {
	kind := text(event, "type")
	switch kind {
	case "response.output_item.added", "response.output_item.done":
		item := child(event, "item")
		if compact && !responses.IsCompactionItem(item) {
			return event, nil
		}
		index, err := j.RequireNonNegativeSafeInteger(event.Field("output_index"), "Copilot OpenAI Responses output_index")
		if err != nil {
			return nil, err
		}
		m, err := state.track(index, item, kind == "response.output_item.added")
		if err != nil {
			return nil, err
		}
		return with(event, "item", m), nil
	case "response.queued", "response.created", "response.in_progress", "response.completed", "response.incomplete", "response.failed":
		response := event.Field("response")
		output, err := readEntryField(response, "output")
		if err != nil {
			return nil, err
		}
		if err := propertyReadFailure(output, "length"); err != nil {
			return nil, err
		}
		a, ok := output.(*j.Array)
		if !ok {
			if output == "" || obj(output).Field("length") == j.Int(0) {
				return event, nil
			}
			return nil, j.TypeErrorf("event.response.output.map is not a function")
		}
		if a.Len() == 0 {
			return event, nil
		}
		items := a.ShallowCopy()
		for i, v := range a.All() {
			if compact && !responses.IsCompactionItem(obj(v)) {
				continue
			}
			m, err := state.track(int64(i), obj(v), false)
			if err != nil {
				return nil, err
			}
			items.Set(i, m)
		}
		return with(event, "response", with(obj(response), "output", items)), nil
	}
	return nil, nil
}

var itemIDEventTypes = []string{
	"response.content_part.added",
	"response.content_part.done",
	"response.reasoning_summary_part.added",
	"response.reasoning_summary_part.done",
	"response.reasoning_summary_text.delta",
	"response.reasoning_summary_text.done",
	"response.reasoning.delta",
	"response.reasoning.done",
	"response.reasoning_text.delta",
	"response.reasoning_text.done",
	"response.output_text.delta",
	"response.output_text.done",
	"response.output_text.annotation.added",
	"response.refusal.delta",
	"response.refusal.done",
	"response.web_search_call.in_progress",
	"response.web_search_call.searching",
	"response.web_search_call.completed",
	"response.image_generation_call.in_progress",
	"response.image_generation_call.generating",
	"response.image_generation_call.partial_image",
	"response.image_generation_call.completed",
	"response.code_interpreter_call_code.delta",
	"response.code_interpreter_call_code.done",
	"response.code_interpreter_call.in_progress",
	"response.code_interpreter_call.interpreting",
	"response.code_interpreter_call.completed",
	"response.file_search_call.in_progress",
	"response.file_search_call.searching",
	"response.file_search_call.completed",
	"response.mcp_call_arguments.delta",
	"response.mcp_call_arguments.done",
	"response.mcp_call.in_progress",
	"response.mcp_call.completed",
	"response.mcp_call.failed",
	"response.mcp_list_tools.in_progress",
	"response.mcp_list_tools.completed",
	"response.mcp_list_tools.failed",
	"response.function_call_arguments.delta",
	"response.function_call_arguments.done",
	"response.custom_tool_call_input.delta",
	"response.custom_tool_call_input.done",
	"response.shell_call_output_content.delta",
	"response.shell_call_output_content.done",
	"response.apply_patch_call_operation_diff.delta",
	"response.apply_patch_call_operation_diff.done",
	"response.compaction.compacting",
	"response.output_item.interrupted",
}
var noItemIDEventTypes = []string{"response.shell_call_command.added", "response.shell_call_command.delta", "response.shell_call_command.done"}

func (state StreamItemIDState) NormalizeCompactionStreamEvent(event *j.Object) (*j.Object, error) {
	if out, err := state.lifecycle(event, true); out != nil || err != nil {
		return out, err
	}
	return event, nil
}

func (state StreamItemIDState) NormalizeStreamEvent(event *j.Object) (*j.Object, error) {
	if out, err := state.lifecycle(event, false); out != nil || err != nil {
		return out, err
	}
	kind := text(event, "type")
	if kind == "error" {
		return event, nil
	}
	required := slices.Contains(itemIDEventTypes, kind)
	if !required {
		if !slices.Contains(noItemIDEventTypes, kind) && (event.Has("item") || event.Has("response")) {
			return nil, j.TypeErrorf("Unsupported Copilot OpenAI Responses stream event type '%s'", kind)
		}
		if !event.Has("item_id") {
			return event, nil
		}
	}
	bad := func(reason string) (*j.Object, error) {
		if !required {
			reason = "carries an invalid item_id extension"
		}
		return nil, j.TypeErrorf("Copilot OpenAI Responses event '%s' %s", kind, reason)
	}
	if _, ok := event.String("item_id"); !ok {
		return bad("is missing item_id")
	}
	index, ok := j.ReadSafeInteger(event.Field("output_index"))
	if !ok || index < 0 {
		return bad("carries item_id without output_index")
	}
	t := state[index]
	if t == nil {
		return nil, j.TypeErrorf("Copilot OpenAI Responses event references output_index %d before output_item.added", index)
	}
	return with(event, "item_id", t.id), nil
}
