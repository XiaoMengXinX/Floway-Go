package openairesponses

import (
	"fmt"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

// WebSearchToolTypes are the names of the hosted web search tool.
var WebSearchToolTypes = []string{
	"web_search", "web_search_2025_08_26", "web_search_preview", "web_search_preview_2025_03_11",
}

// ToolEntry is a tool declared by a request.
type ToolEntry struct {
	Tool jsonx.Value
	Path string // such as input[2].tools[0]
}

// CollectToolEntries returns the tools that a request declares: its own, then
// those added by its input items. Tools in a namespace are not listed. An item
// that should have tools but has none is a TypeError.
func CollectToolEntries(payload *jsonx.Object) ([]ToolEntry, error) {
	var entries []ToolEntry
	collect := func(tools *jsonx.Array, prefix string) {
		for i, tool := range tools.All() {
			entries = append(entries, ToolEntry{Tool: tool, Path: fmt.Sprintf("%stools[%d]", prefix, i)})
		}
	}
	if tools := payload.Field("tools"); tools != nil && tools != jsonx.Undefined {
		array, ok := tools.(*jsonx.Array)
		if !ok {
			return nil, jsonx.TypeErrorf("(payload.tools ?? []).map is not a function or its return value is not iterable")
		}
		collect(array, "")
	}
	if input := payload.Field("input"); input != nil && input != jsonx.Undefined {
		array, ok := input.(*jsonx.Array)
		if !ok {
			return nil, jsonx.TypeErrorf("(payload.input ?? []).flatMap is not a function or its return value is not iterable")
		}
		for i, value := range array.All() {
			item, err := toolDeclaringItem(value)
			if err != nil {
				return nil, err
			}
			if item == nil {
				continue
			}
			tools, err := declaredTools(item)
			if err != nil {
				return nil, err
			}
			collect(tools, fmt.Sprintf("input[%d].", i))
		}
	}
	return entries, nil
}

// CollectTools returns the tools of [CollectToolEntries].
func CollectTools(payload *jsonx.Object) ([]jsonx.Value, error) {
	entries, err := CollectToolEntries(payload)
	if err != nil {
		return nil, err
	}
	tools := make([]jsonx.Value, len(entries))
	for i, entry := range entries {
		tools[i] = entry.Tool
	}
	return tools, nil
}

func declaredTools(item *jsonx.Object) (*jsonx.Array, error) {
	return arrayMember(item, "item", "tools", "map")
}

func toolDeclaringItem(value jsonx.Value) (*jsonx.Object, error) {
	item, err := common.ReadableObject(value, "type")
	if err != nil {
		return nil, err
	}
	kind, _ := item.String("type")
	if kind != "additional_tools" && kind != "tool_search_output" {
		return nil, nil
	}
	return item, nil
}

// MapTools returns a copy of a canonical payload in which transform has replaced
// each tool declared by input items, then by the payload. The callback receives
// the tool, its index and its original tools array and must not mutate them.
func MapTools(payload *jsonx.Object, transform func(tool jsonx.Value, index int, tools *jsonx.Array) (jsonx.Value, error)) (*jsonx.Object, error) {
	payload = payload.ShallowCopy()
	input, err := arrayMember(payload, "payload", "input", "map")
	if err != nil {
		return nil, err
	}
	mapped, err := mapArray(input, func(value jsonx.Value, _ int, _ *jsonx.Array) (jsonx.Value, error) {
		item, err := toolDeclaringItem(value)
		if err != nil {
			return nil, err
		}
		if item == nil {
			return value, nil
		}
		tools, err := arrayMember(item, "", "tools", "map")
		if err != nil {
			return nil, err
		}
		if tools, err = mapArray(tools, transform); err != nil {
			return nil, err
		}
		item = item.ShallowCopy()
		item.Set("tools", tools)
		return item, nil
	})
	if err != nil {
		return nil, err
	}
	payload.Set("input", mapped)
	if tools, ok := payload.Array("tools"); ok {
		mapped, err := mapArray(tools, transform)
		if err != nil {
			return nil, err
		}
		payload.Set("tools", mapped)
	}

	return payload, nil
}

func mapArray(array *jsonx.Array, transform func(jsonx.Value, int, *jsonx.Array) (jsonx.Value, error)) (*jsonx.Array, error) {
	mapped := array.ShallowCopy()
	for i, value := range array.All() {
		value, err := transform(value, i, array)
		if err != nil {
			return nil, err
		}
		mapped.Set(i, value)
	}
	return mapped, nil
}

// FillEmptyNamespaceDescriptions returns a copy of a canonical payload in which
// every namespace has a description, for upstreams that require one.
func FillEmptyNamespaceDescriptions(payload *jsonx.Object) (*jsonx.Object, error) {
	return MapTools(payload, fillEmptyNamespaceDescription)
}

func fillEmptyNamespaceDescription(tool jsonx.Value, _ int, _ *jsonx.Array) (jsonx.Value, error) {
	object, err := common.ReadableObject(tool, "type")
	if err != nil {
		return nil, err
	}
	kind, _ := object.String("type")
	description, ok := object.String("description")
	if kind != "namespace" || !ok || description != "" {
		return tool, nil
	}
	name, err := common.ToString(object.Field("name"))
	if err != nil {
		return nil, err
	}
	object = object.ShallowCopy()
	object.Set("description", "Tools in the "+name+" namespace.")
	return object, nil
}
