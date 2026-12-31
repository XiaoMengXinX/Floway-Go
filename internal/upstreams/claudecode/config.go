package claudecode

import (
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/claudecode/shared"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

const Kind = "claude-code"

func text(o *j.Object, key string) string      { v, _ := o.String(key); return v }
func object(o *j.Object, key string) *j.Object { v, _ := o.Object(key); return v }
func number(o *j.Object, key string) float64   { v, _ := o.Number(key); return v.Float64() }
func optionalText(o *j.Object, key string) any {
	if s := text(o, key); s != "" {
		return s
	}
	return nil
}

func knownSubscription(v any) bool {
	switch v {
	case "pro", "max", "team", "enterprise":
		return true
	}
	return false
}

func assertAccountIdentity(a *j.Object) error {
	const path = "ClaudeCodeUpstreamConfig.accounts[0]"
	optional := func(key string) error {
		if a.Field(key) != nil && text(a, key) == "" {
			return j.TypeErrorf("%s.%s must be null or a non-empty string", path, key)
		}
		return nil
	}
	if err := optional("email"); err != nil {
		return err
	}
	if text(a, "accountUuid") == "" {
		return j.TypeErrorf(path + ".accountUuid must be a non-empty string")
	}
	if err := optional("organizationUuid"); err != nil {
		return err
	}
	if plan := a.Field("subscriptionType"); plan != nil && !knownSubscription(plan) {
		return shared.InvalidEnum(path+".subscriptionType", "null or one of 'pro' | 'max' | 'team' | 'enterprise'", plan)
	}
	return optional("rateLimitTier")
}

func assertConfig(raw any) error {
	a, err := shared.SingleAccount(raw, "ClaudeCodeUpstreamConfig", []string{"email", "accountUuid", "organizationUuid", "subscriptionType", "rateLimitTier"})
	if err != nil {
		return err
	}
	return assertAccountIdentity(a)
}

func AssertUpstreamRecord(record *s.UpstreamRecord) error {
	if record.Kind != Kind {
		return j.TypeErrorf("Expected upstream kind 'claude-code', got '%s'", record.Kind)
	}
	return assertConfig(record.Config)
}

var DefaultOptions = j.NewObject(
	j.M("usageCachedTokensAccounting", "auto"), j.M("usageReasoningTokensAccounting", "auto"),
	j.M("stripPromptCacheKey", false), j.M("forceBreakPrefixCache", false),
	j.M("onClientDisconnect", "cancel"),
	j.M("instructionRole", "preserve"), j.M("inlineSystem", "rewrite-disallowed"), j.M("mergeConsecutiveSameRole", false),
	j.M("emptyToolsToolChoiceNone", false),
	j.M("minMaxTokens", j.Int(0)),
	j.M("budgetToEffortThresholds", j.NewObject(j.M("lowMax", j.Int(2048)), j.M("mediumMax", j.Int(8192)), j.M("highMax", j.Int(32768)))),
	j.M("openaiChatCompletionsTargetProtocol", "auto"),
	j.M("openaiChatCompletionsMaxTokensParam", "max_completion_tokens"),
	j.M("openaiChatCompletionsDisableThinkingStyle", "effort-none"),
	j.M("openaiChatCompletionsContinuousUsageStats", false),
	j.M("openaiChatCompletionsJsonSchemaFallback", "native"),
	j.M("openaiChatCompletionsStrictFieldWhitelist", "none"),
	j.M("openaiChatCompletionsToolResultMedia", "hoist-to-user"),
	j.M("openaiChatCompletionsCustomTools", "native"), j.M("openaiResponsesTargetProtocol", "auto"),
	j.M("openaiResponsesDisableThinkingStyle", "effort-none"),
	j.M("openaiResponsesCompaction", "shim"), j.M("openaiResponsesWebSearch", "native"),
	j.M("openaiResponsesImageGeneration", "native"), j.M("openaiResponsesCollaboration", "shim"), j.M("openaiResponsesCustomTools", "native"),
	j.M("openaiResponsesAgentMessages", "native"), j.M("openaiResponsesStandaloneToolOutput", "native"),
	j.M("openaiResponsesNullUnresolvedFunctionCallNamespace", true), j.M("openaiResponsesStore", "preserve"),
	j.M("openaiResponsesPersistentEffort", j.NewObject(j.M("preset", "off"))), j.M("anthropicMessagesTargetProtocol", "auto"),
	j.M("anthropicMessagesWebSearch", "native"), j.M("anthropicMessagesSafeguards", "native"),
	j.M("anthropicMessagesStripBillingAttribution", false), j.M("anthropicMessagesFallbackMaxTokens", j.NewObject(j.M("preset", "auto"))),
	j.M("geminiGenerateContentTargetProtocol", "auto"),
	j.M("geminiGenerateContentWebSearch", "native"), j.M("geminiGenerateContentUrlContext", "native"),
	j.M("geminiGenerateContentMissingThoughtSignature", "skip-sentinel"),
)
