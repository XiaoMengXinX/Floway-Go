package anthropicmessages

import (
	"testing"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func mustJSONObject(t *testing.T, text string) *j.Object {
	t.Helper()
	v, err := j.Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	return v.(*j.Object)
}

func TestCacheTTLRejectsMalformedCollections(t *testing.T) {
	cases := []struct {
		payload string
		message string
	}{
		{`{"model":"claude","max_tokens":1,"tools":"x"}`, "items.map is not a function"},
		{`{"model":"claude","max_tokens":1,"tools":[]}`, "Cannot read properties of undefined (reading 'map')"},
		{`{"model":"claude","max_tokens":1,"tools":null,"messages":[]}`, "Cannot read properties of null (reading 'map')"},
		{`{"model":"claude","max_tokens":1,"messages":null}`, "Cannot read properties of null (reading 'map')"},
		{`{"model":"claude","max_tokens":1,"messages":{}}`, "items.map is not a function"},
	}
	for _, tc := range cases {
		_, _, err := overrideCacheTTL(mustJSONObject(t, tc.payload), []string{}, "1h")
		if err == nil || err.Error() != tc.message {
			t.Errorf("%s: got %v, want %s", tc.payload, err, tc.message)
		}
	}
	for _, payload := range []string{
		`{"model":"claude","max_tokens":1,"tools":[],"system":"x","messages":[]}`,
		`{"model":"claude","max_tokens":1,"tools":[],"messages":[{"role":"user","content":"x"}]}`,
	} {
		if _, _, err := overrideCacheTTL(mustJSONObject(t, payload), []string{}, "1h"); err != nil {
			t.Errorf("%s: %v", payload, err)
		}
	}
}

func TestMessageStartUsageRequiresMessage(t *testing.T) {
	for _, event := range []string{
		`{"type":"message_start"}`,
		`{"type":"message_start","message":null}`,
	} {
		var a usageAccumulator
		err := a.Observe(mustJSONObject(t, event))
		if err == nil || (err.Error() != "Cannot read properties of undefined (reading 'usage')" && err.Error() != "Cannot read properties of null (reading 'usage')") {
			t.Errorf("%s: got %v", event, err)
		}
	}
	var a usageAccumulator
	if err := a.Observe(mustJSONObject(t, `{"type":"message_start","message":{}}`)); err != nil {
		t.Fatal(err)
	}
}

func TestCitedTextUsesTruthiness(t *testing.T) {
	for _, input := range []string{`{"cited_text":false}`, `{"cited_text":0}`, `{}`, `{"cited_text":""}`} {
		if got := citedText(mustJSONObject(t, input)); got != "" {
			t.Errorf("%s: got %#v", input, got)
		}
	}
	if got := citedText(mustJSONObject(t, `{"cited_text":"hello"}`)); got != "hello" {
		t.Errorf("got %#v", got)
	}
}
