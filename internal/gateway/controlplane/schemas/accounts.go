// Package schemas defines the management API request schemas.
package schemas

import (
	"regexp"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/accesscontrol"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	z "github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

var passwordSchema = z.String().Min(1).Max(1024)
var UsernamePattern = regexp.MustCompile(`^[a-zA-Z0-9_.\-]{1,64}$`)
var usernameSchema = z.String().Regex(UsernamePattern, "username must be 1-64 chars of [A-Za-z0-9_.-]")

const invalidEmail = "email must be a valid email address"
const emailLimit = 254

var emailPattern = regexp.MustCompile(`^[a-z0-9_+'-]+(\.[a-z0-9_+'-]+)*@([a-z0-9][a-z0-9-]*\.)+[a-z]{2,}$`)

func validEmail(v j.Value) bool {
	email := v.(string)
	return emailPattern.MatchString(email) && !strings.Contains(email, "'@")
}

var EmailSchema = z.String().Message(invalidEmail).Trim().Transform(func(v j.Value) (j.Value, error) {
	return j.LowerCase(v.(string)), nil
}).Pipe(z.String().Max(emailLimit, "email must be at most 254 characters").Refine(validEmail, invalidEmail)).Nullable()
var UpdateOwnEmailBody = z.Object(z.F("email", EmailSchema))

func validIdentifier(v j.Value) bool {
	name := v.(string)
	if name == "" || UsernamePattern.MatchString(name) {
		return true
	}
	email := j.LowerCase(name)
	return j.UTF16Len(email) <= emailLimit && validEmail(email)
}

var AuthLoginBody = z.Object(
	z.F("username", z.String().Trim().Refine(validIdentifier, "username must be a valid email address, 1-64 chars of [A-Za-z0-9_.-], or empty for ADMIN_KEY login")),
	z.F("password", z.String().Max(1024)),
)
var positiveID = z.Number().Int().Positive()
var CreateUserBody = z.Object(
	z.F("username", usernameSchema), z.F("email", EmailSchema.ExactOptional()), z.F("password", passwordSchema),
	z.F("isAdmin", z.Boolean().ExactOptional()), z.F("groupIds", z.Array(positiveID).ExactOptional()),
)
var UpdateUserBody = CreateUserBody.Extend(z.F("username", usernameSchema.ExactOptional()), z.F("password", passwordSchema.ExactOptional()))
var ChangeOwnPasswordBody = z.Object(z.F("currentPassword", passwordSchema), z.F("newPassword", passwordSchema))

func nonempty(v j.Value) bool { return v.(*j.Object).Len() != 0 }

var UpdateOwnPreferencesBody = z.Object(
	z.F("quotaDisplay", z.Enum(shared.QuotaDisplays...).ExactOptional()),
	z.F("language", z.Enum(contracts.SupportedLanguages...).Nullable().ExactOptional()),
	z.F("uiTextEditor", z.Boolean().ExactOptional()),
	z.F("mergeModelVariants", z.Boolean().ExactOptional()),
	z.F("foldSmallSeries", z.Boolean().ExactOptional()),
).Refine(nonempty, "Provide at least one preference")

func uniqueIDs(v j.Value) bool {
	ids := v.(*j.Array)
	set := make(map[j.Value]bool, ids.Len())
	for _, id := range ids.All() {
		if set[id] {
			return false
		}
		set[id] = true
	}
	return true
}

var groupMemberIDsSchema = z.Array(positiveID).Refine(uniqueIDs, "memberIds contains duplicates")
var groupName = z.String().Trim().Min(1).Max(64)
var groupHue = z.Number().Int().Min(0).Max(359)
var CreateGroupBody = z.Object(z.F("name", groupName), z.F("hue", groupHue), z.F("memberIds", groupMemberIDsSchema.ExactOptional()))
var UpdateGroupBody = CreateGroupBody.Extend(z.F("name", groupName.ExactOptional()), z.F("hue", groupHue.ExactOptional())).Refine(nonempty, "Provide a name, hue, or memberIds to update.")
var AccessRecordBody = accesscontrol.AccessRecordInputSchema
var ResolveAccessBody = z.StrictObject(
	z.F("principal", accesscontrol.AccessPrincipalSchema),
	z.F("scope", accesscontrol.AccessTargetScopeSchema),
	z.F("excludeRecordId", positiveID.ExactOptional()),
)

func reorder(item z.Schema, requireChange bool, message string) *z.Type {
	list := z.Array(item).Min(2)
	return z.StrictObject(z.F("expectedIds", list), z.F("ids", list)).Refine(func(v j.Value) bool {
		expected, _ := v.(*j.Object).Array("expectedIds")
		ids, _ := v.(*j.Object).Array("ids")
		if expected.Len() != ids.Len() {
			return false
		}
		remaining := make(map[j.Value]bool, expected.Len())
		for _, id := range expected.All() {
			remaining[id] = true
		}
		changed := false
		for i, id := range ids.All() {
			if !remaining[id] {
				return false
			}
			delete(remaining, id)
			if expected.At(i) != id {
				changed = true
			}
		}
		return !requireChange || changed
	}, message)
}

var ReorderAccessRecordsBody = reorder(positiveID, false, "Reordering must preserve exactly the same rule IDs.")

var dumpRetentionSecondsSchema = z.Number().Int().Positive().Max(contracts.RetentionMaxSeconds).Nullable()
var openAIResponsesRetentionSecondsSchema = z.Union(z.Literal(0), z.Number().Int().
	Min(contracts.OpenAIResponsesRetentionMinSeconds).Max(contracts.OpenAIResponsesRetentionMaxSeconds).MultipleOf(contracts.OpenAIResponsesRetentionStepSeconds))
var keySourceShape = []z.Field{
	z.F("key_source", z.Enum(contracts.KeySources...).ExactOptional()),
	z.F("custom_key", z.String().Max(contracts.CustomAPIKeyMaxLength).ExactOptional()),
}
var APIKeyUpstreamIDsSchema = z.Array(z.String().Min(1)).Refine(uniqueIDs, "upstream_ids contains duplicates").Nullable().ExactOptional()
var streamingHTTPProtocolBooleansSchema = func() z.ObjectType {
	fields := make([]z.Field, len(contracts.StreamingHTTPProtocols))
	for i, p := range contracts.StreamingHTTPProtocols {
		fields[i] = z.F(string(p), z.Boolean().ExactOptional())
	}
	return z.StrictObject(fields...)
}()
var earlyStreamResponseOverrideSchema = z.DiscriminatedUnion("mode",
	z.StrictObject(z.F("mode", z.Literal("all")), z.F("value", z.Boolean())),
	z.StrictObject(z.F("mode", z.Literal("per-protocol")), z.F("protocols", streamingHTTPProtocolBooleansSchema)),
)
var modelPatternsSchema = z.Array(z.String().Refine(func(v j.Value) bool { return contracts.IsValidCodexAutoApprovalPattern(v.(string)) }, "Enter a non-empty regular expression."))
var ClientSettingsOverridesBody = z.StrictObject(
	z.F("randomizeUpstreams", z.Boolean().ExactOptional()),
	z.F("openaiResponsesRetentionSeconds", openAIResponsesRetentionSecondsSchema.ExactOptional()),
	z.F("earlyStreamResponse", earlyStreamResponseOverrideSchema.ExactOptional()),
	z.F("streamItemSerialization", z.Enum(contracts.StreamItemSerializationValues...).ExactOptional()),
	z.F("openaiResponsesPingKeepAlive", z.Boolean().ExactOptional()),
	z.F("anthropicMessagesCacheTtl", z.Enum(contracts.AnthropicMessagesCacheTTLValues...).ExactOptional()),
	z.F("anthropicMessagesSafeguardsModels", modelPatternsSchema.ExactOptional()),
	z.F("openaiChatCompletionsReasoningTextField", z.Enum(contracts.OpenAIChatCompletionsReasoningTextFieldValues...).ExactOptional()),
	z.F("openaiChatCompletionsRoundTripSidecar", z.Enum(contracts.OpenAIChatCompletionsRoundTripSidecarValues...).ExactOptional()),
	z.F("openaiChatCompletionsNormalizeSameProtocolReasoning", z.Boolean().ExactOptional()),
	z.F("codexAutoApprovalModels", modelPatternsSchema.ExactOptional()),
).Transform(func(v j.Value) (j.Value, error) {
	// Keep the input Number representation, including negative zero.
	settings := v.(*j.Object)
	early, _ := settings.Object("earlyStreamResponse")
	if protocols, ok := early.Object("protocols"); ok && protocols.Len() == 0 {
		settings.Delete("earlyStreamResponse")
	}
	return settings, nil
})
var keyBody = z.Object(
	z.F("name", z.String().Min(1)), z.F("enabled", z.Boolean().ExactOptional()),
	z.F("upstream_ids", APIKeyUpstreamIDsSchema),
	z.F("dump_retention_seconds", dumpRetentionSecondsSchema.ExactOptional()),
	z.F("client_settings", ClientSettingsOverridesBody.ExactOptional()),
)
var CreateKeyBody = keyBody.Extend(keySourceShape...)
var RotateKeyBody = z.Object(keySourceShape...)
var UpdateKeyBody = keyBody.Extend(z.F("name", z.String().Min(1).ExactOptional()))
