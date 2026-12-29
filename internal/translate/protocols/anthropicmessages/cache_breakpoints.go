package anthropicmessages

import (
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
)

// Clients of other protocols cannot ask for prompt caching, so a request gets a
// breakpoint after each of its long-lived sections. The functions modify the
// objects they are given.

func addCacheBreakpoint(block *jsonx.Object) {
	block.Set("cache_control", jsonx.NewObject(jsonx.M("type", "ephemeral")))
}

func addSystemCacheBreakpoint(system []*jsonx.Object) {
	if len(system) > 0 {
		addCacheBreakpoint(system[len(system)-1])
	}
}

func addToolCacheBreakpoint(tools []*jsonx.Object) {
	for _, tool := range slices.Backward(tools) {
		if kind := tool.Field("type"); !jsvalue.Truthy(kind) || kind == "custom" {
			addCacheBreakpoint(tool)
			return
		}
	}
}

func addMessageCacheBreakpoint(messages []*jsonx.Object) error {
	for _, message := range slices.Backward(messages) {
		if text, ok := message.Text("content"); ok {
			block := textBlock(text)
			addCacheBreakpoint(block)
			message.Set("content", jsonx.NewArray(block))
			return nil
		}
		content, ok := message.Array("content")
		if !ok {
			if _, err := common.ReadableObject(message.Field("content"), "length"); err != nil {
				return err
			}
			continue
		}
		for _, item := range slices.Backward(content.Items()) {
			block, err := common.ReadableObject(item, "type")
			if err != nil {
				return err
			}
			switch kind, _ := block.String("type"); kind {
			case "text", "image", "tool_use", "tool_result":
				addCacheBreakpoint(block)
				return nil
			}
		}
	}
	return nil
}
