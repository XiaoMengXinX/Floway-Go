package openairesponses

import (
	"crypto/rand"
	"encoding/hex"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
)

// GeneratedItemType is a type of item for which the gateway creates IDs.
type GeneratedItemType string

const (
	MessageItem             GeneratedItemType = "message"
	ReasoningItem           GeneratedItemType = "reasoning"
	WebSearchCallItem       GeneratedItemType = "web_search_call"
	FunctionCallItem        GeneratedItemType = "function_call"
	CustomToolCallItem      GeneratedItemType = "custom_tool_call"
	CompactionItem          GeneratedItemType = "compaction"
	ImageGenerationCallItem GeneratedItemType = "image_generation_call"
)

var generatedItemPrefixes = map[GeneratedItemType]string{
	MessageItem:             "msg",
	ReasoningItem:           "rs",
	WebSearchCallItem:       "ws",
	FunctionCallItem:        "fc",
	CustomToolCallItem:      "ctc",
	CompactionItem:          "cmp",
	ImageGenerationCallItem: "ig",
}

// GenerateItemID returns a new random ID such as
// msg_0123456789abcdef0123456789abcdef. It panics if itemType is not one of the
// constants.
func GenerateItemID(itemType GeneratedItemType) string {
	var random [16]byte
	rand.Read(random[:])
	id, err := formatItemID(itemType, random)
	if err != nil {
		panic(err)
	}
	return id
}

func formatItemID(itemType GeneratedItemType, random [16]byte) (string, error) {
	prefix, ok := generatedItemPrefixes[itemType]
	if !ok {
		return "", jsonx.TypeErrorf("Unknown generated OpenAI Responses item type: %s", itemType)
	}
	return prefix + "_" + hex.EncodeToString(random[:]), nil
}

var assistantItemTypes = []string{
	"reasoning", "function_call", "custom_tool_call", "web_search_call", "file_search_call", "computer_call",
	"tool_search_call", "program", "agent_message", "multi_agent_call", "image_generation_call",
	"code_interpreter_call", "local_shell_call", "shell_call", "apply_patch_call", "mcp_call", "mcp_list_tools",
	"mcp_approval_request",
}

// IsAssistantItem reports whether an input item was produced by the model.
// Compactions are not counted; see [IsOutputBoundaryItem].
func IsAssistantItem(item *jsonx.Object) bool {
	kind, _ := item.String("type")
	if kind == "message" {
		role, _ := item.String("role")
		return role == "assistant"
	}
	return slices.Contains(assistantItemTypes, kind)
}

// IsCompactionItem reports whether item holds a compacted conversation.
func IsCompactionItem(item *jsonx.Object) bool {
	switch kind, _ := item.String("type"); kind {
	case "compaction", "compaction_summary", "context_compaction":
		return true
	}
	return false
}

// IsOutputBoundaryItem reports whether item can be the last output of an earlier
// response, so that previous_response_id can replace the input up to it.
func IsOutputBoundaryItem(item *jsonx.Object) bool {
	return IsAssistantItem(item) || IsCompactionItem(item)
}

// ToInputItem converts an output item to the input item that replays it, or nil
// if it cannot be replayed. The item is not modified, and returned itself if
// nothing has to change. A malformed item is a TypeError.
func ToInputItem(item *jsonx.Object) (*jsonx.Object, error) {
	item = without(item, "created_by")
	switch kind, _ := item.String("type"); kind {
	case "message":
		content, err := arrayMember(item, "historyItem", "content", "map")
		if err != nil {
			return nil, err
		}
		replayed, err := toInputContent(content)
		if err != nil {
			return nil, err
		}
		if replayed != content {
			item = item.ShallowCopy()
			item.Set("content", replayed)
		}
	case "function_call":
		item = without(item, "parsed_arguments")
	case "shell_call_output":
		output, err := arrayMember(item, "historyItem", "output", "map")
		if err != nil {
			return nil, err
		}
		entries := jsonx.NewArray()
		for _, value := range output.All() {
			entry, ok := jsvalue.OwnProperties(value)
			if !ok {
				if value == nil {
					return nil, jsonx.TypeErrorf("Cannot destructure property 'created_by' of 'object null' as it is null.")
				}
				return nil, jsonx.TypeErrorf("Cannot destructure property 'created_by' of 'undefined' as it is undefined.")
			}
			entry = entry.ShallowCopy()
			entry.Delete("created_by")
			entries.Append(entry)
		}
		item = item.ShallowCopy()
		item.Set("output", entries)
	case "computer_call_output":
		if status, _ := item.String("status"); status == "failed" {
			return nil, nil
		}
	case "custom_tool_call_output":
		status, ok := item.Get("status")
		if !ok {
			return item, nil
		}
		if status != "completed" {
			return nil, nil
		}
		item = item.ShallowCopy()
		item.Delete("status")
	}
	return item, nil
}

// toInputContent returns content itself if nothing has to change.
func toInputContent(content *jsonx.Array) (*jsonx.Array, error) {
	replayed := content
	for i, value := range content.All() {
		part, err := common.ReadableObject(value, "type")
		if err != nil {
			return nil, err
		}
		kind, _ := part.String("type")
		if kind != "output_text" && kind != "refusal" {
			continue
		}
		clean := without(part, "parsed")
		if clean == part {
			continue
		}
		if replayed == content {
			replayed = content.ShallowCopy()
		}
		replayed.Set(i, clean)
	}
	return replayed, nil
}

// without returns object itself, or a copy if it has a member key to remove.
func without(object *jsonx.Object, key string) *jsonx.Object {
	if !object.Has(key) {
		return object
	}
	object = object.ShallowCopy()
	object.Delete(key)
	return object
}
