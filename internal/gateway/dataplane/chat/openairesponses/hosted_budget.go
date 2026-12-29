package openairesponses

import j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"

func isNativeHostedToolOrCall(item *j.Object) bool {
	switch hType(item) {
	case "file_search", "file_search_call", "image_generation", "image_generation_call",
		"code_interpreter", "code_interpreter_call", "mcp", "mcp_call", "web_search_call":
		return true
	case "tool_search", "tool_search_call":
		return item.Field("execution") != "client"
	case "shell", "shell_call":
		env := obj(item, "environment")
		return env != nil && hType(env) != "local"
	default:
		return isHostedWebSearchTool(item)
	}
}

func (l *hostedLoop) reserveHostedCall() bool {
	if !l.limited {
		return true
	}
	if l.remaining <= 0 {
		return false
	}
	l.remaining--
	return true
}

func allowsHostedCall(value any, name string) bool {
	if nullish(value) {
		return true
	}
	if choice, ok := value.(string); ok {
		return choice != "none"
	}
	for _, v := range toolSelectors(hObj(value)).All() {
		selector := hObj(v)
		if hType(selector) == "function" && selector.Field("name") == name {
			return true
		}
	}
	return false
}

func (l *hostedLoop) clientTools(tools *j.Array) *j.Array {
	out := j.NewArray()
	for _, v := range tools.All() {
		tool := hObj(v)
		if isNativeHostedToolOrCall(tool) {
			continue
		}
		if name, ok := tool.String("name"); ok && hType(tool) == "function" && tool.Field("namespace") == j.Undefined && l.dispatchers[name] != nil {
			continue
		}
		out.Append(v)
	}
	return out
}

// next owns the expanded input array, but its items may be shared with history.
func (l *hostedLoop) afterHostedBudget(next *j.Object, input *j.Array) {
	hasTools := false
	if tools := arr(next, "tools"); tools != nil {
		remaining := l.clientTools(tools)
		next.Set("tools", remaining)
		hasTools = remaining.Len() > 0
	}
	for i, v := range input.All() {
		item := hObj(v)
		if hostedContainer(item) {
			remaining := l.clientTools(arr(item, "tools"))
			input.Set(i, with(item, "tools", remaining))
			hasTools = hasTools || remaining.Len() > 0
		}
	}
	choice := obj(next, "tool_choice")
	if hType(choice) == "allowed_tools" {
		remaining := l.clientTools(arr(choice, "tools"))
		if remaining.Len() > 0 {
			updated := with(choice, "mode", "auto")
			updated.Set("tools", remaining)
			next.Set("tool_choice", updated)
			return
		}
	} else if hasTools {
		next.Set("tool_choice", "auto")
		return
	}
	next.Set("tool_choice", "none")
}
