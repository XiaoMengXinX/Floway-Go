package anthropicmessages

import (
	"fmt"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

func (turn messageTurn) toIR() ([]ir.Turn, error) {
	var turns []ir.Turn
	if turn.role == ir.ClientTurn {
		turns = []ir.Turn{{Kind: ir.ClientTurn}}
	}
	for i, value := range turn.items.All() {
		message, _ := value.(*jsonx.Object)
		if turn.role == ir.AssistantTurn {
			segments, err := assistantSegments(message.Field("content"), turn.first+i)
			if err != nil {
				return nil, err
			}
			turns = append(turns, segments...)
		} else {
			items, err := clientItems(message, turn.first+i)
			if err != nil {
				return nil, err
			}
			turns[0].Items = append(turns[0].Items, items...)
		}
	}
	return turns, nil
}

func messageBlocks(content jsonx.Value) (*jsonx.Array, error) {
	if blocks, ok := content.(*jsonx.Array); ok {
		return blocks, nil
	}
	if _, err := common.ReadableObject(content, "entries"); err != nil {
		return nil, err
	}
	return nil, jsonx.TypeErrorf("message.content.entries is not a function or its return value is not iterable")
}

func unsupportedBlock(i, j int, block *jsonx.Object, reason string) error {
	kind, err := common.ToString(block.Field("type"))
	if err != nil {
		return err
	}
	return shared.NewInputError(fmt.Sprintf("messages.%d.content.%d.type: '%s' %s", i, j, kind, reason))
}

func clientMessage(role jsonx.Value, parts *jsonx.Array) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("type", "message"), jsonx.M("role", role), jsonx.M("content", parts))
}

func resultItem(block *jsonx.Object, output jsonx.Value, failed bool) *jsonx.Object {
	item := jsonx.NewObject(jsonx.M("type", "tool_result"), jsonx.M("call_id", block.Field("tool_use_id")), jsonx.M("output", output))
	if failed {
		item.Set("is_error", true)
	}
	return item
}

func clientItems(message *jsonx.Object, i int) ([]*jsonx.Object, error) {
	role, content := message.Field("role"), message.Field("content")
	if role != "user" && role != "system" {
		name, err := common.ToString(role)
		if err != nil {
			return nil, err
		}
		return nil, shared.NewInputError(fmt.Sprintf("messages.%d.role: role '%s' is not supported on this model", i, name))
	}
	if role == "system" || jsonx.IsText(content) {
		parts, err := textParts(content)
		if err != nil {
			return nil, err
		}
		return []*jsonx.Object{clientMessage(role, parts)}, nil
	}
	blocks, err := messageBlocks(content)
	if err != nil {
		return nil, err
	}
	var items []*jsonx.Object
	parts := jsonx.NewArray()
	flush := func() {
		if parts.Len() > 0 {
			items = append(items, clientMessage(role, parts))
			parts = jsonx.NewArray()
		}
	}
	for j, value := range blocks.All() {
		block, err := common.ReadableObject(value, "type")
		if err != nil {
			return nil, err
		}
		if block.Field("type") == "tool_result" {
			flush()
			output, err := readToolOutput(block.Field("content"))
			if err != nil {
				return nil, err
			}
			items = append(items, resultItem(block, output, block.Field("is_error") == true))
			continue
		}
		part, err := userContentPart(block)
		if err != nil {
			return nil, err
		}
		if part == nil {
			return nil, unsupportedBlock(i, j, block, "content blocks are not supported in user content.")
		}
		parts.Append(part)
	}
	flush()
	return items, nil
}

func isServerToolResult(block *jsonx.Object) bool {
	switch block.Field("type") {
	case "web_search_tool_result", "web_fetch_tool_result", "code_execution_tool_result",
		"bash_code_execution_tool_result", "text_editor_code_execution_tool_result", "tool_search_tool_result":
		return true
	}
	return false
}

func stringified(value jsonx.Value) jsonx.Value {
	if value == jsonx.Undefined {
		return jsonx.Undefined
	}
	return common.JSONText(value)
}

// Each server result ends its assistant turn and becomes a separate client turn.
func assistantSegments(content jsonx.Value, i int) ([]ir.Turn, error) {
	var turns []ir.Turn
	var items []*jsonx.Object
	parts := jsonx.NewArray()
	flushMessage := func() {
		if parts.Len() > 0 {
			items = append(items, jsonx.NewObject(jsonx.M("type", "message"), jsonx.M("content", parts)))
			parts = jsonx.NewArray()
		}
	}
	flushTurn := func() {
		flushMessage()
		if len(items) > 0 {
			turns = append(turns, ir.Turn{Kind: ir.AssistantTurn, Items: items})
			items = nil
		}
	}
	if jsonx.IsText(content) {
		parts.Append(textBlock(content))
		flushTurn()
		return turns, nil
	}
	blocks, err := messageBlocks(content)
	if err != nil {
		return nil, err
	}
	for j, value := range blocks.All() {
		block, err := common.ReadableObject(value, "type")
		if err != nil {
			return nil, err
		}
		switch block.Field("type") {
		case "text":
			parts.Append(textBlock(block.Field("text")))
		case "redacted_thinking":
			continue
		case "thinking":
			thinking := block.Field("thinking")
			nonempty, err := shared.IsTextNonEmpty(thinking)
			if err != nil {
				return nil, err
			}
			if nonempty {
				flushMessage()
				items = append(items, jsonx.NewObject(jsonx.M("type", "reasoning"), jsonx.M("summary", jsonx.NewArray(thinking))))
			}
		case "tool_use", "server_tool_use":
			flushMessage()
			items = append(items, jsonx.NewObject(
				jsonx.M("type", "function_call"), jsonx.M("call_id", block.Field("id")),
				jsonx.M("name", block.Field("name")), jsonx.M("arguments", stringified(block.Field("input"))),
			))
		default:
			if !isServerToolResult(block) {
				return nil, unsupportedBlock(i, j, block, "assistant content blocks are not supported on this model")
			}
			flushTurn()
			result, _ := block.Object("content")
			kind, _ := result.String("type")
			item := resultItem(block, stringified(block.Field("content")), strings.HasSuffix(kind, "_error"))
			turns = append(turns, ir.Turn{Kind: ir.ClientTurn, Items: []*jsonx.Object{item}})
		}
	}
	flushTurn()
	return turns, nil
}
