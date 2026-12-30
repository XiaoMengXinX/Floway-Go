package anthropicmessages

import (
	"fmt"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

// SourceForChatCompletions folds system tool changes into Chat's single tool list.
var SourceForChatCompletions composition.SourceProtocol = chatSource{}

type chatSource struct{ source }

func (s chatSource) Read(payload *jsonx.Object) (*composition.SourceReading, error) {
	projected, err := projectToolChanges(payload)
	if err != nil {
		return nil, err
	}
	return s.source.Read(projected)
}

func projectToolChanges(payload *jsonx.Object) (*jsonx.Object, error) {
	messages, _ := payload.Array("messages")
	tools, _ := payload.Array("tools")
	var declared map[string]bool
	changes := make(map[string]bool)
	history := jsonx.NewArray()
	start := 0
	for i, raw := range messages.All() {
		message, _ := raw.(*jsonx.Object)
		if message.Field("role") != "system" {
			continue
		}
		content, _ := message.Array("content")
		kept := jsonx.NewArray()
		from := 0
		for k, item := range content.All() {
			block, _ := item.(*jsonx.Object)
			kind, _ := block.String("type")
			if kind != "tool_addition" && kind != "tool_removal" {
				continue
			}
			ref, _ := block.Object("tool")
			name, ok := ref.String("name")
			if ref.Field("type") != "tool_reference" || !ok {
				return nil, shared.NewInputError(fmt.Sprintf("messages.%d.content.%d.tool: %s requires a named tool_reference on this route.", i, k, kind))
			}
			if declared == nil {
				declared = clientToolNames(tools)
			}
			if !declared[name] {
				return nil, shared.NewInputError(fmt.Sprintf("messages.%d.content.%d.tool: '%s' does not reference a declared client tool.", i, k, name))
			}
			changes[name] = kind == "tool_addition"
			kept.Append(content.Items()[from:k]...)
			from = k + 1
		}
		if from == 0 {
			continue
		}
		history.Append(messages.Items()[start:i]...)
		start = i + 1
		kept.Append(content.Items()[from:]...)
		if kept.Len() > 0 {
			copy := message.ShallowCopy()
			copy.Set("content", kept)
			history.Append(copy)
		}
	}
	if len(changes) == 0 {
		return payload, nil
	}
	history.Append(messages.Items()[start:]...)
	available := jsonx.NewArray()
	for _, v := range tools.All() {
		tool, _ := v.(*jsonx.Object)
		name, named := tool.String("name")
		enabled, changed := changes[name]
		if !changed {
			enabled = tool.Field("defer_loading") != true
		}
		if !named || enabled {
			available.Append(v)
		}
	}
	out := payload.ShallowCopy()
	out.Set("messages", history)
	out.Set("tools", available)
	return out, nil
}

func clientToolNames(tools *jsonx.Array) map[string]bool {
	declared := make(map[string]bool, tools.Len())
	for _, value := range tools.All() {
		tool, _ := value.(*jsonx.Object)
		if name, ok := tool.String("name"); ok {
			declared[name] = isClientTool(tool)
		}
	}
	return declared
}
