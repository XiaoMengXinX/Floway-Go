package openairesponses

import (
	"fmt"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

func inputError(format string, values ...any) error {
	for i, v := range values {
		s, err := common.ToString(v)
		if err != nil {
			return err
		}
		values[i] = s
	}
	return shared.NewInputError(fmt.Sprintf(format, values...))
}

func RejectProgramCaller(item *jsonx.Object) error {
	if item == nil {
		return jsonx.TypeErrorf("Cannot use 'in' operator to search for 'caller' in null")
	}
	if caller, _ := item.Object("caller"); kind(caller) == "program" {
		return inputError("Cannot translate %s '%s' with a program caller.", item.Field("type"), item.Field("call_id"))
	}
	return nil
}

func toolInventories(payload *jsonx.Object) ([]any, error) {
	tools, ok := payload.Array("tools")
	inventory := slices.Clone(tools.Items())
	if !ok && present(payload.Field("tools")) {
		text, ok := payload.String("tools")
		if !ok {
			return nil, jsonx.TypeErrorf("(payload.tools ?? []) is not iterable")
		}
		inventory = stringElements(text).Items()
	}
	input, _ := payload.Array("input")
	for _, v := range input.All() {
		item, err := common.ReadableObject(v, "type")
		if err != nil {
			return nil, err
		}
		switch kind(item) {
		case "additional_tools", "tool_search_output":
			if extra, ok := item.Array("tools"); ok {
				inventory = append(inventory, extra.Items()...)
			} else {
				inventory = append(inventory, item.Field("tools"))
			}
		}
	}
	return inventory, nil
}

func anyTool(tools []any, match func(*jsonx.Object) bool) bool {
	for _, v := range tools {
		tool, ok := v.(*jsonx.Object)
		if !ok {
			continue
		}
		children, _ := tool.Array("tools")
		if match(tool) || anyTool(children.Items(), match) {
			return true
		}
	}
	return false
}

func hasProgrammaticCaller(tool *jsonx.Object) bool {
	callers, _ := tool.Array("allowed_callers")
	return kind(tool) == "programmatic_tool_calling" || slices.Contains(callers.Items(), any("programmatic"))
}

func rejectTooling(payload *jsonx.Object, inventory []any) error {
	choice, _ := payload.Object("tool_choice")
	if kind(choice) == "programmatic_tool_calling" || anyTool(inventory, hasProgrammaticCaller) {
		return shared.NewInputError("Programmatic OpenAI Responses tooling cannot be translated.")
	}
	if anyTool(inventory, func(t *jsonx.Object) bool { return t.Field("defer_loading") == true }) {
		return shared.NewInputError("Deferred OpenAI Responses tooling cannot be translated.")
	}
	return nil
}

func RejectProgrammaticPayload(payload *jsonx.Object) error {
	tools, err := toolInventories(payload)
	if err != nil {
		return err
	}
	return rejectTooling(payload, tools)
}

func callable(t *jsonx.Object) bool { return kind(t) == "function" || kind(t) == "custom" }

func RequireCallableSelector(v any) (*jsonx.Object, error) {
	o, _ := v.(*jsonx.Object)
	if _, ok := o.String("name"); !ok || !callable(o) || o.Len() != 2 {
		return nil, shared.NewInputError("Cannot translate an allowed_tools selector that is not a function or custom tool.")
	}
	return o, nil
}

func customFormat(v any) (*jsonx.Object, error) {
	f, err := common.ReadableObject(v, "type")
	if err != nil {
		return nil, err
	}
	switch kind(f) {
	case "text":
		return pick(f, "type"), nil
	case "grammar":
		_, d := f.String("definition")
		_, s := f.String("syntax")
		if d && s {
			return pick(f, "type", "definition", "syntax"), nil
		}
	}
	return jsonx.NewObject(jsonx.M("type", "unrecognized"), jsonx.M("value", v)), nil
}

func toolToIR(t, group *jsonx.Object) (*jsonx.Object, error) {
	result := pick(t, "type", "name")
	if ns := group.Field("name"); present(ns) {
		result.Set("namespace", ns)
	} else if ns, ok := t.String("namespace"); ok {
		result.Set("namespace", ns)
	}
	description := t.Field("description")
	if parent := group.Field("description"); parent != jsonx.Undefined && parent != "" {
		if description == jsonx.Undefined || description == "" {
			description = parent
		} else {
			prefix, err := common.ToString(parent)
			if err != nil {
				return nil, err
			}
			child, err := common.ToString(description)
			if err != nil {
				return nil, err
			}
			description = prefix + "\n\n" + child
		}
	}
	if present(description) {
		result.Set("description", description)
	}
	if kind(t) == "function" {
		for _, key := range []string{"parameters", "strict"} {
			if v := t.Field(key); present(v) {
				result.Set(key, v)
			}
		}
	} else if v, ok := t.Get("format"); ok {
		f, err := customFormat(v)
		if err != nil {
			return nil, err
		}
		result.Set("format", f)
	}
	return result, nil
}

type declarations struct {
	tools     []*jsonx.Object
	positions map[string]int
	groups    map[string]bool
}

func identity(t *jsonx.Object) string {
	return common.JSONText(jsonx.NewArray(t.Field("type"), t.Field("namespace"), t.Field("name")))
}

func (d *declarations) add(t, group *jsonx.Object) error {
	tool, err := toolToIR(t, group)
	if err != nil {
		return err
	}
	key := identity(tool)
	if index, ok := d.positions[key]; ok {
		d.tools[index] = tool
	} else {
		d.positions[key] = len(d.tools)
		d.tools = append(d.tools, tool)
	}
	return nil
}

func (d *declarations) addGroup(t *jsonx.Object) error {
	if callable(t) {
		return d.add(t, nil)
	}
	if kind(t) != "namespace" {
		return inputError("Cannot translate OpenAI Responses tool type '%s'.", t.Field("type"))
	}
	if name, ok := t.String("name"); ok {
		d.groups[name] = true
	}
	children, ok := t.Array("tools")
	if !ok {
		if _, err := common.ReadableObject(t.Field("tools"), "flatMap"); err != nil {
			return err
		}
		return jsonx.TypeErrorf("tool.tools.flatMap is not a function")
	}
	for _, v := range children.All() {
		child, err := common.ReadableObject(v, "type")
		if err != nil {
			return err
		}
		if !callable(child) {
			return inputError("Cannot translate non-callable child in namespace '%s'.", t.Field("name"))
		}
		if err := d.add(child, t); err != nil {
			return err
		}
	}
	return nil
}

func (d *declarations) selection(s *jsonx.Object) (*jsonx.Object, error) {
	name := s.Field("name")
	var matched *jsonx.Object
	ambiguous := false
	for _, t := range d.tools {
		if kind(s) != kind(t) {
			continue
		}
		n, err := common.ToString(t.Field("name"))
		if err != nil {
			return nil, err
		}
		ns := t.Field("namespace")
		if !present(ns) {
			if n == name {
				return s, nil
			}
			continue
		}
		namespace, err := common.ToString(ns)
		if err != nil {
			return nil, err
		}
		if name == namespace+"."+n || name == namespace+"__"+n {
			ambiguous = matched != nil
			matched = t
		}
	}
	if ambiguous {
		return nil, inputError("Cannot translate ambiguous tool selector '%s'.", name)
	}
	if matched == nil {
		return s, nil
	}
	return pick(matched, "type", "name", "namespace"), nil
}

func (d *declarations) selectorOf(v any) ([]*jsonx.Object, error) {
	s, _ := v.(*jsonx.Object)
	if kind(s) != "namespace" {
		selector, err := RequireCallableSelector(v)
		if err != nil {
			return nil, err
		}
		selected, err := d.selection(selector)
		return []*jsonx.Object{selected}, err
	}
	name, ok := s.String("name")
	if !ok || s.Len() != 2 {
		return nil, shared.NewInputError("Cannot translate namespace selector extensions.")
	}
	if !d.groups[name] {
		return nil, inputError("Cannot translate group selector '%s' without a matching declaration.", name)
	}
	var selected []*jsonx.Object
	for _, t := range d.tools {
		if t.Field("namespace") == name {
			selected = append(selected, pick(t, "type", "namespace", "name"))
		}
	}
	return selected, nil
}

func (d *declarations) choice(v any) (any, error) {
	if !present(v) {
		return nil, nil
	}
	if name, ok := v.(string); ok {
		switch name {
		case "auto", "none", "required":
			return name, nil
		}
		return nil, inputError("Cannot translate OpenAI Responses tool choice '%s'.", name)
	}
	s, _ := v.(*jsonx.Object)
	if callable(s) {
		return d.selection(s)
	}
	if kind(s) != "allowed_tools" {
		return nil, inputError("Cannot translate OpenAI Responses tool choice type '%s'.", s.Field("type"))
	}
	list, ok := s.Array("tools")
	mode := s.Field("mode")
	if !ok || !shared.IsAllowedToolsMode(mode) {
		return nil, shared.NewInputError("Cannot translate malformed allowed_tools mode or tools array.")
	}
	tools := jsonx.NewArray()
	for _, entry := range list.All() {
		selected, err := d.selectorOf(entry)
		if err != nil {
			return nil, err
		}
		for _, t := range selected {
			tools.Append(t)
		}
	}
	for _, v := range tools.All() {
		t := v.(*jsonx.Object)
		if _, ok := d.positions[identity(t)]; !ok {
			return nil, inputError("Cannot translate allowed_tools selector '%s' without a matching callable declaration.", t.Field("name"))
		}
	}
	if mode == "required" && tools.Len() == 0 {
		return nil, shared.NewInputError("Cannot translate required allowed_tools with an empty callable subset.")
	}
	return jsonx.NewObject(jsonx.M("type", "allowed_tools"), jsonx.M("mode", mode), jsonx.M("tools", tools)), nil
}

func toolsToIR(h *ir.Header, inventory []any, choice any) error {
	d := declarations{positions: map[string]int{}, groups: map[string]bool{}}
	for _, v := range inventory {
		t, err := common.ReadableObject(v, "type")
		if err != nil {
			return err
		}
		if err := d.addGroup(t); err != nil {
			return err
		}
	}
	selected, err := d.choice(choice)
	h.Tools, h.ToolChoice = d.tools, selected
	return err
}
