package chatgpt

import (
	"context"

	"github.com/google/uuid"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

const functionNamespace = "functions"
const instructionsKind = "model.base_instructions"

func callable(o *j.Object) bool {
	_, ok := o.String("name")
	return ok && (o.Field("type") == "function" || o.Field("type") == "custom")
}

func namespace(o *j.Object) bool {
	_, name := o.String("name")
	_, desc := o.String("description")
	_, tools := o.Array("tools")
	return o.Field("type") == "namespace" && name && desc && tools
}

func additionalTools(o *j.Object) bool {
	_, tools := o.Array("tools")
	_, id := o.String("id")
	return o.Field("type") == "additional_tools" && o.Field("role") == "developer" && tools && (id || first(o.Field("id")) == nil)
}

func toolsForLite(tools *j.Array) *j.Array {
	out, children := j.NewArray(), j.NewArray()
	index := -1
	desc := ""
	for _, v := range tools.All() {
		o, _ := v.(*j.Object)
		switch {
		case callable(o):
			children.Append(o)
		case namespace(o) && o.Field("name") == functionNamespace:
			nested, _ := o.Array("tools")
			children.Append(nested.Items()...)
			if d := text(o, "description"); j.Trim(d) != "" {
				desc = d
			}
		default:
			out.Append(v)
			continue
		}
		if index < 0 {
			index = out.Len()
		}
	}
	if children.Len() == 0 {
		return out
	}
	group := j.NewObject(j.M("type", "namespace"), j.M("name", functionNamespace), j.M("description", desc), j.M("tools", children))
	before := j.NewArray(out.Items()[:index:index]...)
	before.Append(group)
	before.Append(out.Items()[index:]...)
	return before
}

func makeAdditionalTools(ns uuid.UUID, tools *j.Array) *j.Object {
	id := "at_" + uuid.NewSHA1(ns, []byte(common.JSONText(tools))).String()
	return j.NewObject(j.M("type", "additional_tools"), j.M("role", "developer"), j.M("tools", tools), j.M("id", id))
}

func instructionsMessage(ns uuid.UUID, instructions string) *j.Object {
	id := "msg_" + uuid.NewSHA1(ns, []byte(j.ToWellFormed(instructions))).String()
	part := j.NewObject(j.M("type", "input_text"), j.M("text", instructions))
	return j.NewObject(j.M("type", "message"), j.M("role", "developer"), j.M("content", j.NewArray(part)), j.M("id", id), j.M("internal_chat_message_metadata_passthrough", j.NewObject(j.M("content_item_kinds", j.NewArray(instructionsKind)))))
}

func removeImageDetail(v any) (any, error) {
	o, err := common.ReadableObject(v, "type")
	if err != nil {
		return nil, err
	}
	if o.Field("type") != "input_image" || !o.Has("detail") {
		return v, nil
	}
	copy := o.ShallowCopy()
	copy.Delete("detail")
	return copy, nil
}

func removeImageDetails(a *j.Array) (*j.Array, error) {
	out := a
	for i, item := range a.All() {
		part, err := removeImageDetail(item)
		if err != nil {
			return nil, err
		}
		if part != item {
			if out == a {
				out = a.ShallowCopy()
			}
			out.Set(i, part)
		}
	}
	return out, nil
}

func removeLiteImageDetail(v any) (any, error) {
	item, err := common.ReadableObject(v, "type")
	if err != nil {
		return nil, err
	}
	var key string
	switch item.Field("type") {
	case "message":
		key = "content"
	case "function_call_output", "custom_tool_call_output":
		key = "output"
	default:
		return v, nil
	}
	list, _ := item.Array(key)
	parts, err := removeImageDetails(list)
	if err != nil {
		return nil, err
	}
	if parts == list {
		return v, nil
	}
	copy := item.ShallowCopy()
	copy.Set(key, parts)
	return copy, nil
}

func movedFields(body *j.Object) *j.Object {
	moved := j.NewObject()
	if tools, ok := body.Array("tools"); ok {
		moved.Set("tools", tools)
	}
	if instructions := text(body, "instructions"); instructions != "" {
		moved.Set("instructions", instructions)
	}
	return moved
}

func unspillLiteFields(ctx context.Context, body *j.Object, store j.BlobStore) (*j.Object, error) {
	type field struct {
		key   string
		value any
		err   error
	}
	results := make(chan field, 2)
	pending := 0
	for _, key := range []string{"instructions", "tools"} {
		value := body.Field(key)
		if !j.ContainsLazyText(value) {
			continue
		}
		pending++
		go func() {
			resolved, err := j.UnspillAll(ctx, value, store, nil)
			results <- field{key, resolved, err}
		}()
	}
	if pending == 0 {
		return body, nil
	}
	out := body.ShallowCopy()
	for range pending {
		f := <-results
		if f.err != nil {
			return nil, f.err
		}
		out.Set(f.key, f.value)
	}
	return out, nil
}

func EncodeResponsesLite(body *j.Object, threadID string) (out, moved *j.Object, err error) {
	ns := uuid.NewSHA1(uuid.NameSpaceOID, []byte(j.ToWellFormed(threadID)))
	moved = movedFields(body)
	out = body.ShallowCopy()
	tools, hasTools := body.Array("tools")
	input, ok := body.Array("input")
	if !ok {
		if _, isString := body.Field("input").(string); isString {
			return nil, nil, j.TypeErrorf("body.input.some is not a function")
		}
		return nil, nil, j.TypeErrorf("body.input is not iterable")
	}
	var positional bool
	for _, v := range input.All() {
		o, _ := v.(*j.Object)
		if additionalTools(o) {
			positional = true
			break
		}
	}
	items := j.NewArray()
	if hasTools || !positional {
		items.Append(makeAdditionalTools(ns, toolsForLite(tools)))
	}
	if s := text(body, "instructions"); s != "" {
		items.Append(instructionsMessage(ns, s))
	}
	for _, v := range input.All() {
		item, err := removeLiteImageDetail(v)
		if err != nil {
			return nil, nil, err
		}
		items.Append(item)
	}
	out.Set("input", items)
	out.Delete("tools")
	out.Delete("instructions")
	out.Set("parallel_tool_calls", false)
	reasoning := object(body, "reasoning").ShallowCopy()
	reasoning.Set("context", "all_turns")
	out.Set("reasoning", reasoning)
	return out, moved, nil
}

func ProjectMovedFields(event, moved *j.Object) *j.Object {
	switch event.Field("type") {
	case "response.queued", "response.created", "response.in_progress", "response.completed", "response.incomplete", "response.failed":
		response := object(event, "response").ShallowCopy()
		response.Assign(moved)
		copy := event.ShallowCopy()
		copy.Set("response", response)
		return copy
	}
	return event
}
