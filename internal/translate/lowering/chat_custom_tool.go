package lowering

import (
	"fmt"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

// ChatCustomTools is a Chat Completions request without custom tools.
type ChatCustomTools struct {
	Payload        *jsonx.Object
	originalByWire map[string]string
}

// chatPlan maps the names of custom tools to those of functions.
type chatPlan struct {
	wireByOriginal    map[jsonx.Value]jsonx.Value
	originalByWire    map[string]string
	declaredFunctions nameSet
}

// LowerChatCustomTools replaces the custom tools of a Chat Completions request
// and everything that refers to them. It returns nil if there is nothing to
// replace, and a *[RequestError] if the request is at fault.
func LowerChatCustomTools(payload *jsonx.Object) (*ChatCustomTools, error) {
	if found, err := hasChatCustomTools(payload); !found || err != nil {
		return nil, err
	}
	plan, err := newChatPlan(payload)
	if err != nil {
		return nil, err
	}
	lowered := payload.ShallowCopy()
	if tools, ok := payload.Array("tools"); ok {
		tools, err := mapObjects(tools, plan.lowerTool)
		if err != nil {
			return nil, err
		}
		lowered.Set("tools", tools)
	}
	if choice, ok := payload.Get("tool_choice"); ok {
		choice, err := plan.lowerToolChoice(choice)
		if err != nil {
			return nil, err
		}
		lowered.Set("tool_choice", choice)
	}
	if messages, ok := payload.Array("messages"); ok {
		messages, err := mapObjects(messages, plan.lowerMessage)
		if err != nil {
			return nil, err
		}
		lowered.Set("messages", messages)
	}
	return &ChatCustomTools{lowered, plan.originalByWire}, nil
}

func hasChatCustomTools(payload *jsonx.Object) (bool, error) {
	tools, _ := payload.Array("tools")
	if tools == nil && !isNullish(payload.Field("tools")) {
		return false, jsonx.TypeErrorf("payload.tools?.some is not a function")
	}
	if found, err := containsType(tools, "custom"); found || err != nil {
		return found, err
	}
	choice, _ := payload.Object("tool_choice")
	switch typeOf(choice) {
	case "custom":
		return true, nil
	case "allowed_tools":
		allowed, _ := choice.Object("allowed_tools")
		tools, _ := allowed.Array("tools")
		if hasType(tools, "custom") {
			return true, nil
		}
	}
	messages, _ := payload.Array("messages")
	if messages == nil {
		if _, err := common.ReadableObject(payload.Field("messages"), "some"); err != nil {
			return false, err
		}
		return false, jsonx.TypeErrorf("payload.messages.some is not a function")
	}
	for _, value := range messages.All() {
		message, err := common.ReadableObject(value, "role")
		if err != nil {
			return false, err
		}
		calls := assistantToolCalls(message)
		if message.Field("role") == "assistant" && calls == nil && !isNullish(message.Field("tool_calls")) {
			return false, jsonx.TypeErrorf("message.tool_calls?.some is not a function")
		}
		if found, err := containsType(calls, "custom"); found || err != nil {
			return found, err
		}
	}
	return false, nil
}

func chatIterable(value jsonx.Value) bool {
	switch value.(type) {
	case *jsonx.Array, string:
		return true
	}
	return isNullish(value)
}

func assistantToolCalls(message *jsonx.Object) *jsonx.Array {
	if role, _ := message.String("role"); role != "assistant" {
		return nil
	}
	calls, _ := message.Array("tool_calls")
	return calls
}

func newChatPlan(payload *jsonx.Object) (*chatPlan, error) {
	plan := &chatPlan{map[jsonx.Value]jsonx.Value{}, map[string]string{}, nameSet{}}
	functions, taken := nameSet{}, nameSet{}
	var customs []jsonx.Value
	addFunction := func(value jsonx.Value) (name jsonx.Value, err error) {
		function, err := common.ReadableObject(value, "name")
		if err != nil {
			return nil, err
		}
		name = function.Field("name")
		functions[name], taken[name] = true, true
		return name, nil
	}
	addCustom := func(value jsonx.Value) error {
		custom, err := common.ReadableObject(value, "name")
		if err != nil {
			return err
		}
		customs = append(customs, custom.Field("name"))
		taken[custom.Field("name")] = true
		return nil
	}

	const invalidList = "object is not iterable (cannot read property Symbol(Symbol.iterator))"
	if !chatIterable(payload.Field("functions")) {
		return nil, jsonx.TypeErrorf(invalidList)
	}
	legacy, _ := payload.Array("functions")
	for _, function := range legacy.All() {
		name, err := addFunction(function)
		if err != nil {
			return nil, err
		}
		plan.declaredFunctions[name] = true
	}
	tools, _ := payload.Array("tools")
	err := eachElement(tools, "type", func(tool *jsonx.Object) error {
		switch typeOf(tool) {
		case "custom":
			return addCustom(tool.Field("custom"))
		case "function":
			name, err := addFunction(tool.Field("function"))
			plan.declaredFunctions[name] = true
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	messages, _ := payload.Array("messages")
	if messages == nil {
		return nil, jsonx.TypeErrorf("payload.messages is not iterable")
	}
	err = eachElement(messages, "role", func(message *jsonx.Object) error {
		if role, _ := message.String("role"); role != "assistant" {
			return nil
		}
		if call, ok := message.Object("function_call"); ok {
			if _, err := addFunction(call); err != nil {
				return err
			}
		}
		if !chatIterable(message.Field("tool_calls")) {
			return jsonx.TypeErrorf(invalidList)
		}
		return eachElement(assistantToolCalls(message), "type", func(call *jsonx.Object) error {
			switch typeOf(call) {
			case "custom":
				return addCustom(call.Field("custom"))
			case "function":
				_, err := addFunction(call.Field("function"))
				return err
			}
			return nil
		})
	})
	if err != nil {
		return nil, err
	}

	for _, name := range customs {
		if _, ok := plan.wireByOriginal[name]; ok {
			continue
		}
		wire, err := allocateLoweredCustomToolName(name, functions, taken)
		if err != nil {
			return nil, err
		}
		plan.wireByOriginal[name] = wire
		if name, ok := name.(string); ok {
			plan.originalByWire[wire.(string)] = name
		}
	}
	return plan, nil
}

func (p *chatPlan) lowerTool(i int, tool *jsonx.Object) (*jsonx.Object, error) {
	if typeOf(tool) != "custom" {
		return tool, nil
	}
	custom, _ := tool.Object("custom")
	path := fmt.Sprintf("tools[%d].custom.format", i)
	format, err := parseFormat(custom.Field("format"), path, func(format *jsonx.Object) *jsonx.Object {
		grammar, _ := format.Object("grammar")
		return grammar
	})
	if err != nil {
		return nil, err
	}
	return jsonx.NewObject(jsonx.M("type", "function"), jsonx.M("function", jsonx.NewObject(
		jsonx.M("name", p.wireByOriginal[custom.Field("name")]),
		jsonx.M("description", custom.Field("description")),
		jsonx.M("parameters", CustomToolInputSchema(format)),
		jsonx.M("strict", false),
	))), nil
}

func (p *chatPlan) lowerToolChoice(value jsonx.Value) (jsonx.Value, error) {
	choice, ok := value.(*jsonx.Object)
	if !ok {
		return value, nil
	}
	if typeOf(choice) != "allowed_tools" {
		return p.lowerSelector(choice, "tool_choice")
	}
	allowed, _ := choice.Object("allowed_tools")
	tools, ok := allowed.Array("tools")
	if !ok {
		return choice, nil
	}
	tools, err := mapObjects(tools, func(i int, selector *jsonx.Object) (*jsonx.Object, error) {
		return p.lowerSelector(selector, fmt.Sprintf("tool_choice.allowed_tools.tools[%d]", i))
	})
	if err != nil {
		return nil, err
	}
	return with(choice, jsonx.M("allowed_tools", with(allowed, jsonx.M("tools", tools)))), nil
}

func (p *chatPlan) lowerSelector(selector *jsonx.Object, param string) (*jsonx.Object, error) {
	custom, _ := selector.Object("custom")
	name, ok := custom.String("name")
	if typeOf(selector) != "custom" || !ok {
		return selector, nil
	}
	if wire, ok := p.wireByOriginal[name].(string); ok {
		name = wire
	} else if p.declaredFunctions[name] {
		return nil, undeclaredSelectorError(name, param)
	}
	return with(without(selector, "custom"),
		jsonx.M("type", "function"), jsonx.M("function", jsonx.NewObject(jsonx.M("name", name)))), nil
}

func (p *chatPlan) lowerMessage(_ int, message *jsonx.Object) (*jsonx.Object, error) {
	calls := assistantToolCalls(message)
	if !hasType(calls, "custom") {
		return message, nil
	}
	calls, err := mapObjects(calls, func(_ int, call *jsonx.Object) (*jsonx.Object, error) {
		if typeOf(call) != "custom" {
			return call, nil
		}
		custom, _ := call.Object("custom")
		input := custom.Field("input")
		if jsonx.IsLazyText(input) {
			return nil, jsonx.TypeErrorf("Custom tool call input contains spilled LazyText; unspill before lowering")
		}
		return with(without(call, "type", "custom"),
			jsonx.M("type", "function"),
			jsonx.M("function", jsonx.NewObject(
				jsonx.M("name", p.wireByOriginal[custom.Field("name")]), jsonx.M("arguments", WrapCustomToolInput(input)),
			)),
		), nil
	})
	if err != nil {
		return nil, err
	}
	return with(message, jsonx.M("tool_calls", calls)), nil
}
