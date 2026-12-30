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
	j.M("vendorDialect", "standard"), j.M("usageCachedTokensAccounting", "auto"), j.M("stripPromptCacheKey", false), j.M("onClientDisconnect", "cancel"),
	j.M("instructionRole", "preserve"), j.M("inlineSystem", "rewrite-disallowed"), j.M("emptyToolsToolChoiceNone", false),
	j.M("openaiChatCompletionsCustomTools", "native"), j.M("openaiResponsesCompaction", "shim"), j.M("openaiResponsesWebSearch", "native"),
	j.M("openaiResponsesImageGeneration", "native"), j.M("openaiResponsesCollaboration", "shim"), j.M("openaiResponsesCustomTools", "native"),
	j.M("openaiResponsesAgentMessages", "native"), j.M("openaiResponsesStandaloneToolOutput", "native"),
	j.M("openaiResponsesNullUnresolvedFunctionCallNamespace", true), j.M("openaiResponsesStore", "preserve"),
	j.M("openaiResponsesPersistentEffort", j.NewObject(j.M("preset", "off"))), j.M("anthropicMessagesWebSearch", "native"),
	j.M("anthropicMessagesStripBillingAttribution", false), j.M("geminiGenerateContentWebSearch", "native"), j.M("geminiGenerateContentUrlContext", "native"),
)
