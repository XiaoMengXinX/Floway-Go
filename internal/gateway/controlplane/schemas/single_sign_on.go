package schemas

import (
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	z "github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func maxUTF16Length(limit int) func(j.Value) bool {
	return func(v j.Value) bool { return j.UTF16Len(v.(string)) <= limit }
}

var OIDCCompleteBody = z.Object(z.F("callback", z.String().Refine(maxUTF16Length(8192), "Too big: expected string to have <=8192 characters")))

const sessionLengthError = "Session length must be a whole number of hours, at most 8760"

var SingleSignOnSettingsSchema = z.StrictObject(
	z.F("enabled", z.Boolean()),
	z.F("providerName", z.String().Trim().Refine(maxUTF16Length(contracts.SingleSignOnProviderNameMaxLength), "Provider name must be at most 64 characters")),
	z.F("issuer", z.String().Trim()),
	z.F("clientId", z.String().Trim()),
	z.F("clientSecret", z.String().Trim()),
	z.F("publicOrigin", z.String().Transform(func(v j.Value) (j.Value, error) {
		return contracts.NormalizeSingleSignOnOrigin(v.(string)), nil
	})),
	z.F("scopes", z.String().Trim()),
	z.F("defaultGroupIds", z.Array(positiveID).Refine(uniqueIDs, "Default groups contain duplicates")),
	z.F("sessionTtlHours", z.Number().Message(sessionLengthError).Int(sessionLengthError).Min(1, sessionLengthError).Max(contracts.SingleSignOnSessionMaxHours, sessionLengthError)),
).SuperRefine(func(v j.Value, r *z.Refinement) {
	if msg := singleSignOnError(v.(*j.Object)); msg != "" {
		r.AddIssue(msg)
	}
})

func singleSignOnError(o *j.Object) string {
	if o.Field("enabled") != true {
		return ""
	}
	var missing []string
	for _, field := range []struct{ key, label string }{
		{"providerName", "Provider name"}, {"issuer", "Issuer URL"}, {"clientId", "Client ID"}, {"clientSecret", "Client secret"}, {"publicOrigin", "Public address"},
	} {
		if o.Field(field.key) == "" {
			missing = append(missing, field.label)
		}
	}
	if len(missing) > 0 {
		return "Single sign-on cannot be turned on without: " + strings.Join(missing, ", ")
	}
	_, issue := contracts.ParseSignInURL(o.Field("issuer").(string))
	if issue != "" {
		return signInURLError("Issuer URL", issue)
	}
	origin := o.Field("publicOrigin").(string)
	_, issue = contracts.ParseSingleSignOnPublicOrigin(origin)
	if issue == contracts.SignInURLOriginOnly {
		u, _ := contracts.ParseSignInURL(contracts.NormalizeSingleSignOnOrigin(origin))
		return "Public address must be an origin without a path, such as " + u.Origin()
	}
	if issue != "" {
		return signInURLError("Public address", issue)
	}
	if !contracts.HasOpenIDScope(o.Field("scopes").(string)) {
		return "Scopes must include openid"
	}
	return ""
}

func signInURLError(label string, issue contracts.SignInURLError) string {
	if issue == contracts.SignInURLInvalid {
		return label + " must be an absolute URL"
	}
	return label + " must use https, except on a loopback address"
}

var SingleSignOnTestBody = z.Object(z.F("issuer", z.String().Trim().SuperRefine(func(v j.Value, r *z.Refinement) {
	if _, issue := contracts.ParseSignInURL(v.(string)); issue != "" {
		r.AddIssue(signInURLError("Issuer URL", issue))
	}
})))
