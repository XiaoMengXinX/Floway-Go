package codex

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

type longText struct{ digest *jsonx.Object }

func (l longText) Match(got any) string {
	s, ok := got.(string)
	n, _ := l.digest.Number("length")
	if !ok || jsonx.UTF16Len(s) != int(n.Float64()) || !strings.HasPrefix(s, text(l.digest, "head")) || fmt.Sprintf("%x", sha256.Sum256([]byte(s))) != text(l.digest, "sha256") {
		return fmt.Sprintf("long text mismatch: %d code units, sha256 %x", jsonx.UTF16Len(s), sha256.Sum256([]byte(s)))
	}
	return ""
}

func TestVectors(t *testing.T) {
	opts := testvec.Options{Parallel: true, Markers: testvec.Markers{
		"$longText": func(_ *testvec.Decoder, m *jsonx.Object) (any, error) { return longText{object(m, "$longText")}, nil },
	}}
	testvec.RunWith(t, opts, testvec.Handlers{"catalog": catalogVector, "synthesize": synthesizeVector, "assemble": assembleVector})
}

func catalogVector(c *testvec.Case) {
	switch text(c.Raw, "symbol") {
	case "meetsCodexMinimum":
		c.Check(MeetsCodexMinimum(testvec.Arg[string](c, 0), testvec.Arg[string](c, 1)), nil)
	case "supportsBundledPersistent":
		c.Check(SupportsBundledPersistent(testvec.Arg[string](c, 0)), nil)
	case "isCodexUserAgent":
		ua, _ := c.Arg(0).(string)
		c.Check(IsCodexUserAgent(ua), nil)
	case "bundledModelBySlug":
		if text(c.Raw, "name") == "bundledModelBySlug keys" {
			c.Check(BundledModelBySlug.Keys(), nil)
			return
		}
		values := jsonx.NewArray()
		for _, slug := range []string{"GPT-5.5", "gpt-5.5", "unknown"} {
			value, _ := object(BundledModelBySlug, slug).Get("slug")
			values.Append(value)
		}
		c.Check(values, nil)
	case "bundledPersistentProfile":
		c.Check(BundledPersistentProfile, nil)
	case "synthesizedBaseInstructions":
		c.Check(SynthesizedBaseInstructions(testvec.Arg[string](c, 0), testvec.Arg[string](c, 1)), nil)
	default:
		c.Fatal("unknown catalog vector")
	}
}

func quotedTiers(ids ...string) *jsonx.Object {
	entries := jsonx.NewArray(jsonx.NewObject(jsonx.M("rates", jsonx.NewObject())))
	for _, id := range ids {
		entries.Append(jsonx.NewObject(jsonx.M("selector", jsonx.NewObject(jsonx.M("serviceTier", id)))))
	}
	return jsonx.NewObject(jsonx.M("entries", entries))
}

// Synthesis and assembly vectors describe scenarios by name with empty args.
func synthesizeVector(c *testvec.Case) {
	m := mustObject(`{"id":"deepseek-v4-pro","display_name":"DeepSeek V4 Pro","kind":"generation","endpoints":{"openaiResponses":{}},"limits":{"max_context_window_tokens":128000}}`)
	candidate := mustObject(`{"slug":"example","display_name":"Example","priority":1,"visibility":"list",
 "input_modalities":["text","image"],"supports_image_detail_original":true,"web_search_tool_type":"text",
 "supported_reasoning_levels":[{"effort":"medium","description":""}],"default_reasoning_level":"medium",
 "context_window":272000,"max_context_window":272000,"service_tiers":[],"base_instructions":"old",
 "model_messages":{"instructions_template":"BUNDLED PROMPT"},"truncation_policy":{"mode":"tokens","limit":20000}}`)
	var base CatalogModel
	var sources []ModelSource
	var caps Capabilities
	var tiers map[string]*jsonx.Object
	g := jsonx.NewObject()
	m.Set("generation", g)
	modalities := func(parts ...any) { g.Set("modalities", jsonx.NewObject(jsonx.M("input", jsonx.NewArray(parts...)))) }
	efforts := func(preferred string, levels ...any) {
		g.Set("reasoning", jsonx.NewObject(jsonx.M("effort", jsonx.NewObject(jsonx.M("supported", jsonx.NewArray(levels...)), jsonx.M("default", preferred)))))
	}
	native := func() {
		caps.ClientVersion = "0.177.3"
		efforts("low", "low", "disabled")
		sources = []ModelSource{{Endpoints: object(m, "endpoints"), Generation: g}}
	}
	shim := func(option string) {
		caps.ClientVersion = "0.177.3"
		efforts("high", "low", "high")
		sources = []ModelSource{{PersistentEffort: mustObject(option)}}
	}
	audio := func() {
		caps.AudioInput = true
		modalities("text", "audio")
		sources = []ModelSource{{Endpoints: object(m, "endpoints"), Generation: g}}
	}
	switch text(c.Raw, "name") {
	case "miss path text only":
		modalities("text")
	case "miss path name equals id":
		m.Set("display_name", m.Field("id"))
	case "miss path no display_name":
		m.Delete("display_name")
	case "matched bundled entry strips base_instructions", "matched entry no minimal version", "reasoning: inherit from matched entry when no registry and no upstream flag":
		base = candidate
	case "matched entry incompatible by minimal_client_version":
		base = candidate
		base.Set("minimal_client_version", "0.177.0")
		caps.ClientVersion = "0.176.9"
	case "matched entry compatible version":
		base = candidate
		base.Set("minimal_client_version", "0.177.0")
		caps.ClientVersion = "0.177.0"
	case "matched entry compatible without clientVersion":
		base = candidate
		base.Set("minimal_client_version", "0.177.0")
	case "provider input cap used":
		m.Set("limits", mustObject(`{"max_context_window_tokens":1000000,"max_prompt_tokens":936000}`))
	case "matched context window fallback":
		base = candidate
		m.Set("limits", jsonx.NewObject())
	case "snapshot alone cannot grant audio":
		base = candidate
		base.Set("input_modalities", jsonx.NewArray("text", "audio"))
		caps.AudioInput = true
	case "audio on translated route dropped":
		audio()
		m.Set("endpoints", mustObject(`{"openaiChatCompletions":{}}`))
	case "audio granted on direct responses with audio upstream":
		audio()
	case "audio denied when one direct upstream lacks audio":
		audio()
		sources = append(sources, ModelSource{Endpoints: object(m, "endpoints")})
	case "alias ignores direct upstream models for audio":
		audio()
		sources = []ModelSource{{}}
		m.Set("aliasedFrom", mustObject(`{"targets":[]}`))
	case "image detail original from direct upstreams all true":
		modalities("text", "image")
		yes := ModelSource{Generation: mustObject(`{"image_detail_original":true}`)}
		sources = []ModelSource{yes, yes}
	case "image detail original mixed false":
		modalities("text", "image")
		g.Set("image_detail_original", true)
		sources = []ModelSource{{Generation: g}, {}}
	case "image detail original from model without upstreams":
		modalities("text", "image")
		g.Set("image_detail_original", true)
	case "reasoning: registry efforts with can_disable":
		efforts("low", "low", "high")
		object(g, "reasoning").Set("can_disable", true)
	case "reasoning: registry efforts without can_disable":
		efforts("high", "low", "high")
	case "reasoning: no inherit when upstream has explicit supportsDisabledReasoning":
		base = candidate
		sources = []ModelSource{{SupportsDisabledReasoning: new(bool)}}
	case "reasoning: no inherit for alias":
		base = candidate
		m.Set("aliasedFrom", mustObject(`{"targets":[]}`))
	case "ultra: clientVersion undefined uses catalog entry ultra preset":
		efforts("max", "low", "max", "ultra")
	case "ultra: exact catalog capability with legacy client < 0.151.0 maps to max":
		efforts("max", "low", "max")
		caps = Capabilities{ClientVersion: "0.150.0", UltraReasoningLevel: reasoningLevel("ultra")}
	case "ultra: modern client uses last thinking effort", "ultra: multi_agent_reasoning_effort null remapped":
		efforts("max", "low", "max")
		caps = Capabilities{ClientVersion: "0.151.0", UltraReasoningLevel: reasoningLevel("ultra")}
	case "ultra: versioned request without exact capability drops ultra":
		efforts("max", "low", "max", "ultra")
		caps.ClientVersion = "0.151.0"
	case "ultra: default_reasoning_level fallback when unsupported":
		efforts("ultra", "low", "max", "ultra")
		caps.ClientVersion = "0.151.0"
	case "default_reasoning_level none with empty supported kept":
		m.Delete("generation")
	case "persistent native when responses endpoint + disabled + version ok":
		native()
	case "persistent native requires every upstream native":
		native()
		sources = append(sources, ModelSource{})
	case "persistent native denied on legacy client":
		native()
		caps.ClientVersion = "0.150.9"
	case "persistent native denied when alias pins effort":
		native()
		m.Set("aliasedFrom", mustObject(`{"targets":[{"rules":{"reasoning":{"effort":"high"}}}]}`))
	case "persistent shimmed via preset":
		shim(`{"preset":"highest"}`)
	case "persistent shimmed preset off does not count":
		shim(`{"preset":"off"}`)
	case "persistent shimmed value empty does not count":
		shim(`{"value":"  "}`)
	case "persistent shimmed value set":
		shim(`{"value":"high"}`)
	case "persistent shimmed needs every upstream native or shimmed":
		shim(`{"value":"high"}`)
		sources = append(sources, ModelSource{})
	case "persistent native overrides shimmed (no model_messages injection)":
		native()
		sources[0].PersistentEffort = mustObject(`{"preset":"default"}`)
	case "shimmed with matched base lacking persistent keeps base model_messages", "shimmed continues tools list from base":
		shim(`{"preset":"default"}`)
		base = candidate
		base.Set("experimental_supported_tools", jsonx.NewArray("shell", "clock", nil))
	case "service tiers from pricing selector & matched model metadata":
		m.Set("pricing", quotedTiers("priority", "custom", "priority"))
		base = candidate
		base.Set("service_tiers", jsonx.NewArray(mustObject(`{"id":"priority","name":"Fast","description":"1.5x speed, increased usage"}`)))
	case "service tiers from catalog-wide index":
		m.Set("pricing", quotedTiers("priority"))
		base = mustObject(`{"slug":"other","service_tiers":[]}`)
		tiers = map[string]*jsonx.Object{"priority": mustObject(`{"id":"priority","name":"Fast","description":"d"}`)}
	case "service tiers id-as-name fallback":
		m.Set("pricing", quotedTiers("weird"))
	case "priority tier clears additional_speed_tiers? emits fast":
		m.Set("pricing", quotedTiers("priority"))
	case "shimmed skipped model_messages injection when base already native persistent":
		base = candidate
		array(base, "supported_reasoning_levels").Append(reasoningLevel("persistent"))
		efforts("low", "low", "disabled")
		caps.ClientVersion = "0.150.0"
		sources = []ModelSource{{PersistentEffort: mustObject(`{"preset":"default"}`)}}
	default:
		c.Fatal("unknown synthesis case")
	}
	c.Check(SynthesizeCatalogEntry(m, base, caps, tiers, sources))
}
func assembleVector(c *testvec.Case) {
	snapshot := mustObject(`{"models":[
 {"slug":"gpt-5.5","display_name":"GPT-5.5","context_window":272000,"priority":1,"visibility":"list","extra":"keep","service_tiers":[{"id":"priority","name":"Fast","description":"1.5x speed"}]},
 {"slug":"gpt-5.4","display_name":"GPT-5.4","context_window":272000,"priority":2,"visibility":"list","service_tiers":[]},
 {"slug":"parent"},{"slug":"codex-auto-review"}
 ]}`)
	var entries []catalog.AddressableIDEntry
	add := func(id string) catalog.InternalModel {
		m := mustObject(`{"kind":"generation","endpoints":{"openaiChatCompletions":{}},"limits":{"max_context_window_tokens":100000}}`)
		m.Set("id", id)
		entries = append(entries, catalog.AddressableIDEntry{ID: id, Model: m})
		return m
	}
	var approval []string
	switch text(c.Raw, "name") {
	case "leaf-first match: openrouter/gpt-5.5/gpt-5.4 binds gpt-5.4":
		add("openrouter/gpt-5.5/gpt-5.4")
	case "colon variant suffix falls through to leaf prefix":
		add("openrouter/gpt-5.5:nitro")
	case "non-chat and image-only dropped, unlisted dropped":
		add("embedding").Set("endpoints", mustObject(`{"openaiEmbeddings":{}}`))
		add("image").Set("endpoints", mustObject(`{"openaiImagesGenerations":{}}`))
		add("hidden")
		entries[2].Unlisted = true
		add("gpt-5.4")
	case "bundled reuse preserves tier metadata":
		add("openrouter/gpt-5.5:nitro").Set("pricing", quotedTiers("priority"))
	case "unmatched reuses catalog-wide tier metadata":
		add("custom-model").Set("pricing", quotedTiers("priority"))
	case "clears bundled additional_speed_tiers when no priority tier priced":
		array(snapshot, "models").At(0).(CatalogModel).Set("additional_speed_tiers", jsonx.NewArray("fast"))
		add("gpt-5.5")
	case "no display_name":
		add("x").Set("limits", jsonx.NewObject())
	case "audio-only input dropped from catalog":
		add("audio").Set("generation", mustObject(`{"modalities":{"input":["audio"],"output":["text"]}}`))
	case "auto_review default null":
		add("parent")
	case "auto_review rule applies to all models", "auto_review rule with unlisted approval model":
		add("parent")
		add("codex-auto-review").Set("limits", jsonx.NewObject())
		entries[1].Unlisted = strings.Contains(text(c.Raw, "name"), "unlisted")
		approval = []string{"codex-auto-review"}
	default:
		c.Fatal("unknown assembly case")
	}
	c.Check(AssembleCodexCatalog(c.Context(), snapshot, entries, Capabilities{}, approval))
}
