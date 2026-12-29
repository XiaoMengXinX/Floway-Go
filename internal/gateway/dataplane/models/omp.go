package models

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

var ompEfforts = []string{"minimal", "low", "medium", "high", "xhigh", "max"}
var budgetPresets = []float64{1024, 4096, 8192, 16384, 32768, 32768}

const outputBudgetBuffer = 4000

func IsOmpUserAgent(ua string) bool { return strings.HasPrefix(ua, "omp/") }

func effortSlots(declared *jsonx.Object) (*jsonx.Object, error) {
	var wire []string
	for _, v := range array(declared, "supported").All() {
		effort := v.(string)
		if !slices.Contains(wire, effort) {
			wire = append(wire, effort)
		}
	}
	if len(wire) > len(ompEfforts) {
		return nil, errors.New("OMP supports at most six selectable reasoning efforts.")
	}
	slots := jsonx.NewObject()
	for _, slot := range ompEfforts {
		if slices.Contains(wire, slot) {
			slots.Set(slot, slot)
		}
	}
	// Preserve named levels before assigning a custom default to medium.
	preferred := text(declared, "default")
	if slices.Contains(wire, preferred) && !slots.Has(preferred) && !slots.Has("medium") {
		slots.Set("medium", preferred)
	}
	for _, effort := range wire {
		if slices.Contains(ompEfforts, effort) || slots.Field("medium") == effort {
			continue
		}
		for _, slot := range ompEfforts {
			if !slots.Has(slot) {
				slots.Set(slot, effort)
				break
			}
		}
	}
	return slots, nil
}

func thinkingFor(r *jsonx.Object) (*jsonx.Object, error) {
	adaptive := r.Field("adaptive") == true
	budget := r.Has("budget_tokens")
	declared := object(r, "effort")
	efforts := jsonx.NewArray()
	var defaultLevel jsonx.Value = jsonx.Undefined
	remapped := jsonx.NewObject()
	if declared != nil {
		slots, err := effortSlots(declared)
		if err != nil {
			return nil, err
		}
		for _, slot := range ompEfforts {
			if wire, ok := slots.Get(slot); ok {
				efforts.Append(slot)
				if wire == declared.Field("default") {
					defaultLevel = slot
				}
			}
		}
		for slot, wire := range slots.All() {
			if wire != slot {
				remapped.Set(slot, wire)
			}
		}
	} else if adaptive {
		efforts.Append("high")
	} else if budget {
		for _, slot := range ompEfforts {
			efforts.Append(slot)
		}
	}
	if efforts.Len() == 0 {
		return nil, nil
	}
	mode := "effort"
	switch {
	case adaptive:
		mode = "anthropic-adaptive"
	case budget && declared == nil:
		mode = "budget"
	case budget:
		mode = "anthropic-budget-effort"
	}
	out := jsonx.NewObject(jsonx.M("mode", mode), jsonx.M("efforts", efforts))
	out.Set("defaultLevel", defaultLevel)
	if remapped.Len() > 0 {
		out.Set("effortMap", remapped)
	}
	out.Set("requiresEffort", r.Field("can_disable") != true)
	return out, nil
}

func ompKindFor(model contracts.PublicModel) string {
	switch model.Field("kind") {
	case "embedding":
		return "embedding"
	case "generation":
		if shared.SupportsTextChat(model) {
			return "chat"
		}
		endpoints := object(model, "endpoints")
		if shared.SupportsImageOutput(model) && (shared.HasImageEndpoint(endpoints) || endpoints.Has("geminiGenerateContent")) {
			return "image"
		}
	}
	return ""
}

func ToOmpModel(model contracts.PublicModel, provider string) (*jsonx.Object, error) {
	kind := ompKindFor(model)
	if kind == "" {
		return nil, nil
	}
	g := object(model, "generation")
	input := modelInput(g)
	if input.Len() == 0 {
		return nil, nil
	}
	var reasoning *jsonx.Object
	var api string
	switch kind {
	case "chat":
		api = "floway:" + provider
		reasoning = object(g, "reasoning")
	case "embedding":
		api = "openai-embeddings"
	case "image":
		api = "openai-images"
	}
	thinking, err := thinkingFor(reasoning)
	id := text(model, "id")
	if err != nil {
		return nil, jsonx.WithCause(fmt.Errorf("Cannot adapt OMP model %s: %s", jsonx.Quote(id), err), err)
	}
	cost, err := baseCost(model)
	if err != nil {
		return nil, err
	}
	out := jsonx.NewObject(jsonx.M("id", id), jsonx.M("name", model.Field("display_name")),
		jsonx.M("kind", kind), jsonx.M("api", api), jsonx.M("reasoning", thinking != nil))
	if thinking != nil {
		out.Set("thinking", thinking)
	}
	limits := object(model, "limits")
	out.Set("input", input)
	out.Set("contextWindow", jsonx.Float(number(limits, "max_context_window_tokens", piDefaultContextWindow)))
	out.Set("maxTokens", jsonx.Float(number(limits, "max_output_tokens", piDefaultMaxTokens)))
	out.Set("cost", cost)
	compat := jsonx.NewObject(jsonx.M("supportsReasoningEffort", reasoning.Has("effort")),
		jsonx.M("supportsDeveloperRole", true), jsonx.M("supportsStore", false))
	compat.Set("supportsImageDetailOriginal", g.Field("image_detail_original"))
	compat.Set("reasoningEffortMap", thinking.Field("effortMap"))
	out.Set("compat", compat)
	return out, nil
}

func ToOmpCatalog(response *jsonx.Object, gatewayURL, provider string) (*jsonx.Object, error) {
	models := jsonx.NewArray()
	apis, options, removals := jsonx.NewObject(), jsonx.NewObject(), jsonx.NewObject()
	for _, v := range array(response, "data").All() {
		m := v.(contracts.PublicModel)
		projected, err := ToOmpModel(m, provider)
		if err != nil {
			return nil, err
		}
		if projected == nil {
			continue
		}
		models.Append(projected)
		if projected.Field("kind") != "chat" {
			continue
		}
		id := text(m, "id")
		reasoning := object(object(m, "generation"), "reasoning")
		remove := jsonx.NewArray()
		if reasoning.Field("adaptive") == true && !reasoning.Has("effort") {
			remove.Append(jsonx.NewArray("output_config", "effort"))
		}
		removals.Set(id, remove)
		api := wireAPI(reasoning)
		apis.Set(id, api)
		base := gatewayURL
		if api == "openai-responses" {
			base += "/v1"
		}
		projected.Set("baseUrl", base)
		opts := jsonx.NewObject()
		if budget := object(reasoning, "budget_tokens"); budget != nil {
			available := number(projected, "maxTokens", 0) - outputBudgetBuffer
			ceiling := min(number(budget, "max", available), available)
			floor := number(budget, "min", 0)
			if ceiling < 1024 || floor > ceiling {
				return nil, fmt.Errorf("Cannot adapt OMP model %s: reasoning budget does not fit its output limit.", jsonx.Quote(id))
			}
			budgets := jsonx.NewObject()
			for i, level := range ompEfforts {
				budgets.Set(level, jsonx.Float(min(ceiling, max(floor, budgetPresets[i]))))
			}
			opts.Set("thinkingBudgets", budgets)
		}
		options.Set(id, opts)
	}
	return jsonx.NewObject(jsonx.M("api", "floway:"+provider), jsonx.M("models", models),
		jsonx.M("wireApis", apis), jsonx.M("streamOptions", options), jsonx.M("payloadRemovals", removals)), nil
}
