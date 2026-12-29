package openairesponses

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/upstreammeta"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	api "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
)

func roleCompatibility(payload, opts *j.Object) *j.Object {
	role := str(opts, "instructionRole")
	rewrite := opts.Field("inlineSystem") == "rewrite-all"
	if role == "user" {
		top, ok := payload.Text("instructions")
		hasTop := ok && j.IsTextNonEmpty(top)
		var first *j.Object
		if a := arr(payload, "input"); a.Len() > 0 {
			first, _ = a.At(0).(*j.Object)
		}
		empty := hasTop || first.Field("type") != "message" || first.Field("role") != "user"
		out := mapInput(payload, func(item *j.Object) *j.Object {
			if item.Field("type") == "message" && (item.Field("role") == "system" || item.Field("role") == "developer") {
				return with(item, "role", "user")
			}
			return item
		})
		if hasTop {
			input := j.NewArray(j.NewObject(j.M("type", "message"), j.M("role", "user"), j.M("content", top)))
			input.Append(arr(out, "input").Items()...)
			out = with(out, "input", input)
		}
		if empty && payload.Field("instructions") != "" {
			out = with(out, "instructions", "")
		}
		return out
	}
	if !rewrite && (role == "" || role == "preserve") {
		return payload
	}
	leading := true
	return mapInput(payload, func(item *j.Object) *j.Object {
		if item.Field("type") != "message" {
			leading = false
			return item
		}
		r := str(item, "role")
		if role == "developer" && r == "system" || role == "system" && r == "developer" {
			r = role
		}
		if r != "system" {
			leading = false
		} else if rewrite && !leading {
			r = "user"
		}
		if r != str(item, "role") {
			return with(item, "role", r)
		}
		return item
	})
}
func isInventory(o *j.Object) bool {
	return o.Field("type") == "additional_tools" || o.Field("type") == "tool_search_output"
}
func callable(t *j.Object) bool { return t.Field("type") == "function" || t.Field("type") == "custom" }
func nullUnresolvedNamespace(payload, opts *j.Object) *j.Object {
	if opts.Field("openaiResponsesNullUnresolvedFunctionCallNamespace") != true {
		return payload
	}
	flat, nested := map[string]bool{}, map[string]bool{}
	add := func(o *j.Object, includeNested bool) {
		tools := arr(o, "tools")
		if includeNested && tools == nil && !j.IsText(o.Field("tools")) {
			panic(j.TypeErrorf("item.tools is not iterable"))
		}
		for _, v := range tools.All() {
			t, _ := v.(*j.Object)
			if callable(t) {
				flat[str(t, "name")] = true
			} else if includeNested && t.Field("type") == "namespace" {
				members, err := namespaceMembers(t)
				if err != nil {
					panic(err)
				}
				for _, m := range members.All() {
					member, _ := m.(*j.Object)
					nested[str(member, "name")] = true
				}
			}
		}
	}
	if !nullish(payload.Field("tools")) && arr(payload, "tools") == nil {
		panic(j.TypeErrorf("payload.tools?.flatMap is not a function"))
	}
	add(payload, false)
	input := arr(payload, "input")
	if input == nil {
		if _, err := jsProperty(payload.Field("input"), "map"); err != nil {
			panic(err)
		}
		panic(j.TypeErrorf("payload.input.map is not a function"))
	}
	if err := checkItemTypes(input); err != nil {
		panic(err)
	}
	return mapInput(payload, func(item *j.Object) *j.Object {
		if isInventory(item) {
			add(item, true)
		}
		name := str(item, "name")
		if item.Field("type") == "function_call" && item.Field("namespace") == j.Undefined && nested[name] && !flat[name] {
			return with(item, "namespace", nil)
		}
		return item
	})
}
func emptyToolsChoice(payload, opts *j.Object) *j.Object {
	if tools := arr(payload, "tools"); opts.Field("emptyToolsToolChoiceNone") == true && tools != nil && tools.Len() == 0 {
		all, err := api.CollectTools(payload)
		if err != nil {
			panic(err)
		}
		if len(all) == 0 {
			return with(payload, "tool_choice", "none")
		}
	}
	return payload
}
func stripPromptCacheKey(payload, opts *j.Object) *j.Object {
	if opts.Field("stripPromptCacheKey") == true && payload.Field("prompt_cache_key") != j.Undefined {
		return without(payload, "prompt_cache_key")
	}
	return payload
}
func normalizeDeepSeek(payload, opts *j.Object) *j.Object {
	if opts.Field("vendorDialect") == "deepseek" && obj(payload, "reasoning").Field("effort") == "none" {
		out := without(payload, "reasoning")
		out.Set("thinking", j.NewObject(j.M("type", "disabled")))
		return out
	}
	return payload
}
func normalizeQwen(payload, opts *j.Object) *j.Object {
	if opts.Field("vendorDialect") == "qwen" && obj(payload, "reasoning").Field("effort") == "none" {
		out := without(payload, "reasoning")
		out.Set("enable_thinking", false)
		return out
	}
	return payload
}
func forceStoreFalse(payload, opts *j.Object) *j.Object {
	if opts.Field("openaiResponsesStore") == "force-false" && payload.Field("store") != false {
		return with(payload, "store", false)
	}
	return payload
}

const persistentWireEffort = "disabled"

func metaEffort(s string) bool        { return s == "ultra" || s == "persistent" || s == persistentWireEffort }
func nonThinkingOrMeta(s string) bool { return s == "none" || metaEffort(s) }
func effort(model *j.Object) *j.Object {
	return obj(obj(obj(model, "generation"), "reasoning"), "effort")
}
func nativePersistent(kind string, model *j.Object) (bool, error) {
	if obj(obj(model, "endpoints"), "openaiResponses") == nil {
		return false, nil
	}
	ok, err := upstreammeta.ReadChatGPTSupportsDisabledReasoning(kind, model.Field("upstreamData"))
	if err != nil || ok != nil && *ok {
		return ok != nil && *ok, err
	}
	for _, v := range arr(effort(model), "supported").All() {
		if v == "disabled" || v == "persistent" {
			return true, nil
		}
	}
	return false, nil
}
func stripEffort(payload *j.Object) *j.Object {
	r := obj(payload, "reasoning")
	if r.Field("effort") == j.Undefined {
		return payload
	}
	r = without(r, "effort")
	if r.Len() == 0 {
		return without(payload, "reasoning")
	}
	return with(payload, "reasoning", r)
}
func defaultWireEffort(model *j.Object) (string, bool) {
	s, ok := effort(model).String("default")
	return s, ok && !metaEffort(s)
}
func highestThinkingEffort(model *j.Object) string {
	last := ""
	for _, v := range arr(effort(model), "supported").All() {
		s, _ := v.(string)
		if !nonThinkingOrMeta(s) {
			last = s
		}
	}
	return last
}
func remapPersistent(payload *j.Object, kind string, model *j.Object) (*j.Object, error) {
	r := obj(payload, "reasoning")
	if r.Field("effort") != persistentWireEffort {
		return payload, nil
	}
	native, err := nativePersistent(kind, model)
	if native || err != nil {
		return payload, err
	}
	cfg := obj(obj(model, "options"), "openaiResponsesPersistentEffort")
	if cfg == nil {
		return payload, nil
	}
	var value string
	if preset, ok := cfg.String("preset"); ok {
		if preset == "off" {
			return payload, nil
		}
		if preset != "default" {
			value = highestThinkingEffort(model)
		}
		if value == "" {
			var found bool
			value, found = defaultWireEffort(model)
			if !found {
				return stripEffort(payload), nil
			}
		}
	} else {
		value = j.Trim(str(cfg, "value"))
		if value == "" {
			return payload, nil
		}
	}
	return with(payload, "reasoning", with(r, "effort", value)), nil
}
