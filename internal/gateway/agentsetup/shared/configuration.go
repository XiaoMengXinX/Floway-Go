// Package shared holds what the parts of Agent Setup have in common. Agent Setup
// generates the configuration of coding agents such as Claude Code and Codex.
package shared

import (
	"regexp"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

// opaqueOptionalString accepts null for a choice that is not made.
var opaqueOptionalString = zodx.String().Min(1).Refine(func(v jsonx.Value) bool {
	return !strings.Contains(v.(string), "\x00")
}, "must not contain a NUL character").Nullable()

// ResolveAgentSetupProvider returns the name of the provider in the
// configuration of an agent, "floway" if none is chosen.
func ResolveAgentSetupProvider(provider string) string {
	if provider == "" {
		return "floway"
	}
	return provider
}

// AgentSetupProviderSchema validates the name of a provider.
var AgentSetupProviderSchema = zodx.String().Min(1).Max(64).Regex(regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`))

var (
	providerChoice = zodx.Union(AgentSetupProviderSchema, zodx.Literal(""))
	retrySchema    = zodx.StrictObject(
		zodx.F("enabled", zodx.Boolean().Nullable()),
		zodx.F("maxRetries", zodx.Number().Int().NonNegative().Nullable()),
	)
)

// AgentSetupConfigurationSchema validates a configuration. Null means that a
// model or effort is not managed, or that the agent keeps its own setting for
// the thinking level and retries.
var AgentSetupConfigurationSchema = zodx.StrictObject(
	zodx.F("apiKeyId", zodx.String().Min(1)),
	zodx.F("claudeCode", zodx.StrictObject(
		zodx.F("model", opaqueOptionalString),
		zodx.F("defaultFableModel", opaqueOptionalString),
		zodx.F("defaultOpusModel", opaqueOptionalString),
		zodx.F("defaultSonnetModel", opaqueOptionalString),
		zodx.F("defaultHaikuModel", opaqueOptionalString),
		zodx.F("effortLevel", zodx.Enum("low", "medium", "high", "xhigh").Nullable()),
		zodx.F("cleanupPeriodDays", zodx.Union(zodx.Literal(180), zodx.Literal(365), zodx.Literal(99999)).Nullable()),
		zodx.F("optOutAiAttribution", zodx.Boolean()),
		zodx.F("disableAutoMemory", zodx.Boolean()),
		zodx.F("disableAgentView", zodx.Boolean()),
		zodx.F("disableArtifact", zodx.Boolean()),
		zodx.F("modelDiscovery", zodx.Boolean()),
	)),
	zodx.F("codex", zodx.StrictObject(
		zodx.F("model", opaqueOptionalString),
		zodx.F("reasoningEffort", opaqueOptionalString),
	)),
	zodx.F("pi", zodx.StrictObject(
		zodx.F("model", opaqueOptionalString),
		zodx.F("provider", providerChoice),
		zodx.F("thinkingLevel", zodx.Enum(PiThinkingLevels...).Nullable()),
		zodx.F("retry", retrySchema),
	)),
	zodx.F("omp", zodx.StrictObject(
		zodx.F("model", opaqueOptionalString),
		zodx.F("provider", providerChoice),
		zodx.F("retry", retrySchema),
	)),
)

// AgentSetupConfiguration is a value of [AgentSetupConfigurationSchema].
type AgentSetupConfiguration = *jsonx.Object

// DefaultAgentSetupConfiguration returns a configuration that chooses nothing
// but the API key and the discovery of models by Claude Code.
func DefaultAgentSetupConfiguration(apiKeyID string) AgentSetupConfiguration {
	retry := func() *jsonx.Object {
		return jsonx.NewObject(jsonx.M("enabled", nil), jsonx.M("maxRetries", nil))
	}
	return jsonx.NewObject(
		jsonx.M("apiKeyId", apiKeyID),
		jsonx.M("claudeCode", jsonx.NewObject(
			jsonx.M("model", nil),
			jsonx.M("defaultFableModel", nil),
			jsonx.M("defaultOpusModel", nil),
			jsonx.M("defaultSonnetModel", nil),
			jsonx.M("defaultHaikuModel", nil),
			jsonx.M("effortLevel", nil),
			jsonx.M("cleanupPeriodDays", nil),
			jsonx.M("optOutAiAttribution", false),
			jsonx.M("disableAutoMemory", false),
			jsonx.M("disableAgentView", false),
			jsonx.M("disableArtifact", false),
			jsonx.M("modelDiscovery", true),
		)),
		jsonx.M("codex", jsonx.NewObject(jsonx.M("model", nil), jsonx.M("reasoningEffort", nil))),
		jsonx.M("pi", jsonx.NewObject(
			jsonx.M("model", nil), jsonx.M("provider", ""), jsonx.M("thinkingLevel", nil), jsonx.M("retry", retry()),
		)),
		jsonx.M("omp", jsonx.NewObject(jsonx.M("model", nil), jsonx.M("provider", ""), jsonx.M("retry", retry()))),
	)
}
