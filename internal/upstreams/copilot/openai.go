package copilot

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	responses "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

const (
	systemMarkerLimit = 2
	otherMarkerLimit  = 2
	maxWhitespace     = 20
	retainedBudget    = 64000
	bytesPerToken     = 4
)

func eligible(m *j.Object) bool {
	return j.IsText(m.Field("content")) && j.IsTextNonEmpty(m.Field("content")) || array(m, "content").Len() > 0
}

func SplitGeminiToolCallContent(body *j.Object, id string) *j.Object {
	if !strings.HasPrefix(id, "gemini") {
		return body
	}
	messages := array(body, "messages")
	var out *j.Array
	for i, v := range messages.All() {
		m := obj(v)
		if m.Field("role") == "assistant" && array(m, "tool_calls").Len() > 0 && eligible(m) {
			if out == nil {
				out = j.NewArray(messages.Items()[:i:i]...)
			}
			out.Append(j.NewObject(j.M("role", "assistant"), j.M("content", m.Field("content")), j.M("name", m.Field("name"))), with(m, "content", nil))
		} else if out != nil {
			out.Append(m)
		}
	}
	if out == nil {
		return body
	}
	return with(body, "messages", out)
}

func AttachCacheControlMarkers(body *j.Object) *j.Object {
	messages := array(body, "messages")
	var out *j.Array
	mark := func(i int, system bool) bool {
		m := obj(messages.At(i))
		if (m.Field("role") == "system") != system || !eligible(m) {
			return false
		}
		if out == nil {
			out = messages.ShallowCopy()
		}
		out.Set(i, with(m, "copilot_cache_control", j.NewObject(j.M("type", "ephemeral"))))
		return true
	}
	for i, n := 0, 0; i < messages.Len() && n < systemMarkerLimit; i++ {
		if mark(i, true) {
			n++
		}
	}
	for i, n := messages.Len()-1, 0; i >= 0 && n < otherMarkerLimit; i-- {
		if mark(i, false) {
			n++
		}
	}
	if out == nil {
		return body
	}
	return with(body, "messages", out)
}

func ChatHeaders(messages *j.Array) p.Headers {
	initiator := "user"
	if role := text(last(messages), "role"); role == "assistant" || role == "tool" {
		initiator = "agent"
	}
	for _, v := range messages.All() {
		if hasPart(array(obj(v), "content"), "image_url") {
			return wireHeaders(initiator, true)
		}
	}
	return wireHeaders(initiator, false)
}

func CheckWhitespaceOverflow(s string, count int) (int, bool) {
	for _, r := range s {
		switch r {
		case '\r', '\n', '\t':
			count++
			if count > maxWhitespace {
				return count, true
			}
		case ' ':
		default:
			count = 0
		}
	}
	return count, false
}

func StripServiceTier(body *j.Object) *j.Object { return without(body, "service_tier") }
func isImageGeneration(v any) bool              { return obj(v).Field("type") == "image_generation" }
func filterImageGeneration(a *j.Array) (*j.Array, error) {
	if a == nil {
		return nil, nil
	}
	removed := false
	for _, tool := range a.All() {
		if tool == nil {
			return nil, j.TypeErrorf("Cannot read properties of null (reading 'type')")
		}
		if tool == j.Undefined {
			return nil, j.TypeErrorf("Cannot read properties of undefined (reading 'type')")
		}
		if isImageGeneration(tool) {
			removed = true
		}
	}
	if !removed {
		return a, nil
	}
	out := j.NewArray()
	for _, tool := range a.All() {
		if !isImageGeneration(tool) {
			out.Append(tool)
		}
	}
	return out, nil
}

func filterImageGenerationValue(value any, expression string) (*j.Array, error) {
	if value == nil {
		return nil, j.TypeErrorf("Cannot read properties of null (reading 'filter')")
	}
	if value == j.Undefined {
		return nil, j.TypeErrorf("Cannot read properties of undefined (reading 'filter')")
	}
	a, ok := value.(*j.Array)
	if !ok || a == nil {
		return nil, j.TypeErrorf("%s.filter is not a function", expression)
	}
	return filterImageGeneration(a)
}

func StripImageGeneration(body *j.Object) (*j.Object, error) {
	tools, isToolsArray := body.Field("tools").(*j.Array)
	var kept *j.Array
	toolsChanged := false
	if isToolsArray {
		var err error
		kept, err = filterImageGeneration(tools)
		if err != nil {
			return nil, err
		}
		toolsChanged = kept != tools
	}
	out := body
	inputValue := body.Field("input")
	if inputValue == nil {
		return nil, j.TypeErrorf("Cannot read properties of null (reading 'map')")
	}
	if inputValue == j.Undefined {
		return nil, j.TypeErrorf("Cannot read properties of undefined (reading 'map')")
	}
	input, ok := inputValue.(*j.Array)
	if !ok || input == nil {
		return nil, j.TypeErrorf("payload.input.map is not a function")
	}
	var next *j.Array
	for i, v := range input.All() {
		if v == nil {
			return nil, j.TypeErrorf("Cannot read properties of null (reading 'type')")
		}
		if v == j.Undefined {
			return nil, j.TypeErrorf("Cannot read properties of undefined (reading 'type')")
		}
		item := obj(v)
		if item == nil || item.Field("type") != "additional_tools" && item.Field("type") != "tool_search_output" {
			continue
		}
		toolsValue := item.Field("tools")
		nextTools, err := filterImageGenerationValue(toolsValue, "item.tools")
		if err != nil {
			return nil, err
		}
		if nextTools != toolsValue {
			if next == nil {
				next = input.ShallowCopy()
			}
			next.Set(i, with(item, "tools", nextTools))
		}
	}
	if next != nil {
		out = with(body, "input", next)
	}
	removed := toolsChanged || out != body
	if removed && body.Has("tools") {
		finalTools := body.Field("tools")
		present := true
		if isToolsArray && toolsChanged {
			if kept.Len() > 0 {
				finalTools = kept
			} else {
				present = false
			}
		}
		out = without(out, "tools")
		if present {
			out = with(out, "tools", finalTools)
		}
	}
	choice := body.Field("tool_choice")
	switch {
	case isImageGeneration(choice) || choice == "required" && removed:
		all, err := responses.CollectTools(out)
		if err != nil {
			return nil, err
		}
		if len(all) == 0 {
			return without(out, "tool_choice"), nil
		}
		if isImageGeneration(choice) {
			return with(out, "tool_choice", "none"), nil
		}
	case obj(choice).Field("type") == "allowed_tools":
		toolsValue := obj(choice).Field("tools")
		remaining, err := filterImageGenerationValue(toolsValue, "next.tool_choice.tools")
		if err != nil {
			return nil, err
		}
		if remaining != toolsValue {
			if remaining.Len() == 0 && obj(choice).Field("mode") == "auto" {
				return with(out, "tool_choice", "none"), nil
			}
			return with(out, "tool_choice", with(obj(choice), "tools", remaining)), nil
		}
	}
	return out, nil
}

func itemPartKey(item *j.Object) string {
	switch text(item, "type") {
	case "message":
		return "content"
	case "function_call_output", "custom_tool_call_output":
		return "output"
	}
	return ""
}

func ResponsesHeaders(input *j.Array) p.Headers {
	initiator := "user"
	if m := last(input); m != nil && (m.Field("role") == j.Undefined || m.Field("role") == nil || m.Field("role") == "" || m.Field("role") == "assistant") {
		initiator = "agent"
	}
	for _, v := range input.All() {
		m := obj(v)
		if key := itemPartKey(m); key != "" && hasPart(array(m, key), "input_image") {
			return wireHeaders(initiator, true)
		}
	}
	return wireHeaders(initiator, false)
}

var compactionTrigger = j.NewObject(j.M("type", "compaction_trigger"))
var retainedRoles = []string{"user", "assistant", "developer", "system"}

func normalizeContent(m *j.Object) (*j.Array, int) {
	parts := array(m, "content")
	if t, ok := m.String("content"); ok {
		parts = j.NewArray(j.NewObject(j.M("type", "input_text"), j.M("text", t)))
	}
	out := j.NewArray()
	tokens := 0
	for _, v := range parts.All() {
		part := obj(v)
		if part.Field("type") == "output_text" {
			part = with(part, "type", "input_text")
		}
		if part.Field("type") == "input_text" {
			tokens += (len(j.ToWellFormed(text(part, "text"))) + bytesPerToken - 1) / bytesPerToken
		}
		out.Append(part)
	}
	return out, max(tokens, 1)
}

func CompactionResponse(input *j.Array, generated *j.Object) (*j.Object, error) {
	var retained []any
	tokens := 0
	for i := input.Len() - 1; i >= 0; i-- {
		m := obj(input.At(i))
		if m.Field("type") != "message" || !slices.Contains(retainedRoles, text(m, "role")) {
			continue
		}
		content, cost := normalizeContent(m)
		tokens += cost
		if tokens > retainedBudget && len(retained) > 0 {
			break
		}
		status := m.Field("status")
		if status == nil || status == j.Undefined {
			status = "completed"
		}
		retained = append(retained, j.NewObject(j.M("type", "message"), j.M("id", responses.GenerateItemID(responses.MessageItem)), j.M("status", status), j.M("role", m.Field("role")), j.M("content", content), j.M("phase", m.Field("phase"))))
	}
	slices.Reverse(retained)
	out := j.NewArray(retained...)
	for _, v := range array(generated, "output").All() {
		if err := propertyReadFailure(v, "type"); err != nil {
			return nil, err
		}
		if responses.IsCompactionItem(obj(v)) {
			out.Append(v)
		}
	}
	if out.Len() == len(retained) {
		return nil, errors.New("Copilot's compaction trigger turn returned no compaction output item")
	}
	result := with(generated, "object", "response.compaction")
	result.Set("output", out)
	return result, nil
}

func decodeCompaction(body common.BufferedHTTPBody, req core.DecodeRequest, head core.ResponseHead) (any, error) {
	o, err := core.DecodeJSONObject(body, head)
	if err != nil {
		return nil, core.TransportErrorResult(err, &head).Err
	}
	if array(o, "output") == nil {
		snippet := core.FormatBodySnippet(body, core.SnippetChars)
		e := &core.ContractError{Message: fmt.Sprintf("Copilot compaction response (%d) missing output array: %s", head.Status, snippet), Status: head.Status, Headers: head.Headers, BodySnippet: snippet}
		if ct, ok, _ := head.Headers.Get("content-type"); ok {
			e.ContentType = &ct
		}
		return nil, core.TransportErrorResult(e, &head).Err
	}
	return CompactionResponse(array(obj(req.Payload), "input"), o)
}
