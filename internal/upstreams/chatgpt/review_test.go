package chatgpt_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	g "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/chatgpt"
	sh "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/chatgpt/shared"
)

func TestQuotaTraceCausality(t *testing.T) {
	save, metric, state, item := j.NewArray("repo.saveState"), j.NewArray("repo.metric", j.Int(15)), j.NewArray("ws.setState"), j.NewArray("item", j.Int(1))
	want := []any{save, metric, state, item}
	for _, tc := range []struct {
		events []any
		match  bool
	}{
		{[]any{save, state, metric, item}, true}, {[]any{state, item, save, metric}, true},
		{[]any{metric, state, save, item}, false}, {[]any{save, item, state, metric}, false},
		{[]any{save, state, j.NewArray("repo.metric", j.Int(10)), item}, false},
	} {
		normalizeQuotaTrace(want, tc.events)
		if slices.Equal(want, tc.events) != tc.match {
			t.Errorf("unexpected comparison: %v", tc.events)
		}
	}
}

func TestQuotaInputSemantics(t *testing.T) {
	const key = "x-codex-primary-used-percent"
	now := time.Unix(0, 0)
	got, err := g.ParseQuotaHeaders(p.Headers{p.Plain(key, "10"), p.Plain(key, "20")}, now, false)
	if err != nil || got.Len() != 1 || !got.Has("observed_at") {
		t.Fatalf("duplicate headers: %v, %v", got, err)
	}
	raw, err := j.RawNumber("9007199254740993")
	if err != nil {
		t.Fatal(err)
	}
	event := j.NewObject(j.M("type", "codex.rate_limits"), j.M("rate_limits", j.NewObject(j.M("primary", j.NewObject(j.M("used_percent", raw))))))
	if got, err := g.ParseQuotaEvent(event, now); err != nil || got != nil {
		t.Fatalf("raw usage: %v, %v", got, err)
	}
	event.Set("limit_name", "İ-X")
	if got, err := g.ParseQuotaEvent(event, now); err != nil || got.Field("active_limit") != "i\u0307_x" {
		t.Fatalf("limit: %v, %v", got, err)
	}
	f, _ := expiredAccount(t)
	state := f.row.State.(*j.Object)
	account := sh.Account(state)
	token, _ := account.Object("accessToken")
	token.Set("expiresAt", raw)
	if err := sh.AssertState(state); err == nil || !strings.Contains(err.Error(), "expiresAt") {
		t.Fatalf("expiresAt: %v", err)
	}
	account.Set("accessToken", nil)
	account.Set("quotaSnapshot", j.NewObject(j.M("x", j.NewObject(j.M("fetchedAt", raw), j.M("data", j.NewObject())))))
	if err := sh.AssertState(state); err == nil || !strings.Contains(err.Error(), "fetchedAt") {
		t.Fatalf("fetchedAt: %v", err)
	}
}

func TestExplicitNullValues(t *testing.T) {
	_, err := g.NewOutputRestorer().Restore(j.NewObject(j.M("type", "response.output_item.done"), j.M("output_index", j.Int(0)), j.M("item", nil)))
	if err == nil || err.Error() != "Cannot read properties of null (reading 'id')" {
		t.Errorf("item: %v", err)
	}
	msg := j.NewObject(j.M("type", "message"), j.M("content", j.NewArray(nil)))
	_, _, err = g.EncodeResponsesLite(j.NewObject(j.M("input", j.NewArray(msg))), "t")
	if err == nil || err.Error() != "Cannot read properties of null (reading 'type')" {
		t.Errorf("content: %v", err)
	}
	_, err = g.RawToModel(j.NewObject(j.M("id", "m"), j.M("display_name", "m"), j.M("context_window", j.Int(1)), j.M("max_context_window", nil)), nil)
	if err == nil || err.Error() != "ChatGPT model entry m max_context_window must be a positive safe integer" {
		t.Errorf("model: %v", err)
	}
}

func TestImportAndMetadata(t *testing.T) {
	got, err := g.PreviewJSON(`{"platform":"OPENAİ","credentials":{"access_token":"a"}}`)
	if err != nil || got.Len() != 0 {
		t.Fatalf("preview: %v, %v", got, err)
	}
	metadata := g.BuildTurnMetadataJSON(g.RequestIdentity{}, g.TurnMetadataOptions{RequestKind: "turn"}, j.NewObject(j.M("__proto__", j.Int(1))))
	if strings.Contains(metadata.Body+metadata.Header, "__proto__") {
		t.Fatal(metadata)
	}
}
