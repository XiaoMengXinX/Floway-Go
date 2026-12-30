package copilot

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	tv "github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/decision"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	ct "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
	v "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/vendortest"
)

func TestVectors(t *testing.T) {
	h := tv.Handlers{}
	for _, name := range []string{
		"normalizeGitHubHost", "githubWebOrigin", "githubApiOrigin",
		"parseCopilotUpstreamConfig", "parseCopilotConfigFromSnapshot", "assertCopilotUpstreamState",
		"readCopilotUpstreamState", "emptyCopilotUpstreamState", "parseCopilotQuotaHeaders",
		"projectCopilotSeat", "projectCopilotUsageResponse", "constants",
		"stripClaudeDateSuffix", "copilotRawModelId", "copilotPublicModelId",
		"defaultOptionsForCopilotModel", "pricingForCopilotPublicModelId", "mergeKnownModels",
		"emptyKnownModels", "projectKnownModels", "generationFromCopilotRaw",
		"copilotVariantIndex", "mergeCopilotVariants", "resolveCopilotRawModel",
		"copilotModelSupportsFastVariant", "rawModelsForEndpoint", "rawModelFor",
		"classifyAnthropicCompact", "deriveAnthropicInitiator", "anthropicMessagesHaveImage",
		"deriveAnthropicCountTokensWireHeaders", "deriveAnthropicMessagesWireHeaders", "deriveOpenAIChatCompletionsWireHeaders",
		"deriveOpenAIResponsesWireHeaders", "normalizeCopilotAnthropicBeta", "applyAnthropicClaudeCodeIdentityHeaders",
		"deriveSessionInteractionId", "parseUserIdMetadata", "promoteAnthropicThinkingDisplay",
		"resolveAnthropicMessagesDownstreamThinkingDisplay", "omitThinkingTextFromEvent", "stripKnownSpeed",
		"applyTopLevelCacheControl", "stripCacheControlExtensions", "stripEagerInputStreaming",
		"rewriteAnthropicContextWindowError", "checkWhitespaceOverflow", "splitGeminiToolCallContent",
		"attachCacheControlMarkers", "stripImageGenerationFromPayload", "stripServiceTier",
		"compactionResponse", "wrapCopilotItemId", "unwrapCopilotItemId",
		"restoreInputItemIds", "normalizeStreamEvent", "normalizeCompactionStreamEvent",
		"targetSizeForOpenAIResponsesChat", "claudeImageCaps", "compressAnthropicInlineImages",
		"compressChatCompletionsInlineImages", "compressResponsesPayload",
	} {
		h[name] = checkValue
	}
	h["assertCopilotUpstreamRecord"] = v.AssertRecord(AssertUpstreamRecord)
	for _, name := range []string{
		"startGitHubDeviceFlow", "pollGitHubDeviceFlow", "fetchGitHubUser",
		"fetchCopilotUsage", "exchangeCopilotToken", "acquireCopilotToken",
		"putCopilotSeat", "putCopilotQuota", "getCopilotModels",
		"fetchCopilotModels", "runCopilotScheduledTask",
	} {
		h[name] = checkCall
	}
	for _, name := range []string{
		"authentication", "quota", "openaiChatCompletions",
		"openaiResponses", "openaiImagesEdits", "openaiImagesGenerations",
		"openaiEmbeddings", "anthropicMessages", "anthropicMessagesCountTokens",
		"decision",
	} {
		opts := ct.Options{Pipelines: Pipelines, ImageProcessor: &processor{}, Setup: func(t *testing.T) func() { ClearInProcessTokenCache(); return ClearInProcessTokenCache }}
		if name == "decision" {
			opts.DecodePayload = func(_ string, o *j.Object) (any, error) {
				_, req, err := decision.ParseRequest(decision.Protocol(text(o, "sourceProtocol")), o.Field("raw"))
				return req, err
			}
		}
		h["scenario-"+name] = ct.Scenario(opts)
	}
	tv.RunWith(t, tv.Options{Markers: ct.Markers}, h)
}

func hints(o *j.Object) SelectionHints {
	return SelectionHints{o.Field("context1m") == true, o.Field("fast") == true, text(o, "reasoningEffort")}
}

func variantIndex(models, ids *j.Array) *j.Object {
	idx := NewVariantIndex(models)
	m := &tv.Map{}
	for _, id := range idx.IDs {
		list := j.NewArray()
		for _, raw := range idx.Families[id] {
			list.Append(raw.Field("id"))
		}
		m.Entries = append(m.Entries, [2]any{id, list})
	}
	pub, suffix := j.NewArray(), j.NewArray()
	for _, v := range ids.All() {
		id := v.(string)
		pub.Append(j.NewArray(id, idx.PublicIDOf(id)))
		var s any = idx.SuffixOf(id)
		if s == "" {
			s = j.Undefined
		}
		suffix.Append(j.NewArray(id, s))
	}
	return j.NewObject(j.M("families", m), j.M("publicIdOf", pub), j.M("suffixOf", suffix))
}

func checkValue(c *tv.Case) {
	symbol := text(c.Raw, "symbol")
	x := c.Arg(0)
	o := obj(x)
	a, _ := x.(*j.Array)
	s, _ := x.(string)
	b, _ := c.Arg(1).(string)
	now := time.UnixMilli(1785613354000)
	switch symbol {
	case "normalizeGitHubHost":
		c.Check(NormalizeGitHubHost(s))
	case "githubWebOrigin":
		c.Check(GitHubWebOrigin(s))
	case "githubApiOrigin":
		c.Check(GitHubAPIOrigin(s))
	case "parseCopilotUpstreamConfig":
		c.Check(ParseUpstreamConfig(x, func(k, w string) error { return fmt.Errorf("%s|%s", k, w) }))
	case "parseCopilotConfigFromSnapshot":
		c.Check(ParseConfigFromSnapshot(v.Snapshot(o)))
	case "assertCopilotUpstreamState":
		c.Check(true, AssertUpstreamState(x))
	case "readCopilotUpstreamState":
		c.Check(ReadUpstreamState(x))
	case "emptyCopilotUpstreamState":
		c.Check(EmptyUpstreamState(), nil)
	case "parseCopilotQuotaHeaders":
		c.Check(ParseQuotaHeaders(ct.Headers(a), now))
	case "projectCopilotSeat":
		c.Check(ProjectSeat(x, now))
	case "projectCopilotUsageResponse":
		c.Check(ProjectUsageResponse(x, now))
	case "ITEM_ID_EVENT_TYPES":
		c.Check(itemIDEventTypes, nil)
	case "COPILOT_DEFAULT_OPTIONS":
		c.Check(DefaultOptions, nil)
	case "copilotUpstreamRegistration":
		r := Registration
		ops := j.NewObject()
		for _, op := range core.ProtocolOps {
			if pipe := r.Pipelines[op]; pipe != nil {
				ops.Set(string(op), pipe.Name())
			}
		}
		keys := j.NewArray("kind", "defaultOptions", "catalogMode", "pipelines")
		if r.GetModels != nil {
			keys.Append("getModels")
		}
		if r.RunScheduledTask != nil {
			keys.Append("runScheduledTask")
		}
		c.Check(tv.AnyOrder(j.NewObject(j.M("kind", r.Kind), j.M("catalogMode", string(r.CatalogMode)), j.M("keys", keys), j.M("pipelines", ops))), nil)
	case "stripClaudeDateSuffix":
		c.Check(StripClaudeDateSuffix(s), nil)
	case "copilotRawModelId":
		c.Check(RawModelID(s), nil)
	case "copilotPublicModelId":
		c.Check(PublicModelID(s), nil)
	case "defaultOptionsForCopilotModel":
		c.Check(DefaultOptionsForModel(s), nil)
	case "pricingForCopilotPublicModelId":
		c.Check(PricingForPublicModelID(s), nil)
	case "mergeKnownModels":
		result, err := MergeKnownModels(o, v.Arg(c, 1), int64(tv.IntArg(c, 2)))
		c.Check(result, err)
	case "emptyKnownModels":
		c.Check(EmptyKnownModels(), nil)
	case "projectKnownModels":
		result, err := ProjectKnownModels(o, int64(tv.IntArg(c, 1)))
		c.Check(result, err)
	case "generationFromCopilotRaw":
		if g := GenerationFromRaw(o); g != nil {
			c.Check(g, nil)
		} else {
			c.Check(j.Undefined, nil)
		}
	case "copilotVariantIndex":
		c.Check(variantIndex(a, tv.Arg[*j.Array](c, 1)), nil)
	case "mergeCopilotVariants":
		models, err := MergeVariants(NewVariantIndex(a))
		if err != nil {
			c.Check(nil, err)
		} else {
			c.Check(models, nil)
		}
	case "resolveCopilotRawModel":
		raw, err := ResolveRawModel(a, b, hints(obj(c.Arg(2))))
		c.Check(raw.Field("id"), err)
	case "copilotModelSupportsFastVariant":
		c.Check(ModelSupportsFastVariant(a), nil)
	case "rawModelsForEndpoint":
		m := j.NewObject(j.M("upstreamData", j.NewObject(j.M("rawModels", j.NewArray(o)))))
		ops := j.NewArray()
		for _, op := range core.ProtocolOps {
			models, err := RawModelsForEndpoint(m, op)
			if err != nil {
				c.Check(nil, err)
				return
			}
			if models.Len() > 0 {
				ops.Append(string(op))
			}
		}
		c.Check(ops, nil)
	case "rawModelFor":
		m, e := RawModelFor(o, core.ProtocolOp(b), hints(obj(c.Arg(2))))
		c.Check(m.Field("id"), e)
	case "classifyAnthropicCompact":
		var kind any = ClassifyAnthropicCompact(o)
		if kind == "" {
			kind = nil
		}
		c.Check(kind, nil)
	case "deriveAnthropicInitiator":
		c.Check(AnthropicInitiator(a), nil)
	case "anthropicMessagesHaveImage":
		c.Check(AnthropicMessagesHaveImage(a), nil)
	case "deriveAnthropicCountTokensWireHeaders":
		ct.Check(c, AnthropicCountTokensHeaders(o), nil)
	case "deriveAnthropicMessagesWireHeaders":
		ct.Check(c, AnthropicMessagesHeaders(o, v.Arg(c, 1)), nil)
	case "deriveOpenAIChatCompletionsWireHeaders":
		ct.Check(c, ChatHeaders(a), nil)
	case "deriveOpenAIResponsesWireHeaders":
		ct.Check(c, ResponsesHeaders(a), nil)
	case "normalizeCopilotAnthropicBeta":
		var list []string
		for _, v := range a.All() {
			list = append(list, v.(string))
		}
		c.Check(NormalizeAnthropicBeta(list, v.Arg(c, 1)), nil)
	case "applyAnthropicClaudeCodeIdentityHeaders":
		raw, _ := c.Arg(2).(string)
		ct.Check(c, ApplyAnthropicClaudeCodeIdentityHeaders(ct.Headers(a), b, raw), nil)
	case "deriveSessionInteractionId":
		c.Check(SessionInteractionID(s), nil)
	case "parseUserIdMetadata":
		metadata := ParseUserIDMetadata(s)
		var safety, session any
		if metadata.SafetyIdentifier != "" {
			safety = metadata.SafetyIdentifier
		}
		if metadata.SessionID != "" {
			session = metadata.SessionID
		}
		c.Check(j.NewObject(j.M("safetyIdentifier", safety), j.M("sessionId", session)), nil)
	case "promoteAnthropicThinkingDisplay":
		body, omit := PromoteThinkingDisplay(o, b)
		c.Check(j.NewObject(j.M("body", body), j.M("shouldExposeOmitted", omit)), nil)
	case "resolveAnthropicMessagesDownstreamThinkingDisplay":
		var d any = ThinkingDisplay(o, b)
		if d == "" {
			d = j.Undefined
		}
		c.Check(d, nil)
	case "omitThinkingTextFromEvent":
		if e, err := OmitThinkingText(o); err != nil {
			c.CheckError(err)
		} else if e == nil {
			c.Check(j.Undefined, nil)
		} else {
			c.Check(e, nil)
		}
	case "stripKnownSpeed":
		body, fast := StripKnownSpeed(o)
		c.Check(j.NewObject(j.M("body", body), j.M("stampFast", fast)), nil)
	case "applyTopLevelCacheControl":
		c.Check(ApplyTopLevelCacheControl(o), nil)
	case "stripCacheControlExtensions":
		c.Check(StripCacheControlExtensions(o))
	case "stripEagerInputStreaming":
		c.Check(StripEagerInputStreaming(o), nil)
	case "rewriteAnthropicContextWindowError":
		h, body := child(o, "head"), child(o, "body")
		bytes, _ := body.Field("bytes").([]byte)
		e := &core.OperationError{Kind: core.FailureKind(text(o, "kind")), Protocol: o.Field("error"), Head: &core.ResponseHead{Status: int(number(h, "status")), Headers: ct.Headers(h.Field("headers"))}, Body: common.BufferedHTTPBody{Kind: common.BodyKind(text(body, "kind")), Text: text(body, "text"), Value: body.Field("value"), Bytes: bytes}}
		if next := RewriteContextWindowError(e); next == nil {
			c.Check(nil, nil)
		} else {
			ct.Check(c, next, nil)
		}
	case "checkWhitespaceOverflow":
		count, over := CheckWhitespaceOverflow(s, tv.IntArg(c, 1))
		c.Check(j.NewObject(j.M("count", j.Int(int64(count))), j.M("exceeded", over)), nil)
	case "splitGeminiToolCallContent":
		c.Check(SplitGeminiToolCallContent(o, b), nil)
	case "attachCacheControlMarkers":
		c.Check(AttachCacheControlMarkers(o), nil)
	case "stripImageGenerationFromPayload":
		c.Check(StripImageGeneration(o))
	case "stripServiceTier":
		c.Check(StripServiceTier(o), nil)
	case "compactionResponse":
		got, e := CompactionResponse(a, v.Arg(c, 1))
		local := *c
		want := child(c.Raw, "result")
		for _, m := range array(want, "output").All() {
			for _, part := range array(obj(m), "content").All() {
				var n int
				if _, err := fmt.Sscanf(text(obj(part), "text"), "<x*%d>", &n); err == nil {
					obj(part).Set("text", strings.Repeat("x", n))
				}
			}
		}
		ct.Check(&local, got, e)
	case "wrapCopilotItemId":
		if n, ok := j.ReadSafeInteger(c.Arg(1)); ok {
			got, err := WrapItemID(s, strings.Repeat("x", int(n)))
			c.Check(len(got), err)
		} else {
			c.Check(WrapItemID(s, b))
		}
	case "unwrapCopilotItemId":
		c.Check(UnwrapItemID(s), nil)
	case "restoreInputItemIds":
		c.Check(RestoreInputItemIDs(j.NewObject(j.M("k", j.Int(1)), j.M("input", a))))
	case "normalizeStreamEvent", "normalizeCompactionStreamEvent":
		state := NewStreamItemIDState()
		normalize := state.NormalizeStreamEvent
		if symbol == "normalizeCompactionStreamEvent" {
			normalize = state.NormalizeCompactionStreamEvent
		}
		events := j.NewArray()
		for _, v := range a.All() {
			out, err := normalize(obj(v))
			if err != nil {
				events.Append(j.NewObject(j.M("error", j.NewObject(j.M("name", tv.ErrorName(err)), j.M("message", err.Error())))))
			} else {
				events.Append(j.NewObject(j.M("event", out), j.M("sameReference", v == out)))
			}
		}
		ct.Check(c, events, nil)
	case "targetSizeForOpenAIResponsesChat":
		size := v.Arg(c, 1)
		fit := platform.FitWithin(platform.ImageSize{Width: number(size, "width"), Height: number(size, "height")}, TargetSizeForOpenAI(s))
		c.Check(j.NewObject(j.M("width", j.Float(fit.Width)), j.M("height", j.Float(fit.Height))), nil)
	case "claudeImageCaps":
		caps := ClaudeImageCaps(s)
		c.Check(j.NewObject(j.M("maxLongEdge", j.Float(*caps.MaxLongEdge)), j.M("maxArea", j.Float(*caps.MaxArea))), nil)
	case "compressAnthropicInlineImages", "compressChatCompletionsInlineImages", "compressResponsesPayload":
		checkImages(c, symbol, o, b)
	default:
		c.Fatal(symbol)
	}
}

type blobs struct{ files *j.Object }

func (d blobs) Get(_ context.Context, key string) ([]byte, error) {
	return []byte(text(d.files, key)), nil
}

func (d blobs) GetStream(ctx context.Context, key string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader(text(d.files, key))), nil
}

type processor struct {
	mu    sync.Mutex
	calls []string
	short bool
}

func (p *processor) CompressToWebP(_ context.Context, data []byte, target *platform.ImageSize) ([]byte, error) {
	size := "original"
	if target != nil {
		size = fmt.Sprintf("%gx%g", target.Width, target.Height)
	}
	s := fmt.Sprintf("webp:%s:%d", size, len(data))
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, s)
	if p.short {
		s = fmt.Sprintf("w%d", len(data))
	}
	return []byte(s), nil
}

func checkImages(c *tv.Case, symbol string, o *j.Object, id string) {
	op := map[string]core.ProtocolOp{"compressAnthropicInlineImages": core.AnthropicMessages, "compressChatCompletionsInlineImages": core.OpenAIChatCompletions, "compressResponsesPayload": core.OpenAIResponses}[symbol]
	p := &processor{short: strings.Contains(text(c.Raw, "name"), "one pass")}
	store := blobs{obj(c.Arg(2))}
	result, err := CompressImages(c.Context(), o, id, op, p, store)
	if err != nil {
		c.Check(nil, err)
		return
	}
	out := j.NewObject(j.M("result", result))
	if p.short {
		next, err := CompressImages(c.Context(), result, id, op, p, store)
		if err != nil {
			c.Fatal(err)
		}
		out.Set("sameReferenceOnReentry", next == result)
		calls := j.NewArray()
		for _, s := range p.calls {
			var n int
			fmt.Sscanf(s[strings.LastIndexByte(s, ':')+1:], "%d", &n)
			calls.Append(j.Int(int64(n)))
		}
		out.Set("compressions", calls)
	} else {
		out.Set("sameReference", result == o)
		slices.Sort(p.calls)
		var want []string
		for _, v := range array(child(c.Raw, "result"), "compressions").All() {
			want = append(want, v.(string))
		}
		slices.Sort(want)
		if !slices.Equal(want, p.calls) {
			c.Errorf("compressions %v, want %v", p.calls, want)
		}
		c.Diff("result", c.Expect(without(child(c.Raw, "result"), "compressions")), out)
		return
	}
	c.Check(out, nil)
}
