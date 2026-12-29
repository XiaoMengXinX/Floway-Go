package chatgpt

import (
	"testing"
	"time"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/chatgpt/shared"
)

func TestRestoreNonObjectOutput(t *testing.T) {
	for _, item := range []any{"abc", j.NewArray()} {
		r := NewOutputRestorer()
		for i, v := range []any{item, j.NewObject(j.M("id", "b"), j.M("type", "message"))} {
			if _, err := r.Restore(j.NewObject(j.M("type", "response.output_item.done"), j.M("output_index", j.Int(int64(i))), j.M("item", v))); err != nil {
				t.Fatal(err)
			}
		}
		event, err := r.Restore(j.NewObject(j.M("type", "response.completed"), j.M("response", j.NewObject(j.M("output", j.NewArray())))))
		if err != nil {
			t.Fatal(err)
		}
		output, _ := object(event, "response").Array("output")
		if output.Len() != 2 || output.At(0) != item {
			t.Fatal(output)
		}
	}
}
func TestQuotaAndExpiryTypes(t *testing.T) {
	raw, _ := j.RawNumber("9007199254740993")
	bucket := j.NewObject(j.M("fetchedAt", j.Int(1)), j.M("data", raw))
	account := j.NewObject(j.M("chatgptAccountId", nil), j.M("refresh_token", nil), j.M("state", "active"), j.M("state_updated_at", "2026-01-01T00:00:00Z"), j.M("openaiDeviceId", "device"), j.M("quotaSnapshot", j.NewObject(j.M("x", bucket))))
	if err := shared.AssertState(j.NewObject(j.M("accounts", j.NewArray(account)))); err != nil {
		t.Fatal(err)
	}
	if _, err := NormalizeCredential(j.NewObject(j.M("accessToken", "opaque"), j.M("expiresAt", raw))); err == nil {
		t.Fatal("accepted raw expiry")
	}
	if _, err := parseSourceExpiry(raw, "expiry", time.UTC); err == nil {
		t.Fatal("accepted raw source expiry")
	}
	if got := restrictionUntil(j.NewObject(j.M("primary_used_percent", raw), j.M("primary_reset_after_at", "2030-01-01T00:00:00.000Z"))); got != j.Undefined {
		t.Fatal(got)
	}
	snapshot, err := ParseQuotaHeaders(p.Headers{p.Plain("x-codex-credits-has-credits", " true ")}, time.Now(), false)
	if err != nil || snapshot.Field("credits_has_credits") != true {
		t.Fatal(snapshot, err)
	}
	for _, body := range []*j.Object{j.NewObject(), j.NewObject(j.M("input", nil))} {
		if _, _, err := EncodeResponsesLite(body, "thread"); err == nil {
			t.Fatal("accepted non-iterable input")
		}
	}
}
func TestPlanFieldOrder(t *testing.T) {
	current := j.NewObject(j.M("planType", "plus"), j.M("token", "x"), j.M("expiresAt", nil), j.M("refreshedAt", "2026-01-01T00:00:00.000Z"), j.M("planObservedAt", "2026-01-01T00:00:00.000Z"))
	got, err := j.Encode(mergeToken(j.NewObject(j.M("refreshedAt", "2025-01-01T00:00:00.000Z")), current, nil))
	if err != nil || string(got) != `{"token":"x","expiresAt":null,"refreshedAt":"2026-01-01T00:00:00.000Z","planType":"plus","planObservedAt":"2026-01-01T00:00:00.000Z"}` {
		t.Fatal(string(got), err)
	}
}

func TestLiteInputTypeErrors(t *testing.T) {
	for input, want := range map[any]string{j.Undefined: "body.input is not iterable", "abc": "body.input.some is not a function"} {
		_, _, err := EncodeResponsesLite(j.NewObject(j.M("input", input)), "thread")
		if e, ok := err.(*j.TypeError); !ok || e.Error() != want {
			t.Fatal(input, err)
		}
	}
}
