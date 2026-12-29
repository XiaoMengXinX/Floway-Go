package composition

import (
	"slices"
	"strconv"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

const maxToolNameLength = 64

// Slicing a name precedes its conversion to text in a generated identifier.
func sliceName(field string, name jsonx.Value, end int) (string, error) {
	switch v := name.(type) {
	case string:
		return jsonx.Slice(v, 0, end), nil
	case *jsonx.Array:
		return common.ToString(jsonx.NewArray(v.Items()[:min(end, v.Len())]...))
	default:
		if _, err := common.ReadableObject(name, "slice"); err != nil {
			return "", err
		}
		return "", jsonx.TypeErrorf("%s.slice is not a function", field)
	}
}

// ToolIdentity is the name of a tool as the client knows it.
type ToolIdentity struct {
	Name      jsonx.Value
	Namespace jsonx.Value // nil if it is in none
}

// ToolNames lets a target reader undo [AllocateToolNames].
type ToolNames struct {
	// Custom holds the names of declared custom tools.
	Custom map[string]bool
	// Original holds the tools whose name was changed.
	Original map[string]ToolIdentity
}

// callable identifies a tool within a request.
type callable struct {
	key       string
	name      jsonx.Value
	namespace jsonx.Value
}

func callableOf(selector *jsonx.Object, kind jsonx.Value) callable {
	name := selector.Field("name")
	namespace := selector.Field("namespace")
	key := common.JSONText(jsonx.NewArray(kind, namespace, name))
	return callable{key, name, namespace}
}

func callableOfCall(item *jsonx.Object) callable {
	if item.Field("type") == "custom_tool_call" {
		return callableOf(item, "custom")
	}
	return callableOf(item, "function")
}

// AllocateToolNames replaces the names of tools for a target without
// namespaces in which functions and custom tools share their names. Tool results
// and restored turns stay as they are.
func AllocateToolNames(request ir.Header, turns []ir.Turn) (ir.Header, []ir.Turn, ToolNames, error) {
	fail := func(err error) (ir.Header, []ir.Turn, ToolNames, error) { return ir.Header{}, nil, ToolNames{}, err }
	var callables []callable
	declared := map[string]bool{}
	for _, tool := range request.Tools {
		c := callableOf(tool, tool.Field("type"))
		if declared[c.key] {
			name, err := common.ToString(c.name)
			if err != nil {
				return fail(err)
			}
			return fail(shared.NewInputError("Cannot translate repeated declarations of tool '" + name + "'."))
		}
		declared[c.key] = true
		callables = append(callables, c)
	}
	for _, turn := range turns {
		if turn.Kind != ir.AssistantTurn {
			continue
		}
		for _, item := range turn.Items {
			if isCall(item) {
				callables = append(callables, callableOfCall(item))
			}
		}
	}

	wireNames, err := assignToolNames(callables)
	if err != nil {
		return fail(err)
	}
	names := ToolNames{Custom: map[string]bool{}, Original: map[string]ToolIdentity{}}
	for _, c := range callables {
		wireName, ok := wireNames[c.key].(string)
		if !ok {
			continue
		}
		if c.namespace != jsonx.Undefined {
			names.Original[wireName] = ToolIdentity{c.name, c.namespace}
		} else if c.name != wireName {
			names.Original[wireName] = ToolIdentity{Name: c.name}
		}
	}

	if request.Tools != nil {
		request.Tools = slices.Clone(request.Tools)
		for i, tool := range request.Tools {
			name := wireNames[callables[i].key]
			request.Tools[i] = renameSelector(tool, name)
			if text, ok := name.(string); ok && tool.Field("type") == "custom" {
				names.Custom[text] = true
			}
		}
	}
	choice, err := renameToolChoice(request.ToolChoice, wireNames)
	if err != nil {
		return fail(err)
	}
	request.ToolChoice = choice

	renamed := slices.Clone(turns)
	for i, turn := range turns {
		if turn.Kind != ir.AssistantTurn {
			continue
		}
		renamed[i].Items = slices.Clone(turn.Items)
		for j, item := range turn.Items {
			if isCall(item) {
				call := item.ShallowCopy()
				call.Set("name", wireNames[callableOfCall(item).key])
				renamed[i].Items[j] = call
			}
		}
	}
	return request, renamed, names, nil
}

func renameSelector(selector *jsonx.Object, name jsonx.Value) *jsonx.Object {
	renamed := selector.ShallowCopy()
	renamed.Delete("namespace")
	renamed.Set("name", name)
	return renamed
}

func renameToolChoice(value jsonx.Value, wireNames map[string]jsonx.Value) (jsonx.Value, error) {
	choice, ok := value.(*jsonx.Object)
	if !ok {
		return value, nil
	}
	rename := func(selector *jsonx.Object) (*jsonx.Object, error) {
		c := callableOf(selector, selector.Field("type"))
		name, ok := wireNames[c.key]
		if !ok {
			if c.namespace != jsonx.Undefined {
				namespace, err := common.ToString(c.namespace)
				if err != nil {
					return nil, err
				}
				text, err := common.ToString(c.name)
				if err != nil {
					return nil, err
				}
				return nil, shared.NewInputError("Cannot translate a selector for undeclared grouped tool '" + namespace + "." + text + "'.")
			}
			name = c.name
		}
		return renameSelector(selector, name), nil
	}
	if kind, _ := choice.String("type"); kind != "allowed_tools" {
		return rename(choice)
	}
	tools, _ := choice.Array("tools")
	renamed := jsonx.NewArray()
	for _, item := range tools.All() {
		selector, _ := item.(*jsonx.Object)
		selector, err := rename(selector)
		if err != nil {
			return nil, err
		}
		renamed.Append(selector)
	}
	choice = choice.ShallowCopy()
	choice.Set("tools", renamed)
	return choice, nil
}

// assignToolNames gives every callable a name of its own. Those outside of
// namespaces keep theirs, except that the second kind of tool with a name gets a
// suffix.
func assignToolNames(callables []callable) (map[string]jsonx.Value, error) {
	taken := map[jsonx.Value]bool{}
	for _, c := range callables {
		if c.namespace == jsonx.Undefined {
			taken[c.name] = true
		}
	}
	assigned := map[string]jsonx.Value{}
	keptName := map[jsonx.Value]bool{}
	nextSuffix := map[jsonx.Value]int{} // where to continue the search for a base
	for _, c := range callables {
		if _, ok := assigned[c.key]; ok {
			continue
		}
		base := c.name
		if c.namespace != jsonx.Undefined {
			var err error
			base, err = groupedBaseName(c)
			if err != nil {
				return nil, err
			}
		} else if !keptName[c.name] {
			keptName[c.name] = true
			assigned[c.key] = c.name
			continue
		}
		for n := max(nextSuffix[base], 1); ; n++ {
			suffix := ""
			if n > 1 {
				suffix = "_" + strconv.Itoa(n)
			}
			prefix, err := sliceName("name", base, maxToolNameLength-len(suffix))
			if err != nil {
				return nil, err
			}
			candidate := prefix + suffix
			if !taken[candidate] {
				taken[candidate] = true
				assigned[c.key] = candidate
				nextSuffix[base] = n + 1
				break
			}
		}
	}
	return assigned, nil
}

// groupedBaseName joins namespace and name with characters that every upstream
// accepts, one for every UTF-16 code unit.
func groupedBaseName(c callable) (string, error) {
	namespace, err := sliceName("namespace", c.namespace, maxToolNameLength)
	if err != nil {
		return "", err
	}
	scope := jsonx.Slice(namespace+"_", 0, maxToolNameLength)
	units := jsonx.UTF16Units(scope)
	local, err := sliceName("name", c.name, maxToolNameLength-len(units))
	if err != nil {
		return "", err
	}
	units = append(units, jsonx.UTF16Units(local)...)
	name := make([]byte, len(units))
	for i, unit := range units {
		name[i] = '_'
		if unit >= 'a' && unit <= 'z' || unit >= 'A' && unit <= 'Z' || unit >= '0' && unit <= '9' || unit == '-' {
			name[i] = byte(unit)
		}
	}
	return string(name), nil
}
