package geminigeneratecontent

import (
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	chat "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func fields(kv ...any) *j.Object {
	o := j.NewObject()
	for i := 0; i < len(kv); i += 2 {
		o.Set(kv[i].(string), kv[i+1])
	}
	return o
}
func check(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func literal(_ *testvec.Decoder, o *j.Object) (any, error) { return o, nil }

var vectorOptions = testvec.Options{Markers: testvec.Markers{"$x": literal, "$body": literal, "$err": literal, "$error": literal}}

func usageVector(c *testvec.Case, id *j.Object) (any, error) {
	acc, err := UsageOptions.CreateStreamAccumulator(common.MeteringStreamUsageContext{Identity: contracts.MeteredModelIdentity{Model: str(id, "model"), Upstream: str(id, "upstream")}})
	if err != nil {
		return nil, err
	}
	for _, event := range c.Arg(1).(*j.Array).All() {
		if err := acc.Observe(event); err != nil {
			return nil, err
		}
	}
	s := as(c.Arg(2))
	entries, err := acc.Finish(common.StreamUsageCompletionStatus{CompletedNormally: s.Field("completedNormally") == true, Panicked: s.Field("panicked") == true, Aborted: s.Field("aborted") == true})
	out := j.NewArray()
	for _, entry := range entries {
		identity := fields("model", entry.Identity.Model, "upstream", entry.Identity.Upstream, "pricing", nil)
		out.Append(fields("identity", identity, "quantities", entry.Quantities, "serviceTier", entry.ServiceTier))
	}
	return out, err
}

var serverSecret = strings.Repeat("ab", 32)

func replaceInputs(c *testvec.Case, codec *chat.AffinityCodec, raw *j.Object) map[string]string {
	tokens := map[string]string{}
	for name, value := range field(raw, "affinity").All() {
		v := as(value)
		identity := chat.AffinityIdentity{AffinityTarget: chat.AffinityTarget{UpstreamID: str(v, "upstreamId"), ModelID: str(v, "modelId"), Rules: field(v, "rules")}, Compatibility: field(v, "compatibility")}
		var original *string
		if s, ok := v.String("value"); ok {
			original = &s
		}
		carrier, err := codec.Wrap(original, identity, str(v, "domain"), chat.AffinityWrapOptions{SyntheticItem: v.Field("syntheticItem") == true})
		check(c, err)
		tokens["{{"+name+"}}"] = carrier
	}
	if sides := field(raw, "sidecars"); sides != nil {
		f, err := chat.NewSidecarCodecFactory(serverSecret)
		check(c, err)
		for name, v := range sides.All() {
			o := as(v)
			encoded, err := f.CodecFor(chat.SidecarDomain(num(o, "domain"))).Encode(o.Field("payload"))
			check(c, err)
			tokens["{{"+name+"}}"] = encoded
		}
	}
	if len(tokens) > 0 {
		mapStrings(raw, func(s string) string {
			for key, value := range tokens {
				s = strings.ReplaceAll(s, key, value)
			}
			return s
		})
	}
	return tokens
}

func mapStrings(v any, replace func(string) string) any {
	switch x := v.(type) {
	case *j.Object:
		for k, val := range x.All() {
			x.Define(k, mapStrings(val, replace))
		}
	case *j.Array:
		for i, val := range x.All() {
			x.Set(i, mapStrings(val, replace))
		}
	case string:
		return replace(x)
	}
	return v
}

func model(raw *j.Object) *j.Object {
	m := fields("upstreamModelId", "wire-"+str(raw, "id"), "kind", "generation", "limits", j.NewObject(), "opaqueBlobCompatibilityScope", fields("bindToUpstream", true))
	m.Assign(raw)
	opts := fields("emptyToolsToolChoiceNone", false, "stripPromptCacheKey", false, "instructionRole", "preserve", "inlineSystem", "keep", "usageCachedTokensAccounting", "auto", "vendorDialect", "standard",
		"anthropicMessagesStripBillingAttribution", false, "anthropicMessagesWebSearch", "native", "geminiGenerateContentWebSearch", "native", "geminiGenerateContentUrlContext", "native", "openaiChatCompletionsCustomTools", "native",
		"openaiResponsesNullUnresolvedFunctionCallNamespace", false, "openaiResponsesPersistentEffort", fields("preset", "off"), "openaiResponsesStore", "preserve")
	opts.Assign(field(raw, "options"))
	m.Set("options", opts)
	return m
}

func affinityVector(c *testvec.Case) {
	codec, err := chat.NewAffinityCodec(serverSecret)
	check(c, err)
	raw := as(c.Decode(with(c.Raw, "result", j.Undefined)))
	replaceInputs(c, codec, raw)
	payload := field(raw, "payload")
	unwrapped, err := unwrapAffinity(payload, codec)
	if err != nil {
		c.Check(testvec.AnyOrder(fields("error", errorValue(err))), nil)
		return
	}
	var candidates []catalog.ModelCandidate
	for _, v := range arr(raw, "candidates").All() {
		o := as(v)
		m := model(fields("id", str(o, "modelId")))
		if scope, ok := o.Object("scope"); ok {
			m.Set("opaqueBlobCompatibilityScope", scope)
		}
		candidates = append(candidates, catalog.ModelCandidate{Upstream: &shared.UpstreamSnapshot{ID: str(o, "upstreamId")}, Model: m, Rules: field(o, "rules")})
	}
	evaluations, projected, indices := j.NewArray(), j.NewArray(), j.NewArray()
	for i, candidate := range candidates {
		rank, err := unwrapped.Analysis.EvaluateCandidate(&candidates[i])
		check(c, err)
		evaluations.Append(fields("kind", rank.Kind, "degrades", rank.Degrades, "preferred", *rank.Preferred))
		result, err := projectIngress(unwrapped.Payload, chat.TargetCompatibilityIdentity(candidate.Upstream, candidate.Model))
		check(c, err)
		if result == unwrapped.Payload {
			result = fields("same", true)
		}
		projected.Append(result)
	}
	selected, message, err := chat.SelectAffinityCandidates(candidates, unwrapped.Analysis)
	check(c, err)
	if message != "" || len(unwrapped.Analysis.RequiredTargets) != 0 {
		c.Fatal("unexpected routing constraint", message)
	}
	for _, v := range selected {
		for i, candidate := range candidates {
			if candidate.Model == v.Model {
				indices.Append(j.Int(int64(i)))
			}
		}
	}
	c.Check(testvec.AnyOrder(fields("samePayload", payload == unwrapped.Payload, "requiredTargets", j.NewArray(), "evaluations", evaluations, "selected", indices, "projected", projected)), nil)
}
