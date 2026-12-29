package catalog

import (
	"cmp"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/collation"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type AliasInput struct {
	RealModels                 []InternalModel
	GatewayAddressableModelIDs map[string]InternalModel
	CallerAddressableModelIDs  map[string]InternalModel
	Aliases                    []*contracts.ModelAlias
	NarrowTargets              bool
}

type availableTarget struct {
	target contracts.AliasTarget
	model  InternalModel
}

func intersectField[T any](items []*jsonx.Object, key string) []T {
	values := make([]T, len(items))
	for i, item := range items {
		value, ok := item.Field(key).(T)
		if !ok {
			return nil
		}
		values[i] = value
	}
	return values
}

func intersectArrays(arrays []*jsonx.Array) *jsonx.Array {
	common := jsonx.NewArray()
	if len(arrays) == 0 {
		return common
	}
next:
	for _, v := range arrays[0].All() {
		for _, other := range arrays[1:] {
			if !slices.Contains(other.Items(), v) {
				continue next
			}
		}
		common.Append(v)
	}
	return common
}

func effectiveGenerationForIntersection(g shared.GenerationInfo, target contracts.AliasTarget) shared.GenerationInfo {
	pinned := object(target.Rules, "reasoning")
	reasoning := object(g, "reasoning")
	if pinned == nil || reasoning == nil {
		return g
	}
	reasoning = reasoning.ShallowCopy()
	for _, key := range []string{"effort", "budget_tokens"} {
		if pinned.Has(key) {
			reasoning.Delete(key)
		}
	}
	if pinned.Field("adaptive") == true {
		reasoning.Delete("adaptive")
	}
	g = g.ShallowCopy()
	if reasoning.Has("effort") || reasoning.Has("budget_tokens") || reasoning.Has("adaptive") {
		g.Set("reasoning", reasoning)
	} else {
		g.Delete("reasoning")
	}
	if g.Len() == 0 {
		return nil
	}
	return g
}

func compareNumbers(a, b jsonx.Number) int {
	return cmp.Compare(a.Float64(), b.Float64())
}

func intersectReasoning(list []*jsonx.Object) *jsonx.Object {
	out := jsonx.NewObject()
	efforts := intersectField[*jsonx.Object](list, "effort")
	supported := intersectArrays(intersectField[*jsonx.Array](efforts, "supported"))
	if supported.Len() > 0 {
		d := efforts[0].Field("default")
		if !slices.Contains(supported.Items(), d) || slices.ContainsFunc(efforts, func(e *jsonx.Object) bool { return e.Field("default") != d }) {
			d = supported.At(0)
		}
		out.Set("effort", jsonx.NewObject(jsonx.M("supported", supported), jsonx.M("default", d)))
	}
	budgets := intersectField[*jsonx.Object](list, "budget_tokens")
	mins, maxs := intersectField[jsonx.Number](budgets, "min"), intersectField[jsonx.Number](budgets, "max")
	if len(mins) > 0 && len(maxs) > 0 {
		lo, hi := slices.MaxFunc(mins, compareNumbers), slices.MinFunc(maxs, compareNumbers)
		if compareNumbers(lo, hi) <= 0 {
			out.Set("budget_tokens", jsonx.NewObject(jsonx.M("min", lo), jsonx.M("max", hi)))
		}
	}
	if len(intersectField[bool](list, "adaptive")) > 0 {
		out.Set("adaptive", true)
	}
	if out.Len() == 0 {
		return nil
	}
	if len(intersectField[bool](list, "can_disable")) > 0 {
		out.Set("can_disable", true)
	}
	return out
}

func intersectGeneration(list []shared.GenerationInfo) shared.GenerationInfo {
	out := jsonx.NewObject()
	mods := intersectField[*jsonx.Object](list, "modalities")
	in := intersectArrays(intersectField[*jsonx.Array](mods, "input"))
	output := intersectArrays(intersectField[*jsonx.Array](mods, "output"))
	if in.Len() > 0 && output.Len() > 0 {
		out.Set("modalities", jsonx.NewObject(jsonx.M("input", in), jsonx.M("output", output)))
	}
	if values := intersectField[bool](list, "image_detail_original"); len(values) > 0 {
		out.Set("image_detail_original", !slices.Contains(values, false))
	}
	if r := intersectReasoning(intersectField[*jsonx.Object](list, "reasoning")); r != nil {
		out.Set("reasoning", r)
	}
	if out.Len() == 0 {
		return nil
	}
	return out
}

var limitKeys = []string{"max_context_window_tokens", "max_prompt_tokens", "max_output_tokens"}

func intersectLimits(list []*jsonx.Object) *jsonx.Object {
	out := jsonx.NewObject()
	for _, k := range limitKeys {
		if values := intersectField[jsonx.Number](list, k); len(values) > 0 {
			out.Set(k, slices.MinFunc(values, compareNumbers))
		}
	}
	return out
}

func commonOpaqueBlobCompatibilityScope(items []availableTarget) shared.OpaqueBlobScope {
	first := object(items[0].model, scopeKey)
	for _, item := range items[1:] {
		if !sameScope(first, object(item.model, scopeKey)) {
			return boundScope()
		}
	}
	return first
}

func buildAliasedFrom(alias *contracts.ModelAlias, input AliasInput) *jsonx.Object {
	targets := jsonx.NewArray()
	for _, t := range alias.Targets {
		if !input.NarrowTargets || input.CallerAddressableModelIDs[t.TargetModelID] != nil {
			targets.Append(t.Object())
		}
	}
	return jsonx.NewObject(jsonx.M("selection", string(alias.Selection)), jsonx.M("targets", targets))
}

type metadata struct {
	limits     *jsonx.Object
	generation shared.GenerationInfo
}

func computeAutomaticMetadata(items []availableTarget, kind shared.ModelKind) metadata {
	limits := make([]*jsonx.Object, len(items))
	for i, item := range items {
		limits[i] = object(item.model, "limits")
	}
	result := metadata{limits: intersectLimits(limits)}
	if kind != shared.Generation {
		return result
	}
	generations := make([]shared.GenerationInfo, len(items))
	for i, item := range items {
		generations[i] = effectiveGenerationForIntersection(object(item.model, "generation"), item.target)
		if generations[i] == nil {
			return result
		}
	}
	result.generation = intersectGeneration(generations)
	return result
}

func mergeWithOverride(m metadata, override *jsonx.Object) metadata {
	if v, ok := override.Object("limits"); ok {
		m.limits = v
	}
	if v, ok := override.Object("generation"); ok {
		m.generation = v
	}
	return m
}

func synthesizeOne(alias *contracts.ModelAlias, input AliasInput) InternalModel {
	var available []availableTarget
	reachable := false
	endpoints := jsonx.NewObject()
	for _, target := range alias.Targets {
		m := input.GatewayAddressableModelIDs[target.TargetModelID]
		if m == nil || m.Field("kind") != string(alias.Kind) {
			continue
		}
		available = append(available, availableTarget{target, m})
		reachable = reachable || input.CallerAddressableModelIDs[target.TargetModelID] != nil
		unionEndpoints(endpoints, object(m, "endpoints"))
	}
	if !reachable {
		return nil
	}
	display := alias.Name
	if alias.DisplayName != nil {
		display = *alias.DisplayName
	} else if len(alias.Targets) == 1 {
		t := alias.Targets[0]
		display = contracts.ComposeAliasDisplayName(t.TargetModelID, t.Rules)
	}
	override, _ := alias.AnnouncedMetadata.(*jsonx.Object)
	meta := mergeWithOverride(computeAutomaticMetadata(available, alias.Kind), override)
	out := jsonx.NewObject(
		jsonx.M("id", alias.Name),
		jsonx.M("display_name", display),
		jsonx.M("limits", meta.limits),
		jsonx.M("kind", string(alias.Kind)),
		jsonx.M("endpoints", endpoints),
		jsonx.M(scopeKey, commonOpaqueBlobCompatibilityScope(available)),
		jsonx.M("aliasedFrom", buildAliasedFrom(alias, input)),
	)
	if meta.generation != nil {
		out.Set("generation", meta.generation)
	}
	if len(available) == 1 {
		out.Set("pricing", available[0].model.Field("pricing"))
	}
	return out
}

func sortAliases(aliases []*contracts.ModelAlias) {
	slices.SortStableFunc(aliases, func(a, b *contracts.ModelAlias) int {
		if c := cmp.Compare(a.SortOrder, b.SortOrder); c != 0 {
			return c
		}
		return collation.Compare(a.Name, b.Name)
	})
}

func SynthesizeListedAliases(input AliasInput) []InternalModel {
	var visible []*contracts.ModelAlias
	for _, a := range input.Aliases {
		if a.VisibleInModelsList {
			visible = append(visible, a)
		}
	}
	sortAliases(visible)
	var out []InternalModel
	for _, a := range visible {
		if m := synthesizeOne(a, input); m != nil {
			out = append(out, m)
		}
	}
	return out
}

func MergeAliasesIntoModels(input AliasInput) []InternalModel {
	aliases := SynthesizeListedAliases(input)
	if len(aliases) == 0 {
		return slices.Clone(input.RealModels)
	}
	names := make(map[string]bool, len(aliases))
	for _, a := range aliases {
		names[modelID(a)] = true
	}
	out := make([]InternalModel, 0, len(input.RealModels)+len(aliases))
	for _, m := range input.RealModels {
		if !names[modelID(m)] {
			out = append(out, m)
		}
	}
	return append(out, aliases...)
}
