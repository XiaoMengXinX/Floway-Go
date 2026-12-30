package schemas_test

import (
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/schemas"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestOIDCCompleteBody(t *testing.T) {
	max := strings.Repeat("a", 8180) + strings.Repeat("😀", 12)
	for _, text := range []string{"", "  callback ", max} {
		result, err := schemas.OIDCCompleteBody.Run(t.Context(), j.NewObject(j.M("callback", text), j.M("extra", true)))
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Issues) != 0 || result.Value.(*j.Object).Len() != 1 || result.Value.(*j.Object).Field("callback") != text {
			t.Errorf("unexpected callback result %v", result)
		}
	}
	result, err := schemas.OIDCCompleteBody.Run(t.Context(), j.NewObject(j.M("callback", max+" ")))
	if err != nil || len(result.Issues) != 1 || result.Issues[0].Message != "Too big: expected string to have <=8192 characters" {
		t.Fatalf("callback: %v, %v", result.Issues, err)
	}
}

func TestSingleSignOnValidation(t *testing.T) {
	const length = "Session length must be a whole number of hours, at most 8760"
	for _, tc := range []struct {
		field string
		value j.Value
		want  string
	}{
		{"enabled", true, ""},
		{"providerName", " " + strings.Repeat("😀", 64) + " ", ""},
		{"providerName", strings.Repeat("😀", 65), "Provider name must be at most 64 characters"},
		{"issuer", " /relative ", "Issuer URL must be an absolute URL"},
		{"issuer", "http://example.test", "Issuer URL must use https, except on a loopback address"},
		{"publicOrigin", "https://example.test", `Unrecognized key: "publicOrigin"`},
		{"scopes", " OpenID ", "Scopes must include openid"},
		{"defaultGroupIds", j.NewArray(j.Int(2), j.Int(2)), "Default groups contain duplicates"},
		{"sessionTtlHours", "1", length}, {"sessionTtlHours", j.Float(1.5), length}, {"sessionTtlHours", j.Int(0), length}, {"sessionTtlHours", j.Int(8761), length},
		{"sessionTtlHours", j.Int(8760), ""},
		{"extra", true, `Unrecognized key: "extra"`},
	} {
		o := j.NewObject(j.M("enabled", true), j.M("providerName", "SSO"), j.M("issuer", "https://id.test/"), j.M("clientId", "id"), j.M("clientSecret", "secret"), j.M("scopes", "openid"), j.M("defaultGroupIds", j.NewArray()), j.M("sessionTtlHours", j.Int(1)))
		o.Set(tc.field, tc.value)
		result, err := schemas.SingleSignOnSettingsSchema.Run(t.Context(), o)
		if err != nil {
			t.Fatal(err)
		}
		var msg string
		if len(result.Issues) > 0 {
			msg = result.Issues[0].Message
		}
		if msg != tc.want {
			t.Errorf("%s=%v: got %q, want %q", tc.field, tc.value, msg, tc.want)
		}
	}
}
