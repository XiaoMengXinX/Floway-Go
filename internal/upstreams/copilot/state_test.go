package copilot

import (
	"testing"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestReadUpstreamStateRawNumbers(t *testing.T) {
	rawExpiresAt, err := j.RawNumber("123")
	if err != nil {
		t.Fatal(err)
	}
	rawEntitlement, err := j.RawNumber("1")
	if err != nil {
		t.Fatal(err)
	}
	rawRoot, err := j.RawNumber("1")
	if err != nil {
		t.Fatal(err)
	}
	t.Run("token expiresAt", func(t *testing.T) {
		state := j.NewObject(j.M("copilotToken", j.NewObject(
			j.M("token", "t"), j.M("expiresAt", rawExpiresAt), j.M("baseUrl", "https://api.copilot.example"))))
		want := "CopilotUpstreamState.copilotToken.expiresAt must be a finite number"
		if _, err := ReadUpstreamState(state); err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
	})
	t.Run("quota entitlement", func(t *testing.T) {
		state := j.NewObject(j.M("quotaSnapshot", j.NewObject(
			j.M("fetchedAt", j.Int(1)),
			j.M("data", j.NewObject(j.M("quotas", j.NewObject(j.M("chat", j.NewObject(
				j.M("entitlement", rawEntitlement), j.M("unlimited", false))))))))))
		want := "CopilotUpstreamState.quotaSnapshot.data.quotas.chat must include numeric entitlement and boolean unlimited"
		if _, err := ReadUpstreamState(state); err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
	})
	t.Run("root", func(t *testing.T) {
		want := "CopilotUpstreamState has unexpected key 'rawJSON'"
		if _, err := ReadUpstreamState(rawRoot); err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
	})
}
