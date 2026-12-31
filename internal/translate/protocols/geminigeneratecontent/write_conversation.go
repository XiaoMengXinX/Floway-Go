package geminigeneratecontent

import (
	"cmp"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

const SkipThoughtSignatureValidator = "skip_thought_signature_validator"

func parseFunctionCallArguments(value jsonx.Value) (*jsonx.Object, error) {
	text, ok := value.(string)
	if !ok && value != jsonx.Undefined {
		if _, err := common.ReadableObject(value, "trim"); err != nil {
			return nil, err
		}
		return nil, jsonx.TypeErrorf("argumentsJson.trim is not a function")
	}
	if jsonx.Trim(text) == "" {
		return jsonx.NewObject(), nil
	}
	v, err := jsonx.Parse(text)
	if err == nil {
		if v == nil {
			return jsonx.NewObject(), nil
		}
		if obj, ok := v.(*jsonx.Object); ok {
			return obj, nil
		}
	}
	return jsonx.NewObject(jsonx.M("raw_arguments", text)), nil
}

func assistantParts(items []*jsonx.Object, priorCall bool) ([]jsonx.Value, error) {
	var parts []jsonx.Value
	for _, item := range items {
		switch item.Field("type") {
		case "message":
			content, _ := item.Array("content")
			if content.Len() == 0 {
				parts = append(parts, wireText(""))
			}
			for _, v := range content.All() {
				part := v.(*jsonx.Object)
				kind, _ := part.String("type")
				parts = append(parts, wireText(part.Field(kind)))
			}
		case "function_call", "custom_tool_call":
			var args *jsonx.Object
			if item.Field("type") == "custom_tool_call" {
				args = jsonx.NewObject(jsonx.M("input", item.Field("input")))
			} else {
				var err error
				args, err = parseFunctionCallArguments(item.Field("arguments"))
				if err != nil {
					return nil, err
				}
			}
			call := jsonx.NewObject(jsonx.M("id", item.Field("call_id")), jsonx.M("name", item.Field("name")), jsonx.M("args", args))
			part := jsonx.NewObject(jsonx.M("functionCall", call))
			if !priorCall {
				part.Set("thoughtSignature", SkipThoughtSignatureValidator)
				priorCall = true
			}
			parts = append(parts, part)
		}
	}
	return parts, nil
}

func wireContent(role string, parts *jsonx.Array) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("role", role), jsonx.M("parts", parts))
}

type conversation struct {
	system, contents           *jsonx.Array
	model                      *jsonx.Array
	hasCall, pending, hoisting bool
}

func (c *conversation) appendModelContent(parts []jsonx.Value) {
	c.hoisting = false
	if len(parts) == 0 {
		c.pending = c.model == nil
		return
	}
	if c.model == nil {
		c.model = jsonx.NewArray()
		c.contents.Append(wireContent("model", c.model))
	}
	c.pending = false
	c.model.Append(parts...)
	for _, v := range parts {
		if v.(*jsonx.Object).Has("functionCall") {
			c.hasCall = true
			break
		}
	}
}

func (c *conversation) appendClient(items []*jsonx.Object, matches map[*jsonx.Object]MatchedCall) error {
	var user []jsonx.Value
	var results []resultParts
	for _, item := range items {
		kind := item.Field("type")
		role := item.Field("role")
		switch {
		case kind == "tool_result":
			c.hoisting = false
			result, err := buildToolResult(item, matches[item])
			if err != nil {
				return err
			}
			results = append(results, result)
		case kind == "instruction" || role == "system" || role == "developer":
			content, _ := item.Array("content")
			for _, v := range content.All() {
				part, err := common.ReadableObject(v, "text")
				if err != nil {
					return err
				}
				text := part.Field("text")
				hasText, err := shared.IsTextNonEmpty(text)
				if err != nil {
					return err
				}
				if !hasText {
					continue
				}
				if c.hoisting {
					c.system.Append(wireText(text))
				} else {
					user = append(user, wireText(text))
				}
			}
			if kind == "instruction" {
				c.hoisting = false
			}
		default:
			c.hoisting = false
			parts, err := userMessageParts(item)
			if err != nil {
				return err
			}
			user = append(user, parts...)
		}
	}
	if len(results) == 0 && len(user) == 0 {
		return nil
	}
	if c.pending {
		c.appendModelContent([]jsonx.Value{wireText("")})
	}
	c.model = nil
	c.hasCall = false
	parts := jsonx.NewArray()
	if len(results) > 0 {
		slices.SortStableFunc(results, func(a, b resultParts) int { return cmp.Compare(a.order, b.order) })
		responses := jsonx.NewArray()
		for _, result := range results {
			responses.Append(result.response)
			parts.Append(result.lifted...)
		}
		c.contents.Append(wireContent("user", responses))
	}
	parts.Append(user...)
	if parts.Len() > 0 {
		c.contents.Append(wireContent("user", parts))
	}
	return nil
}

func buildConversation(turns []ir.Turn, matches map[*jsonx.Object]MatchedCall, omitSentinel bool) (*jsonx.Array, *jsonx.Array, error) {
	c := conversation{system: jsonx.NewArray(), contents: jsonx.NewArray(), hoisting: true}
	for _, turn := range turns {
		switch turn.Kind {
		case ir.RestoredTurn:
			var parts []jsonx.Value
			for _, content := range turn.Restored.Turn.(*jsonx.Array).All() {
				parts = append(parts, partsOf(content).Items()...)
			}
			c.appendModelContent(parts)
		case ir.AssistantTurn:
			parts, err := assistantParts(turn.Items, omitSentinel || c.hasCall)
			if err != nil {
				return nil, nil, err
			}
			c.appendModelContent(parts)
		case ir.ClientTurn:
			if err := c.appendClient(turn.Items, matches); err != nil {
				return nil, nil, err
			}
		}
	}
	return c.system, c.contents, nil
}
