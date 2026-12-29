package lowering

import (
	"fmt"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

// ResponsesCustomTools is a Responses request without custom tools.
type ResponsesCustomTools struct {
	Payload *jsonx.Object
	plan    *responsesPlan
}

// responsesPlan assigns a function name to every custom tool. Names are
// independent in every namespace and outside of namespaces.
type responsesPlan struct {
	entries    []*responsesTool
	byOriginal map[scopedName]*responsesTool
	byWire     map[scopedName]*responsesTool
	// flatFunctions are the functions outside of namespaces, including those
	// that only occur in the history.
	flatFunctions nameSet
	// declaredSelectors are all spellings by which a tool choice can refer to a
	// declared function.
	declaredSelectors nameSet
	// undeclaredChoices are the custom tools that the tool choice refers to and
	// that do not exist.
	undeclaredChoices nameSet
}

// The zero scope is outside of namespaces.
type scope struct {
	namespace jsonx.Value
	grouped   bool
}

func newScope(namespace jsonx.Value) scope {
	if namespace == jsonx.Undefined {
		return scope{}
	}
	return scope{namespace: namespace, grouped: true}
}

func (s scope) isGrouped() bool { return s.grouped }

// scopedName identifies a tool. The name is JSON text, in which a missing name
// is the same as null.
type scopedName struct {
	scope
	name string
}

func newScopedName(s scope, name jsonx.Value) scopedName {
	if name == jsonx.Undefined {
		name = nil
	}
	return scopedName{s, common.JSONText(name)}
}

type responsesTool struct {
	scope
	originalName jsonx.Value
	wireName     jsonx.Value
	declaration  *jsonx.Object // nil if it only occurs in the history
}

func scopeOf(item *jsonx.Object) scope { return newScope(item.Field("namespace")) }

func namespaceScope(namespace *jsonx.Object) scope { return newScope(namespace.Field("name")) }

// LowerResponsesCustomTools replaces the custom tools of a canonical Responses
// request and everything that refers to them. It returns nil if there is
// nothing to replace, and a *[RequestError] if the request is at fault.
func LowerResponsesCustomTools(payload *jsonx.Object) (*ResponsesCustomTools, error) {
	if found, err := hasResponsesCustomTools(payload); !found || err != nil {
		return nil, err
	}
	plan, err := newResponsesPlan(payload)
	if err != nil {
		return nil, err
	}
	lowered := payload.ShallowCopy()
	if tools, ok := payload.Array("tools"); ok {
		tools, err := plan.lowerTools(tools, "tools")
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
	if input, ok := payload.Array("input"); ok {
		input, err := mapElements(input, plan.lowerInputItem)
		if err != nil {
			return nil, err
		}
		lowered.Set("input", input)
	}
	return &ResponsesCustomTools{lowered, plan}, nil
}

// toolLists yields the places in which a request declares tools.
func toolLists(payload *jsonx.Object) ([]jsonx.Value, error) {
	var lists []jsonx.Value
	if tools, ok := payload.Array("tools"); ok {
		lists = append(lists, tools)
	}
	input, _ := payload.Array("input")
	err := eachElement(input, "type", func(item *jsonx.Object) error {
		if isToolList(item) {
			lists = append(lists, item.Field("tools"))
		}
		return nil
	})
	return lists, err
}

func isToolList(item *jsonx.Object) bool {
	kind := typeOf(item)
	return kind == "additional_tools" || kind == "tool_search_output"
}

// arrayFor returns a value as the array whose method is called.
func arrayFor(value jsonx.Value, method string) (*jsonx.Array, error) {
	if array, ok := value.(*jsonx.Array); ok {
		return array, nil
	}
	if _, err := common.ReadableObject(value, method); err != nil {
		return nil, err
	}
	return nil, jsonx.TypeErrorf("tools.%s is not a function", method)
}

func hasCustomTool(list jsonx.Value) (bool, error) {
	tools, err := arrayFor(list, "some")
	if err != nil {
		return false, err
	}
	for _, value := range tools.All() {
		tool, err := common.ReadableObject(value, "type")
		if err != nil {
			return false, err
		}
		switch typeOf(tool) {
		case "custom":
			return true, nil
		case "namespace":
			nested, err := arrayFor(tool.Field("tools"), "some")
			if err != nil {
				return false, err
			}
			if found, err := containsType(nested, "custom"); found || err != nil {
				return found, err
			}
		}
	}
	return false, nil
}

func hasResponsesCustomTools(payload *jsonx.Object) (bool, error) {
	lists, err := toolLists(payload)
	if err != nil {
		return false, err
	}
	for _, tools := range lists {
		if found, err := hasCustomTool(tools); found || err != nil {
			return found, err
		}
	}
	input, _ := payload.Array("input")
	if found, err := containsType(input, "custom_tool_call"); found || err != nil {
		return found, err
	}
	if found, err := containsType(input, "custom_tool_call_output"); found || err != nil {
		return found, err
	}
	choice, _ := payload.Object("tool_choice")
	if typeOf(choice) == "custom" {
		return true, nil
	}
	if typeOf(choice) == "allowed_tools" {
		allowed, _ := choice.Array("tools")
		return hasType(allowed, "custom"), nil
	}
	return false, nil
}

func newResponsesPlan(payload *jsonx.Object) (*responsesPlan, error) {
	plan := &responsesPlan{
		byOriginal: map[scopedName]*responsesTool{}, byWire: map[scopedName]*responsesTool{},
		flatFunctions: nameSet{}, declaredSelectors: nameSet{}, undeclaredChoices: nameSet{},
	}
	functions := map[scope]nameSet{{}: plan.flatFunctions}
	taken := map[scope]nameSet{}
	add := func(sets map[scope]nameSet, s scope, name jsonx.Value) {
		if sets[s] == nil {
			sets[s] = nameSet{}
		}
		sets[s][name] = true
	}
	type candidate struct {
		tool              *responsesTool
		priorNullFunction bool
	}
	var customs []candidate
	addCustom := func(s scope, item, declaration *jsonx.Object) {
		name := item.Field("name")
		add(taken, s, name)
		customs = append(customs, candidate{
			tool:              &responsesTool{scope: s, originalName: name, declaration: declaration},
			priorNullFunction: functions[newScope(nil)][name],
		})
	}
	addFunction := func(s scope, item *jsonx.Object) jsonx.Value {
		name := item.Field("name")
		add(functions, s, name)
		add(taken, s, name)
		return name
	}

	lists, err := toolLists(payload)
	if err != nil {
		return nil, err
	}
	for _, list := range lists {
		tools, ok := list.(*jsonx.Array)
		if !ok {
			return nil, jsonx.TypeErrorf("tools is not iterable")
		}
		err := eachElement(tools, "type", func(tool *jsonx.Object) error {
			switch typeOf(tool) {
			case "function":
				plan.declaredSelectors[addFunction(scope{}, tool)] = true
			case "custom":
				addCustom(scope{}, tool, tool)
			case "namespace":
				nested, ok := tool.Array("tools")
				if !ok {
					return jsonx.TypeErrorf("tool.tools is not iterable")
				}
				return eachElement(nested, "type", func(child *jsonx.Object) error {
					switch typeOf(child) {
					case "function":
						name := addFunction(namespaceScope(tool), child)
						for _, separator := range qualifiedSeparators {
							selector, err := qualifiedName(tool.Field("name"), separator, name)
							if err != nil {
								return err
							}
							plan.declaredSelectors[selector] = true
						}
					case "custom":
						addCustom(namespaceScope(tool), child, child)
					}
					return nil
				})
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	input, _ := payload.Array("input")
	if err := eachElement(input, "type", func(item *jsonx.Object) error {
		switch typeOf(item) {
		case "function_call":
			s := scopeOf(item)
			addFunction(s, item)
			if s.isGrouped() && s.namespace == nil {
				add(taken, scope{}, item.Field("name"))
			}
		case "custom_tool_call":
			addCustom(scopeOf(item), item, nil)
		}
		return nil
	}); err != nil {
		return nil, err
	}

	for _, entry := range customs {
		tool := entry.tool
		key := newScopedName(tool.scope, tool.originalName)
		if plan.byOriginal[key] != nil {
			continue
		}
		reserved := functions[tool.scope]
		// Flat history sees null-namespace functions preceding its first call.
		if !tool.isGrouped() && (entry.priorNullFunction || tool.declaration != nil && functions[newScope(nil)][tool.originalName]) {
			reserved = nameSet{tool.originalName: true}
		}
		wireName, err := allocateLoweredCustomToolName(tool.originalName, reserved, taken[tool.scope])
		if err != nil {
			return nil, err
		}
		tool.wireName = wireName
		plan.entries = append(plan.entries, tool)
		plan.byOriginal[key] = tool
		plan.byWire[newScopedName(tool.scope, wireName)] = tool
	}
	return plan, nil
}

func (p *responsesPlan) lowerTools(tools *jsonx.Array, basePath string) (*jsonx.Array, error) {
	return mapObjects(tools, func(i int, tool *jsonx.Object) (*jsonx.Object, error) {
		path := fmt.Sprintf("%s[%d]", basePath, i)
		switch typeOf(tool) {
		case "custom":
			return p.lowerDeclaration(scope{}, tool, path)
		case "namespace":
			nested, _ := tool.Array("tools")
			if !hasType(nested, "custom") {
				return tool, nil
			}
			nested, err := mapObjects(nested, func(j int, child *jsonx.Object) (*jsonx.Object, error) {
				if typeOf(child) != "custom" {
					return child, nil
				}
				return p.lowerDeclaration(namespaceScope(tool), child, fmt.Sprintf("%s.tools[%d]", path, j))
			})
			if err != nil {
				return nil, err
			}
			return with(tool, jsonx.M("tools", nested)), nil
		}
		return tool, nil
	})
}

func (p *responsesPlan) lowerDeclaration(s scope, tool *jsonx.Object, path string) (*jsonx.Object, error) {
	format, err := parseFormat(tool.Field("format"), path+".format", func(format *jsonx.Object) *jsonx.Object { return format })
	if err != nil {
		return nil, err
	}
	return with(without(tool, "format"),
		jsonx.M("type", "function"),
		jsonx.M("name", p.wireName(s, tool)),
		jsonx.M("parameters", CustomToolInputSchema(format)),
		jsonx.M("strict", false),
	), nil
}

// wireName returns the function name for a custom declaration or call.
func (p *responsesPlan) wireName(s scope, item *jsonx.Object) jsonx.Value {
	return p.byOriginal[newScopedName(s, item.Field("name"))].wireName
}

// qualifiedSeparators are what may stand between a namespace and a name that
// are written as one name.
var qualifiedSeparators = []string{".", "__"}

func qualifiedName(namespace jsonx.Value, separator string, name jsonx.Value) (string, error) {
	prefix, err := common.ToString(namespace)
	if err != nil {
		return "", err
	}
	suffix, err := common.ToString(name)
	return prefix + separator + suffix, err
}

// matchQualified finds the tools in namespaces to which name may refer. For each
// it returns the qualified name with the tool's other name, where from and to
// say which is which.
func (p *responsesPlan) matchQualified(name jsonx.Value, from, to func(*responsesTool) jsonx.Value) (tools []*responsesTool, renamed []string, err error) {
	for _, tool := range p.entries {
		if !tool.isGrouped() {
			continue
		}
		for _, separator := range qualifiedSeparators {
			candidate, err := qualifiedName(tool.namespace, separator, from(tool))
			if err != nil {
				return nil, nil, err
			}
			if name != jsonx.Value(candidate) {
				continue
			}
			other, err := qualifiedName(tool.namespace, separator, to(tool))
			if err != nil {
				return nil, nil, err
			}
			tools, renamed = append(tools, tool), append(renamed, other)
		}
	}
	return tools, renamed, nil
}

func originalName(tool *responsesTool) jsonx.Value { return tool.originalName }
func wireName(tool *responsesTool) jsonx.Value     { return tool.wireName }

func (p *responsesPlan) lowerToolChoice(value jsonx.Value) (jsonx.Value, error) {
	return mapToolChoice(value, p.lowerSelector)
}

// mapToolChoice transforms every selector of a tool choice.
func mapToolChoice(value jsonx.Value, transform func(selector *jsonx.Object, param string) (*jsonx.Object, error)) (jsonx.Value, error) {
	choice, ok := value.(*jsonx.Object)
	if !ok {
		return value, nil
	}
	if typeOf(choice) != "allowed_tools" {
		return transform(choice, "tool_choice")
	}
	tools, ok := choice.Array("tools")
	if !ok {
		return choice, nil
	}
	tools, err := mapObjects(tools, func(i int, selector *jsonx.Object) (*jsonx.Object, error) {
		return transform(selector, fmt.Sprintf("tool_choice.tools[%d]", i))
	})
	if err != nil {
		return nil, err
	}
	return with(choice, jsonx.M("tools", tools)), nil
}

func (p *responsesPlan) lowerSelector(selector *jsonx.Object, param string) (*jsonx.Object, error) {
	name, ok := selector.String("name")
	if typeOf(selector) != "custom" || !ok {
		return selector, nil
	}
	lowered := func(name jsonx.Value) (*jsonx.Object, error) {
		return with(selector, jsonx.M("type", "function"), jsonx.M("name", name)), nil
	}
	if tool := p.byOriginal[newScopedName(scope{}, name)]; tool != nil {
		return lowered(tool.wireName)
	}
	_, matches, err := p.matchQualified(name, originalName, wireName)
	switch {
	case err != nil:
		return nil, err
	case len(matches) > 1:
		return nil, &RequestError{Message: "Cannot lower ambiguous custom tool selector '" + name + "'.", Param: param}
	case len(matches) == 1:
		return lowered(matches[0])
	case p.declaredSelectors[name]:
		return nil, undeclaredSelectorError(name, param)
	}
	p.undeclaredChoices[name] = true
	return lowered(name)
}

func (p *responsesPlan) lowerInputItem(i int, item *jsonx.Object) (*jsonx.Object, error) {
	switch typeOf(item) {
	case "additional_tools", "tool_search_output":
		tools, _ := item.Array("tools")
		if found, err := hasCustomTool(tools); !found || err != nil {
			return item, err
		}
		tools, err := p.lowerTools(tools, fmt.Sprintf("input[%d].tools", i))
		if err != nil {
			return nil, err
		}
		return with(item, jsonx.M("tools", tools)), nil
	case "custom_tool_call":
		input, ok := item.String("input")
		if !ok {
			return nil, jsonx.TypeErrorf("Cannot lower unloaded LazyText custom_tool_call.input at input[%d]", i)
		}
		id, err := upstreamID(item.Field("id"))
		if err != nil {
			return nil, err
		}
		return with(without(item, "type", "input", "id", "name"),
			jsonx.M("type", "function_call"),
			jsonx.M("name", p.wireName(scopeOf(item), item)),
			jsonx.M("arguments", WrapCustomToolInput(input)),
			jsonx.M("id", id),
		), nil
	case "custom_tool_call_output":
		return with(without(item, "type"), jsonx.M("type", "function_call_output")), nil
	}
	return item, nil
}

const (
	customToolCallIDPrefix = "ctc_"
	functionCallIDPrefix   = "fc_"
)

func upstreamID(id jsonx.Value) (jsonx.Value, error) {
	if text, ok := id.(string); ok {
		return toUpstreamFunctionCallID(text), nil
	}
	if id == jsonx.Undefined {
		return id, nil
	}
	if _, err := common.ReadableObject(id, "startsWith"); err != nil {
		return nil, err
	}
	return nil, jsonx.TypeErrorf("id.startsWith is not a function")
}

func toUpstreamFunctionCallID(id string) string {
	if rest, ok := strings.CutPrefix(id, customToolCallIDPrefix); ok {
		return functionCallIDPrefix + rest
	}
	return id
}

// toClientCustomToolCallID is the inverse of toUpstreamFunctionCallID that also
// accepts foreign IDs.
func toClientCustomToolCallID(id string, newID func() string) string {
	switch rest, isFunction := strings.CutPrefix(id, functionCallIDPrefix); {
	case id == "":
		return newID()
	case isFunction:
		return customToolCallIDPrefix + rest
	case strings.HasPrefix(id, customToolCallIDPrefix):
		return id
	}
	return customToolCallIDPrefix + id
}

func (p *responsesPlan) restoreTools(list jsonx.Value) (*jsonx.Array, error) {
	tools, err := arrayFor(list, "map")
	if err != nil {
		return nil, err
	}
	return mapElements(tools, func(_ int, tool *jsonx.Object) (*jsonx.Object, error) {
		switch typeOf(tool) {
		case "function":
			return p.restoreDeclaration(scope{}, tool), nil
		case "namespace":
			nested, err := arrayFor(tool.Field("tools"), "map")
			if err != nil {
				return nil, err
			}
			nested, err = mapElements(nested, func(_ int, child *jsonx.Object) (*jsonx.Object, error) {
				if typeOf(child) != "function" {
					return child, nil
				}
				return p.restoreDeclaration(namespaceScope(tool), child), nil
			})
			if err != nil {
				return nil, err
			}
			return with(tool, jsonx.M("tools", nested)), nil
		}
		return tool, nil
	})
}

func (p *responsesPlan) restoreDeclaration(s scope, tool *jsonx.Object) *jsonx.Object {
	if entry := p.byWire[newScopedName(s, tool.Field("name"))]; entry != nil && entry.declaration != nil {
		return entry.declaration
	}
	return tool
}

func (p *responsesPlan) restoreToolChoice(choice jsonx.Value) (jsonx.Value, error) {
	return mapToolChoice(choice, func(selector *jsonx.Object, _ string) (*jsonx.Object, error) {
		name, ok := selector.String("name")
		if typeOf(selector) != "function" || !ok {
			return selector, nil
		}
		restored := jsonx.Value(name)
		if tool := p.byWire[newScopedName(scope{}, name)]; tool != nil {
			restored = tool.originalName
		} else if tool, qualified, err := p.matchQualifiedWire(name); err != nil {
			return nil, err
		} else if tool != nil {
			restored = qualified
		} else if !p.undeclaredChoices[name] {
			return selector, nil
		}
		return with(selector, jsonx.M("type", "custom"), jsonx.M("name", restored)), nil
	})
}

// matchQualifiedWire finds the one tool in a namespace to which an upstream
// refers by a flat name, unless that is the name of a function. It also returns
// the qualified original name.
func (p *responsesPlan) matchQualifiedWire(name jsonx.Value) (tool *responsesTool, qualified string, err error) {
	if p.flatFunctions[name] {
		return nil, "", nil
	}
	tools, matches, err := p.matchQualified(name, wireName, originalName)
	if err != nil || len(tools) != 1 {
		return nil, "", err
	}
	return tools[0], matches[0], nil
}

// resolveCall returns the custom tool that a function call stands for, or nil.
func (p *responsesPlan) resolveCall(item *jsonx.Object) (*responsesTool, error) {
	s, name := scopeOf(item), item.Field("name")
	tool := p.byWire[newScopedName(s, name)]
	if tool != nil {
		return tool, nil
	}
	if _, named := s.namespace.(string); named {
		return nil, nil
	}
	if s.isGrouped() {
		s = scope{}
	} else {
		s = newScope(nil)
	}
	if tool := p.byWire[newScopedName(s, name)]; tool != nil {
		return tool, nil
	}
	tool, _, err := p.matchQualifiedWire(name)
	return tool, err
}

func toClientCustomToolCall(item *jsonx.Object, id string, tool *responsesTool, input jsonx.Value) *jsonx.Object {
	call := with(without(item, "type", "arguments", "id", "name", "namespace"),
		jsonx.M("type", "custom_tool_call"), jsonx.M("id", id), jsonx.M("name", tool.originalName))
	if tool.isGrouped() {
		call.Set("namespace", tool.namespace)
	}
	call.Set("input", input)
	return call
}
