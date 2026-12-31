package codex

import (
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chat/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

const conservativeDefaultContextWindow = 128000

var persistentExperimentalTools = []string{"clock", "send_message_to_user_async", "request_user_input_async"}

var baseline = mustObject(`{
 "slug":"","description":"","truncation_policy":{"mode":"tokens","limit":10000},
 "input_modalities":["text"],"supports_image_detail_original":false,"web_search_tool_type":"text",
 "supports_parallel_tool_calls":true,"supported_reasoning_levels":[],"multi_agent_version":"v2",
 "shell_type":"shell_command","tool_mode":"code_mode_only","supports_search_tool":false,
 "include_skills_usage_instructions":false,"include_plugin_usage_instructions":false,
 "include_apps_usage_instructions":false,"support_verbosity":false,"default_verbosity":null,
 "supported_in_api":true,"supports_reasoning_summary_parameter":false,"supports_reasoning_summaries":false,
 "apply_patch_tool_type":"freeform","default_reasoning_summary":"none","model_messages":{"instructions_template":""},
 "experimental_supported_tools":[],"additional_speed_tiers":[],"service_tiers":[],"priority":0,
 "visibility":"list","availability_nux":null,"upgrade":null,"auto_compact_token_limit":null,"context_window":128000
}`)

func deriveServiceTiers(m catalog.InternalModel, tiers *jsonx.Array, all map[string]*jsonx.Object) *jsonx.Array {
	byID := map[string]*jsonx.Object{}
	for _, v := range tiers.All() {
		tier, ok := v.(*jsonx.Object)
		if !ok {
			continue
		}
		byID[text(tier, "id")] = tier
	}
	seen := make(map[string]bool)
	result := jsonx.NewArray()
	for _, v := range array(object(m, "pricing"), "entries").All() {
		id, ok := object(v.(*jsonx.Object), "selector").String("serviceTier")
		if !ok || seen[id] {
			continue
		}
		seen[id] = true
		tier := byID[id]
		if tier == nil {
			tier = all[id]
		}
		if tier == nil {
			tier = jsonx.NewObject(jsonx.M("id", id), jsonx.M("name", id), jsonx.M("description", ""))
		}
		result.Append(tier)
	}
	return result
}

func supportsCodexAudioRoute(model *jsonx.Object) bool {
	target, _ := openairesponses.TargetPicker.Pick(model)
	switch target {
	case core.OpenAIResponses, core.OpenAIChatCompletions, core.GeminiGenerateContent:
		return true
	}
	return false
}

func inputsAndDetail(m catalog.InternalModel, source CatalogModel, audio bool, sources []ModelSource) (*jsonx.Array, bool) {
	generation := object(m, "generation")
	declared := array(object(generation, "modalities"), "input")
	audio = audio && slices.Contains(declared.Items(), "audio")
	detail := generation.Field("image_detail_original") == true
	direct := !m.Has("aliasedFrom")
	if len(sources) == 0 {
		audio = audio && supportsCodexAudioRoute(m)
	} else if direct {
		detail = true
	}
	for _, s := range sources {
		audio = audio && supportsCodexAudioRoute(jsonx.NewObject(jsonx.M("endpoints", s.Endpoints), jsonx.M("options", s.Options)))
		if direct {
			detail = detail && s.Generation.Field("image_detail_original") == true
			audio = audio && slices.Contains(array(object(s.Generation, "modalities"), "input").Items(), "audio")
		}
	}
	if declared == nil {
		declared = array(source, "input_modalities")
	}
	if declared == nil {
		declared = array(baseline, "input_modalities")
	}
	input := jsonx.NewArray()
	for _, v := range declared.All() {
		if v != "audio" || audio {
			input.Append(v)
		}
	}
	return input, detail
}

func contextWindow(limits *jsonx.Object, source CatalogModel) jsonx.Number {
	window, ok := limits.Number("max_context_window_tokens")
	if prompt, has := limits.Number("max_prompt_tokens"); has && (!ok || prompt.Float64() < window.Float64()) {
		return prompt
	}
	if ok {
		return window
	}
	if window, ok := source.Number("context_window"); ok {
		return window
	}
	return jsonx.Int(conservativeDefaultContextWindow)
}

func addPersistentProfile(entry CatalogModel, profile *jsonx.Object) {
	messages := object(entry, "model_messages").ShallowCopy()
	if instructions, ok := profile.Get("instructions"); ok {
		messages.Set("persistent_instructions", instructions)
	}
	if budget, ok := profile.Get("turnBudget"); ok {
		messages.Set("persistent_turn_budget", jsonx.Clone(budget))
	}
	entry.Set("model_messages", messages)
	tools := jsonx.NewArray()
	for _, v := range array(entry, "experimental_supported_tools").All() {
		if _, ok := v.(string); ok {
			tools.Append(v)
		}
	}
	for _, tool := range persistentExperimentalTools {
		if !slices.Contains(tools.Items(), jsonx.Value(tool)) {
			tools.Append(tool)
		}
	}
	entry.Set("experimental_supported_tools", tools)
}

func SynthesizeCatalogEntry(m catalog.InternalModel, candidate CatalogModel, caps Capabilities, tiers map[string]*jsonx.Object, sources []ModelSource) (CatalogModel, error) {
	minimum, hasMinimum := candidate.String("minimal_client_version")
	compatible := !hasMinimum || caps.ClientVersion != "" && MeetsCodexMinimum(caps.ClientVersion, minimum)
	if !compatible {
		candidate = nil
	}
	source := candidate
	if source == nil {
		source = baseline
	}
	input, detail := inputsAndDetail(m, source, caps.AudioInput, sources)
	window := contextWindow(object(m, "limits"), source)
	services := deriveServiceTiers(m, array(source, "service_tiers"), tiers)
	speeds := jsonx.NewArray()
	for _, v := range services.All() {
		if v.(*jsonx.Object).Field("id") == "priority" {
			speeds.Append("fast")
			break
		}
	}
	id := text(m, "id")
	display, ok := m.String("display_name")
	if !ok {
		display, ok = source.String("display_name")
		if !ok {
			display = id
		}
	}
	search := "text"
	if slices.Contains(input.Items(), "image") {
		search = "text_and_image"
	}
	entry := source.ShallowCopy()
	entry.Delete("base_instructions")
	entry.Set("slug", id)
	entry.Set("display_name", display)
	entry.Set("input_modalities", input)
	entry.Set("supports_image_detail_original", detail)
	entry.Set("web_search_tool_type", search)
	entry.Set("service_tiers", services)
	entry.Set("additional_speed_tiers", speeds)
	entry.Set("context_window", window)
	entry.Set("max_context_window", window)
	profile, err := applyReasoning(entry, m, sources, caps, compatible)
	if err != nil {
		return nil, err
	}
	if candidate == nil {
		entry.Set("model_messages", jsonx.NewObject(jsonx.M("instructions_template", SynthesizedBaseInstructions(id, display))))
	}
	if profile != nil && levelByEffort(array(candidate, "supported_reasoning_levels"), "persistent") == nil {
		addPersistentProfile(entry, profile)
	}
	return entry, nil
}
