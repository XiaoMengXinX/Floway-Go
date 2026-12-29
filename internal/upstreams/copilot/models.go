package copilot

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

var decisionProtocols = map[string]string{"/systemone": "typesafe-systemone", "/v1/systemone": "typesafe-systemone", "/decisions": "openai-decisions", "/v1/decisions": "openai-decisions"}

func pathEndpoint(path string) core.ProtocolOp {
	if decisionProtocols[path] != "" {
		return core.Decision
	}
	switch path {
	case "/v1/chat/completions", "/chat/completions":
		return core.OpenAIChatCompletions
	case "/v1/responses", "/responses":
		return core.OpenAIResponses
	case "/v1/messages", "/messages":
		return core.AnthropicMessages
	case "/v1/embeddings", "/embeddings":
		return core.OpenAIEmbeddings
	case "/v1/images/generations", "/images/generations":
		return core.OpenAIImagesGenerations
	case "/v1/images/edits", "/images/edits":
		return core.OpenAIImagesEdits
	}
	return ""
}

func rawSupportsEndpoint(m *j.Object, op core.ProtocolOp) (bool, error) {
	if v := m.Field("supported_endpoints"); v != nil && v != j.Undefined {
		if _, ok := v.(*j.Array); !ok {
			return false, j.TypeErrorf("(model.supported_endpoints ?? []).some is not a function")
		}
	}
	for _, v := range array(m, "supported_endpoints").All() {
		if path, ok := v.(string); ok && pathEndpoint(path) == op {
			return true, nil
		}
	}
	kind := text(child(m, "capabilities"), "type")
	switch op {
	case core.AnthropicMessages:
		return strings.HasPrefix(text(m, "id"), "claude-"), nil
	case core.OpenAIChatCompletions:
		return !m.Has("supported_endpoints") && kind == "chat", nil
	case core.OpenAIEmbeddings:
		return !m.Has("supported_endpoints") && kind == "embeddings", nil
	case core.Decision:
		return kind == "decisions", nil
	}
	return false, nil
}

func RawModelsForEndpoint(m *j.Object, op core.ProtocolOp) (*j.Array, error) {
	a := j.NewArray()
	for _, v := range array(child(m, "upstreamData"), "rawModels").All() {
		ok, err := rawSupportsEndpoint(obj(v), op)
		if err != nil {
			return nil, err
		}
		if ok {
			a.Append(v)
		}
	}
	return a, nil
}

func missingEndpoint(m *j.Object, op core.ProtocolOp) error {
	return fmt.Errorf("Copilot upstream exposed %s for %s, but no raw variant supports that endpoint", op, text(m, "id"))
}

func RawModelFor(m *j.Object, op core.ProtocolOp, h SelectionHints) (*j.Object, error) {
	models, err := RawModelsForEndpoint(m, op)
	if err != nil {
		return nil, err
	}
	if models.Len() == 0 {
		return nil, missingEndpoint(m, op)
	}
	raw, err := ResolveRawModel(models, text(m, "upstreamModelId"), h)
	if err != nil {
		return nil, err
	}
	if raw == nil {
		raw = obj(models.At(0))
	}
	return raw, nil
}

func modelEndpoints(group []*j.Object) (*j.Object, error) {
	out := j.NewObject()
	add := func(op core.ProtocolOp) error {
		for _, m := range group {
			ok, err := rawSupportsEndpoint(m, op)
			if err != nil {
				return err
			}
			if ok {
				out.Set(string(op), j.NewObject())
				return nil
			}
		}
		return nil
	}
	for _, op := range []core.ProtocolOp{core.OpenAIResponses, core.AnthropicMessages, core.OpenAIChatCompletions, core.OpenAIEmbeddings} {
		if err := add(op); err != nil {
			return nil, err
		}
		if out.Len() > 0 {
			return out, nil
		}
	}
	for _, op := range []core.ProtocolOp{core.OpenAIImagesGenerations, core.OpenAIImagesEdits} {
		if err := add(op); err != nil {
			return nil, err
		}
	}
	if out.Len() == 0 {
		return out, add(core.Decision)
	}
	return out, nil
}

func decisionTarget(group []*j.Object) (*j.Object, error) {
	paths := j.NewArray()
	var protocols []string
	for _, m := range group {
		for _, path := range array(m, "supported_endpoints").All() {
			paths.Append(path)
			name, _ := path.(string)
			if protocol := decisionProtocols[name]; protocol != "" && !slices.Contains(protocols, protocol) {
				protocols = append(protocols, protocol)
			}
		}
	}
	if len(protocols) == 1 {
		return j.NewObject(j.M("protocol", protocols[0])), nil
	}
	reason := "no decision path"
	if len(protocols) > 1 {
		reason = "multiple decision dialects (" + strings.Join(protocols, ", ") + ")"
	}
	return nil, fmt.Errorf("Copilot decision model advertises %s in supported_endpoints %s", reason, common.JSONText(paths))
}

const audioInputModel = "gpt-6.3-astra"

func GenerationFromRaw(m *j.Object) *j.Object {
	supports := modelSupports(m)
	out := j.NewObject()
	input := j.NewArray("text")
	if supports.Field("vision") == true {
		input.Append("image")
	}
	if text(m, "id") == audioInputModel {
		input.Append("audio")
	}
	if input.Len() > 1 {
		out.Set("modalities", j.NewObject(j.M("input", input), j.M("output", j.NewArray("text"))))
	}
	reason := j.NewObject()
	efforts := j.NewArray()
	disable := false
	for _, v := range array(supports, "reasoning_effort").All() {
		if v == "none" {
			disable = true
		} else {
			efforts.Append(v)
		}
	}
	if efforts.Len() > 0 {
		def := efforts.At(0)
		if slices.Contains(efforts.Items(), any("medium")) {
			def = "medium"
		}
		reason.Set("effort", j.NewObject(j.M("supported", efforts), j.M("default", def)))
	}
	budget := j.NewObject(j.M("min", supports.Field("min_thinking_budget")), j.M("max", supports.Field("max_thinking_budget")))
	if budget.Len() > 0 {
		reason.Set("budget_tokens", budget)
		disable = true
	}
	if supports.Field("adaptive_thinking") == true {
		reason.Set("adaptive", true)
		disable = true
	}
	if reason.Len() > 0 {
		if disable {
			reason.Set("can_disable", true)
		}
		out.Set("reasoning", reason)
	}
	if out.Len() == 0 {
		return nil
	}
	return out
}

func generationForModel(m, endpoints *j.Object) *j.Object {
	g := GenerationFromRaw(m)
	if s.HasImageEndpoint(endpoints) && !s.HasTextGenerationEndpoint(endpoints) {
		if g == nil {
			g = j.NewObject()
		}
		g.Set("modalities", j.NewObject(j.M("input", j.NewArray("text", "image")), j.M("output", j.NewArray("image"))))
	}
	return g
}

var openAIModelID = regexp.MustCompile("^(?:gpt-|o[134](?:-|$)|codex-)")

func rawToModel(raw *j.Object, group []*j.Object, overrides s.Options) (s.Model, error) {
	id := text(raw, "id")
	limits := j.NewObject()
	for _, k := range []string{"max_output_tokens", "max_context_window_tokens", "max_prompt_tokens"} {
		limits.Set(k, modelLimits(raw).Field(k))
	}
	scope := j.NewObject(j.M("bindToUpstream", true))
	if owner := raw.Field("owned_by"); owner != nil && owner != j.Undefined {
		if _, ok := owner.(string); !ok {
			return nil, j.TypeErrorf("mergedModel.owned_by?.toLowerCase is not a function")
		}
	}
	if strings.EqualFold(text(raw, "owned_by"), "openai") || openAIModelID.MatchString(id) {
		scope.Set("key", "openai")
	}
	endpoints, err := modelEndpoints(group)
	if err != nil {
		return nil, err
	}
	kind := string(s.KindForEndpoints(endpoints))
	models := j.NewArray()
	for _, m := range group {
		models.Append(m)
	}
	out := j.NewObject(j.M("id", id), j.M("upstreamModelId", id), j.M("limits", limits), j.M("opaqueBlobCompatibilityScope", scope), j.M("owned_by", raw.Field("owned_by")), j.M("created", raw.Field("created")), j.M("display_name", raw.Field("display_name")), j.M("kind", kind), j.M("endpoints", endpoints), j.M("upstreamData", j.NewObject(j.M("rawModels", models))))
	if kind == "generation" {
		if g := generationForModel(raw, endpoints); g != nil {
			out.Set("generation", g)
		}
	}
	if endpoints.Has("decision") {
		target, err := decisionTarget(group)
		if err != nil {
			return nil, err
		}
		out.Set("decisionTarget", target)
	}
	if price := PricingForPublicModelID(id); price != nil {
		out.Set("pricing", price)
	}
	options := DefaultOptionsForModel(id)
	out.Set("options", s.ResolveEffectiveOptions(DefaultOptions, overrides, options))
	if options.Len() > 0 {
		out.Set("optionOverrides", options)
	}
	return out, nil
}

func finalizeModels(raw *j.Array, overrides s.Options) ([]s.Model, error) {
	idx := NewVariantIndex(raw)
	models := make([]s.Model, 0, len(idx.IDs))
	merged, err := MergeVariants(idx)
	if err != nil {
		return nil, err
	}
	for _, m := range merged {
		id := text(m, "id")
		group := idx.Families[id]
		if len(group) == 0 {
			var ids []string
			for _, v := range raw.All() {
				ids = append(ids, text(obj(v), "id"))
			}
			if len(ids) == 0 {
				ids = []string{"none"}
			}
			return nil, fmt.Errorf("Copilot model projection invariant violated: merged model '%s' has no raw variant group (raw model ids: %s)", id, strings.Join(ids, ", "))
		}
		model, err := rawToModel(m, group, overrides)
		if err != nil {
			return nil, err
		}
		models = append(models, model)
	}
	return models, nil
}
