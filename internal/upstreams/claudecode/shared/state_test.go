package shared

import (
	"testing"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestReadUpstreamStateRejectsRawNumbers(t *testing.T) {
	rawExpiresAt, err := j.RawNumber("1800003600000")
	if err != nil {
		t.Fatal(err)
	}
	rawFetchedAt, err := j.RawNumber("1")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name  string
		field string
		value any
		want  string
	}{
		{"accessToken expiresAt", "accessToken", j.NewObject(j.M("token", "t"), j.M("expiresAt", rawExpiresAt), j.M("refreshedAt", "r")),
			"ClaudeCodeUpstreamState.accounts[0].accessToken.expiresAt must be a finite number"},
		{"quotaSnapshot fetchedAt", "quotaSnapshot", j.NewObject(j.M("fetchedAt", rawFetchedAt), j.M("data", j.NewObject(j.M("status", nil), j.M("reset", nil), j.M("fallbackAvailable", nil), j.M("fallbackPercentage", nil), j.M("representativeClaim", nil), j.M("raw", j.NewObject())))),
			"ClaudeCodeUpstreamState.accounts[0].quotaSnapshot.fetchedAt must be a finite number"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			account := j.NewObject(
				j.M("accountUuid", "u"), j.M("tokenKind", "oauth"), j.M("refreshToken", "r"),
				j.M("state", "active"), j.M("stateUpdatedAt", "t"),
				j.M("accessToken", nil), j.M("quotaSnapshot", nil), j.M("usageProbeSnapshot", nil),
			)
			account.Set(tc.field, tc.value)
			state := j.NewObject(j.M("accounts", j.NewArray(account)))
			_, err := ReadUpstreamState(state)
			if err == nil || err.Error() != tc.want {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}
