package accesscontrol

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

var positiveInteger = zodx.Number().Int().Positive()

func kindField[K ~string](kind K) zodx.Field { return zodx.F("kind", zodx.Literal(string(kind))) }

// AccessPrincipalSchema validates the JSON form of an [AccessPrincipal].
var AccessPrincipalSchema = zodx.DiscriminatedUnion("kind",
	zodx.Object(kindField(UserPrincipal), zodx.F("id", positiveInteger)),
	zodx.Object(kindField(GroupPrincipal), zodx.F("id", positiveInteger)),
)

// ModelPatternSchema validates the JSON form of a [ModelPattern].
var ModelPatternSchema = zodx.DiscriminatedUnion("kind",
	zodx.Object(kindField(ExactPattern), zodx.F("value", zodx.String().Min(1))),
	zodx.Object(kindField(RegexPattern), zodx.F("value", zodx.String().Min(1))).
		SuperRefine(func(v jsonx.Value, r *zodx.Refinement) {
			value, _ := v.(*jsonx.Object).String("value")
			if _, err := compile(ModelPattern{RegexPattern, value}); err != nil {
				r.AddIssue(err.Error())
			}
		}),
)

var targetScopes = []zodx.ObjectOption{
	zodx.Object(kindField(UpstreamsScope)),
	zodx.Object(kindField(UpstreamScope), zodx.F("upstreamId", zodx.String().Min(1))),
	zodx.Object(kindField(UpstreamModelScope), zodx.F("upstreamId", zodx.String().Min(1)), zodx.F("model", ModelPatternSchema)),
	zodx.Object(kindField(UsersScope)),
	zodx.Object(kindField(UserScope), zodx.F("userId", positiveInteger)),
	zodx.Object(kindField(GroupsScope)),
	zodx.Object(kindField(GroupScope), zodx.F("groupId", positiveInteger)),
}

// AccessScopeSchema validates the JSON form of an [AccessScope].
var AccessScopeSchema = zodx.DiscriminatedUnion("kind",
	append([]zodx.ObjectOption{zodx.Object(kindField(SelfScope))}, targetScopes...)...)

// AccessTargetScopeSchema is [AccessScopeSchema] without [SelfScope].
var AccessTargetScopeSchema = zodx.DiscriminatedUnion("kind", targetScopes...)

// AccessValuesSchema validates [AccessValues].
var AccessValuesSchema = zodx.StrictObject(
	zodx.F(ModelUse, zodx.Boolean().ExactOptional()),
	zodx.F(UpstreamView, zodx.Boolean().ExactOptional()),
	zodx.F(UpstreamEdit, zodx.Enum(upstreamEditLevels...).ExactOptional()),
	zodx.F(UserViewStats, zodx.Boolean().ExactOptional()),
	zodx.F(PermissionView, zodx.Boolean().ExactOptional()),
)

// AccessRecordInputSchema validates the JSON form of an [AccessRecordInput],
// including what [ValidateAccessRecordInput] checks.
var AccessRecordInputSchema = zodx.StrictObject(
	zodx.F("principal", AccessPrincipalSchema),
	zodx.F("scope", AccessScopeSchema),
	zodx.F("sortOrder", zodx.Number().Int().NonNegative()),
	zodx.F("values", AccessValuesSchema),
).SuperRefine(func(v jsonx.Value, r *zodx.Refinement) {
	if err := ValidateAccessRecordInput(RecordInputOf(v.(*jsonx.Object))); err != nil {
		r.AddIssue(err.Error())
	}
})
