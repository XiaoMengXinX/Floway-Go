package openaichatcompletions

import (
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	chat "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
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

var vectorOptions = testvec.Options{Markers: testvec.Markers{"$r": literal, "$body": literal, "$err": literal, "$error": literal}}

func functionVector(c *testvec.Case) {
	symbol := text(c.Raw, "symbol")
	if c.Raw.Has("affinity") {
		affinityVector(c)
		return
	}
	a, b := object(c.Arg(0)), object(c.Arg(1))
	var got any
	var err error
	switch symbol {
	case "openaiChatCompletionsInputError":
		var param *string
		if s, ok := a.String("param"); ok {
			param = &s
		}
		got = InputError(text(a, "message"), param)
	case "openaiChatCompletionsMissingModelError":
		got = MissingModelError(c.Arg(0).(string))
	case "openaiChatCompletionsUnsupportedModelError":
		got = UnsupportedModelError(c.Arg(0).(string))
	case "openaiChatCompletionsRoutingUnavailableError":
		got = RoutingUnavailableError(c.Arg(0).(string))
	case "shapeOpenAIChatCompletionsRequestPayload":
		got = ShapeRequestPayload(a, b)
	case "applyOpenAIChatRoleCompatibility":
		got, err = ApplyRoleCompatibility(a, b)
	case "normalizeVendorDeepSeekOutbound":
		got, err = NormalizeVendorDeepSeekOutbound(a)
	case "normalizeVendorQwenOutbound":
		got = NormalizeVendorQwenOutbound(a)
	case "normalizeVendorMistralOutbound":
		got, err = NormalizeVendorMistralOutbound(a)
	case "rewriteDeepSeekInboundDeltas":
		got, err = RewriteDeepSeekInboundDeltas(a)
	case "isZeroTotalOpenAIChatUsage":
		got = IsZeroTotalUsage(a)
	case "normalizeOpenAIChatUsageObject":
		got, err = NormalizeUsageObject(a, b.Field("declaredExclusive") == true, text(b, "identity"), text(b, "reasoningAccounting"))
	case "openaiChatCompletionsUsageOptions.createStreamAccumulator":
		got, err = usageVector(c, a)
	default:
		c.Fatalf("unknown symbol %s", symbol)
	}
	if strings.HasSuffix(symbol, "Error") {
		coretest.Check(c, got, err)
		return
	}
	if result, ok := got.(*j.Object); ok && err == nil && (result == a) != (c.Raw.Field("same") == true) {
		c.Errorf("same=%v", result == a)
	}
	c.Check(got, err)
}

func usageVector(c *testvec.Case, id *j.Object) (any, error) {
	acc, err := UsageOptions.CreateStreamAccumulator(common.MeteringStreamUsageContext{Identity: contracts.MeteredModelIdentity{Model: text(id, "model"), Upstream: text(id, "upstream")}})
	if err != nil {
		return nil, err
	}
	for _, event := range c.Arg(1).(*j.Array).All() {
		if err := acc.Observe(event); err != nil {
			return nil, err
		}
	}
	s := object(c.Arg(2))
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
	for name, value := range child(raw, "affinity").All() {
		v := object(value)
		identity := chat.AffinityIdentity{AffinityTarget: chat.AffinityTarget{UpstreamID: text(v, "upstreamId"), ModelID: text(v, "modelId"), Rules: child(v, "rules")}, Compatibility: child(v, "compatibility")}
		var original *string
		if s, ok := v.String("value"); ok {
			original = &s
		}
		carrier, err := codec.Wrap(original, identity, text(v, "domain"), chat.AffinityWrapOptions{SyntheticItem: v.Field("syntheticItem") == true})
		check(c, err)
		tokens["{{"+name+"}}"] = carrier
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
	m := fields("upstreamModelId", "wire-"+text(raw, "id"), "kind", "generation", "limits", j.NewObject(), "opaqueBlobCompatibilityScope", fields("bindToUpstream", true))
	m.Assign(raw)
	opts := fields("emptyToolsToolChoiceNone", false, "stripPromptCacheKey", false, "instructionRole", "preserve", "inlineSystem", "keep", "usageCachedTokensAccounting", "auto", "vendorDialect", "standard",
		"anthropicMessagesStripBillingAttribution", false, "anthropicMessagesWebSearch", "native", "geminiGenerateContentWebSearch", "native", "geminiGenerateContentUrlContext", "native", "openaiChatCompletionsCustomTools", "native",
		"openaiResponsesNullUnresolvedFunctionCallNamespace", false, "openaiResponsesPersistentEffort", fields("preset", "off"), "openaiResponsesStore", "preserve")
	opts.Assign(child(raw, "options"))
	m.Set("options", opts)
	return m
}

func affinityVector(c *testvec.Case) {
	codec, err := chat.NewAffinityCodec(serverSecret)
	check(c, err)
	raw := object(c.Decode(c.Raw))
	replaceInputs(c, codec, raw)
	payload := child(raw, "payload")
	unwrapped, err := UnwrapAffinity(payload, codec)
	check(c, err)
	var candidates []catalog.ModelCandidate
	for _, v := range array(raw, "candidates").All() {
		o := object(v)
		m := model(fields("id", text(o, "modelId")))
		if scope, ok := o.Object("scope"); ok {
			m.Set("opaqueBlobCompatibilityScope", scope)
		}
		candidates = append(candidates, catalog.ModelCandidate{Upstream: &shared.UpstreamSnapshot{ID: text(o, "upstreamId")}, Model: m, Rules: child(o, "rules")})
	}
	evaluations, projected, indices := j.NewArray(), j.NewArray(), j.NewArray()
	for i, candidate := range candidates {
		rank, err := unwrapped.Analysis.EvaluateCandidate(&candidates[i])
		check(c, err)
		evaluations.Append(fields("kind", rank.Kind, "degrades", rank.Degrades, "preferred", *rank.Preferred))
		result, err := ProjectAffinityIngress(unwrapped.Payload, chat.TargetCompatibilityIdentity(candidate.Upstream, candidate.Model))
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
	c.Check(fields("samePayload", payload == unwrapped.Payload, "requiredTargets", j.NewArray(), "evaluations", evaluations, "selected", indices, "projected", projected), nil)
}
