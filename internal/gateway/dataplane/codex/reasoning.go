package codex

import (
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type ModelSource struct {
	UpstreamModelID           string
	Endpoints                 shared.Endpoints
	Options                   shared.Options
	Generation                shared.GenerationInfo
	SupportsDisabledReasoning *bool
	PersistentEffort          *jsonx.Object
}

func (s ModelSource) efforts() *jsonx.Array {
	return array(object(object(s.Generation, "reasoning"), "effort"), "supported")
}

func isNativePersistentSource(s ModelSource) bool {
	if !s.Endpoints.Has("openaiResponses") {
		return false
	}
	efforts := s.efforts().Items()
	return s.SupportsDisabledReasoning != nil && *s.SupportsDisabledReasoning || slices.Contains(efforts, "disabled") || slices.Contains(efforts, "persistent")
}

// A native source takes precedence over any configured effort.
func isShimmedPersistentSource(s ModelSource) bool {
	if s.PersistentEffort == nil || isNativePersistentSource(s) {
		return false
	}
	if s.PersistentEffort.Has("value") {
		return jsonx.Trim(text(s.PersistentEffort, "value")) != ""
	}
	return s.PersistentEffort.Field("preset") != "off"
}

func pinsEffort(m catalog.InternalModel) bool {
	for _, v := range array(object(m, "aliasedFrom"), "targets").All() {
		if object(object(v.(*jsonx.Object), "rules"), "reasoning").Has("effort") {
			return true
		}
	}
	return false
}

func reasoningLevel(effort string) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("effort", effort), jsonx.M("description", ""))
}

func declaredLevels(m catalog.InternalModel, sources []ModelSource, inherited *jsonx.Array) *jsonx.Array {
	reasoning := object(object(m, "generation"), "reasoning")
	registry := object(reasoning, "effort")
	if registry == nil {
		if !m.Has("aliasedFrom") && !slices.ContainsFunc(sources, func(s ModelSource) bool { return s.SupportsDisabledReasoning != nil }) {
			return inherited
		}
		return nil
	}
	levels := jsonx.NewArray()
	if reasoning.Field("can_disable") == true {
		levels.Append(reasoningLevel("none"))
	}
	for _, effort := range array(registry, "supported").All() {
		levels.Append(reasoningLevel(effort.(string)))
	}
	return levels
}

func supportsThinking(sources []ModelSource, effort string) bool {
	if effort == "none" || effort == "disabled" {
		return false
	}
	for _, s := range sources {
		if supported := s.efforts(); supported != nil {
			if !slices.Contains(supported.Items(), jsonx.Value(effort)) {
				return false
			}
		} else if s.SupportsDisabledReasoning != nil {
			return false
		}
	}
	return true
}

func reasoningEffort(v jsonx.Value) string {
	level, _ := v.(*jsonx.Object)
	return text(level, "effort")
}

func setUltraFallback(entry CatalogModel, wire, supported *jsonx.Array, thinking []string, legacy bool, fallback string) {
	if !entry.Has("multi_agent_version") {
		entry.Set("multi_agent_version", "v2")
	}
	mapped := entry.Field("multi_agent_reasoning_effort")
	if mapped == nil {
		if levelByEffort(wire, "max") != nil {
			mapped = "max"
		} else {
			for i := supported.Len() - 1; i >= 0; i-- {
				if e := reasoningEffort(supported.At(i)); e != "ultra" {
					mapped = e
					break
				}
			}
		}
	}
	if value, ok := mapped.(string); legacy || !ok || !slices.Contains(thinking, value) {
		entry.Set("multi_agent_reasoning_effort", fallback)
	}
}

func applyReasoning(entry CatalogModel, m catalog.InternalModel, sources []ModelSource, caps Capabilities, compatible bool) (*jsonx.Object, error) {
	original := array(entry, "supported_reasoning_levels")
	levels := declaredLevels(m, sources, original)
	wire := jsonx.NewArray()
	var thinking []string
	for _, v := range levels.All() {
		if v == nil {
			return nil, jsonx.TypeErrorf("Cannot destructure property 'effort' of 'object null' as it is null.")
		}
		effort := reasoningEffort(v)
		if effort == "ultra" || effort == "persistent" {
			continue
		}
		wire.Append(v)
		if supportsThinking(sources, effort) {
			thinking = append(thinking, effort)
		}
	}
	version := caps.ClientVersion
	legacy := version != "" && !MeetsCodexMinimum(version, "0.151.0")
	ultra := caps.UltraReasoningLevel
	if ultra == nil && version == "" {
		ultra = levelByEffort(levels, "ultra")
	}
	var fallback string
	switch {
	case len(thinking) == 0 || legacy && !slices.Contains(thinking, "max"):
		ultra = nil
	case legacy:
		fallback = "max"
	default:
		fallback = thinking[len(thinking)-1]
	}

	profile := caps.PersistentProfile
	if profile == nil && version != "" && SupportsBundledPersistent(version) {
		profile = BundledPersistentProfile
	}
	var native, shimmed bool
	if version != "" && len(sources) > 0 && !pinsEffort(m) {
		native = !legacy && compatible && object(m, "endpoints").Has("openaiResponses")
		for _, s := range sources {
			if isShimmedPersistentSource(s) {
				native = false
				shimmed = profile != nil
			} else if !isNativePersistentSource(s) {
				native, shimmed = false, false
				break
			}
		}
	}
	persistent := native || shimmed
	supported := jsonx.NewArray()
	for _, v := range levels.All() {
		e := reasoningEffort(v)
		if e == "ultra" && ultra == nil || e == "persistent" && !persistent {
			continue
		}
		supported.Append(v)
	}
	if ultra != nil && levelByEffort(supported, "ultra") == nil {
		supported.Append(ultra)
	}
	if persistent && levelByEffort(supported, "persistent") == nil {
		preset := levelByEffort(original, "persistent")
		if preset == nil {
			preset = object(profile, "reasoningLevel")
		}
		if preset == nil {
			preset = reasoningLevel("persistent")
		}
		supported.Append(preset)
	}
	entry.Set("supported_reasoning_levels", supported)
	if ultra != nil {
		setUltraFallback(entry, wire, supported, thinking, legacy, fallback)
	}
	if registry := object(object(object(m, "generation"), "reasoning"), "effort"); registry != nil {
		entry.Set("default_reasoning_level", registry.Field("default"))
	}
	if preferred, ok := entry.String("default_reasoning_level"); ok && !(preferred == "none" && supported.Len() == 0) && levelByEffort(supported, preferred) == nil {
		var first jsonx.Value
		if wire.Len() > 0 {
			level, _ := wire.At(0).(*jsonx.Object)
			first = level.Field("effort")
		}
		entry.Set("default_reasoning_level", first)
	}
	if shimmed {
		return profile, nil
	}
	return nil, nil
}
