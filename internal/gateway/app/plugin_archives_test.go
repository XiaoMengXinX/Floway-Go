//go:build integration

package app_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

type archiveReport struct {
	ID, Status, ServerStatus, WebStatus, Version string
	Diagnostics                                  []json.RawMessage
	InUse                                        []struct{ ContributionType, ContributionID, ResourceID string }
}

type archiveClient struct {
	*pluginFixture
	dir string
}

func (c archiveClient) request(t *testing.T, method, path string, data []byte, status int, exchange string, out any) {
	t.Helper()
	c.clock = c.clock.Add(time.Second)
	step := j.NewObject()
	if exchange != "" {
		e, err := j.Parse(exchange)
		if err != nil {
			t.Fatal(err)
		}
		step.Set("exchanges", j.NewArray(e))
	}
	x := newPluginExchanges(step)
	expected := len(x.pending)
	platform.InitFetch(x.Fetch, platform.FetchOptions{})
	var body io.Reader
	if data != nil {
		body = bytes.NewReader(data)
	}
	r := httptest.NewRequestWithContext(t.Context(), method, "http://gw.test"+path, body)
	if strings.HasPrefix(path, "/api/") {
		r.Header.Set("x-floway-admin-key", "admin-secret")
	} else {
		r.Header.Set("Authorization", "Bearer raw-k_admin")
	}
	if data != nil {
		kind := "application/json"
		if path == "/api/plugins" {
			kind = "application/octet-stream"
		}
		r.Header.Set("Content-Type", kind)
	}
	rec := httptest.NewRecorder()
	c.ServeHTTP(rec, r)
	c.tasks.Wait()
	if rec.Code != status {
		t.Fatalf("%s %s returned %d, want %d: %.800s", method, path, rec.Code, status, rec.Body.String())
	}
	if len(x.pending) != 0 || x.trace.Len() != expected {
		t.Fatalf("%s: %d pending, %d events, want %d requests", path, len(x.pending), x.trace.Len(), expected)
	}
	if content, ok := out.(string); ok {
		if !strings.Contains(rec.Header().Get("Content-Type"), "text/event-stream") || !strings.Contains(rec.Body.String(), content) {
			t.Fatalf("unexpected stream: %s", rec.Body.String())
		}
	} else if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
}

func (c archiveClient) install(t *testing.T, name, kind, id string, status int, inUse ...string) archiveReport {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(c.dir, name+".flwplg"))
	if err != nil {
		t.Fatal(err)
	}
	var report archiveReport
	c.request(t, "POST", "/api/plugins", data, status, "", &report)
	owner, ok := core.Registry.PluginOwner(kind)
	if !ok || owner != id || report.ID != id || report.Status != "active" || report.ServerStatus != "active" || report.WebStatus != "compatible" || report.Diagnostics == nil || report.InUse == nil || (status == 201 && len(report.InUse) != len(inUse)) {
		t.Fatalf("%s owner %q, report %+v", kind, owner, report)
	}
	for i, id := range inUse {
		if report.InUse[i].ResourceID != id || report.InUse[i].ContributionID != kind {
			t.Fatal(report.InUse)
		}
	}
	if len(report.Diagnostics) != 0 {
		t.Errorf("%s: unexpected diagnostics: %s", kind, report.Diagnostics)
	}
	return report
}

func (c archiveClient) removeBuiltin(t *testing.T, kind string) {
	t.Helper()
	c.request(t, "DELETE", "/api/plugins/floway.builtin."+kind, nil, 200, "", nil)
	if owner, ok := core.Registry.PluginOwner(kind); ok || !core.Registry.Has(kind) {
		t.Fatalf("%s not restored, owner %q", kind, owner)
	}
}

func (c archiveClient) chat(t *testing.T, model, message, endpoint, id, content string, split bool) {
	t.Helper()
	chunk := func(delta, finish string) string {
		return fmt.Sprintf(`{"id":%q,"object":"chat.completion.chunk","created":1700000000,"model":%q,"choices":[{"index":0,"delta":%s,"finish_reason":%s}]}`, id, model, delta, finish)
	}
	delta := fmt.Sprintf(`{"role":"assistant","content":%q}`, content)
	events := chunk(delta, `"stop"`)
	if split {
		events = chunk(delta, "null") + "," + chunk("{}", `"stop"`)
	}
	exchange := fmt.Sprintf(`{"url":%q,"headers":[["content-type","text/event-stream; charset=utf-8"]],"sse":[%s,"[DONE]"]}`, endpoint, events)
	body := fmt.Sprintf(`{"model":%q,"stream":true,"messages":[{"role":"user","content":%q}]}`, model, message)
	c.request(t, "POST", "/v1/chat/completions", []byte(body), 200, exchange, content)
}

// FLOWAY_TEST_PLUGIN_DIR contains the eight builtin SDK builds under builtin/
// and the two versions of the SDK's acme.e2e-upstream starter at its root.
func TestPluginArchives(t *testing.T) {
	dir := os.Getenv("FLOWAY_TEST_PLUGIN_DIR")
	if dir == "" {
		t.Skip("set FLOWAY_TEST_PLUGIN_DIR to the SDK archive fixture directory")
	}
	initPluginTestPlatform()
	test := func(name string, run func(*testing.T, archiveClient)) {
		t.Run(name, func(t *testing.T) {
			platform.InitFetch(newPluginExchanges(j.NewObject()).Fetch, platform.FetchOptions{})
			run(t, archiveClient{newPluginFixture(t, j.NewArray()), dir})
		})
	}
	for _, kind := range []string{"azure", "chatgpt", "claude-code", "copilot", "custom", "kimi-code", "ollama", "vertex"} {
		test("builtin/"+kind, func(t *testing.T, c archiveClient) {
			c.install(t, "builtin/"+kind, kind, "floway.builtin."+kind, 201)
			runBuiltinRequest(t, kind)
			c.removeBuiltin(t, kind)
		})
	}
	test("coexistence", func(t *testing.T, c archiveClient) {
		for _, kind := range []string{"custom", "copilot"} {
			c.install(t, "builtin/"+kind, kind, "floway.builtin."+kind, 201)
		}
		c.request(t, "POST", "/api/upstreams", []byte(`{"kind":"custom","name":"Plugin Custom Upstream","hue":210,"enabled":true,
   "proxy_fallback_list":[{"id":"direct_fetch"}],"config":{"baseUrl":"https://plugin-custom.example.com","apiKey":"sk-plugin-custom",
   "endpoints":{"openaiChatCompletions":{}},"ingressHeadersRules":[],"modelsFetch":{"enabled":false,"authStyle":"bearer"}},
   "manual_models":[{"upstreamModelId":"gpt-plugin-test","endpoints":{"openaiChatCompletions":{}}}]}`), 201, "", nil)
		var list struct{ Plugins []archiveReport }
		c.request(t, "GET", "/api/plugins", nil, 200, "", &list)
		found := false
		for _, r := range list.Plugins {
			if r.ID == "floway.builtin.custom" {
				found = r.InUse != nil && len(r.InUse) == 0
			}
		}
		if !found {
			t.Fatalf("expected custom with empty inUse: %+v", list)
		}
		chat := func(msg string) {
			c.chat(t, "gpt-plugin-test", msg, "https://plugin-custom.example.com/v1/chat/completions", "chatcmpl-plugin-1", "hello from plugin", true)
		}
		chat("ping")
		var response struct {
			UserCode string `json:"user_code"`
		}
		c.request(t, "POST", "/api/upstreams/copilot/oauth/device-login/start", []byte(`{"record":{"id":"","kind":"copilot","name":"Copilot Draft","enabled":true,
   "proxy_fallback_list":[{"id":"direct_fetch"}],"config":{"githubHost":"github.com"},"state":null}}`), 200,
			`{"url":"https://github.com/login/device/code","body":{"device_code":"dev-code-123","user_code":"ABCD-1234","verification_uri":"https://github.com/login/device","expires_in":900,"interval":5}}`, &response)
		if response.UserCode != "ABCD-1234" {
			t.Fatalf("device response %+v", response)
		}
		c.removeBuiltin(t, "custom")
		chat("after uninstall")
	})
	test("upgrade", func(t *testing.T, c archiveClient) {
		const id = "acme.e2e-upstream"
		first := c.install(t, "acme-0.1.0", "acme-e2e", id, 201)
		if first.Version != "0.1.0" {
			t.Fatal(first.Version)
		}
		var account struct{ ID string }
		c.request(t, "POST", "/api/upstreams", []byte(`{"kind":"acme-e2e","name":"Acme E2E Account","hue":160,"enabled":true,
   "proxy_fallback_list":[{"id":"direct_fetch"}],"config":{"baseUrl":"https://acme-e2e.example.com/v1","apiKey":"sk-acme-e2e"},
   "manual_models":[{"upstreamModelId":"acme-chat-1","endpoints":{"openaiChatCompletions":{}}}]}`), 201, "", &account)
		if account.ID == "" {
			t.Fatal("missing upstream ID")
		}
		c.chat(t, "acme-chat-1", "hello", "https://acme-e2e.example.com/v1/chat/completions", "chatcmpl-acme-1", "hello from third-party", false)
		next := c.install(t, "acme-0.2.0", "acme-e2e", id, 200)
		if next.Version != "0.2.0" || len(next.InUse) != 1 {
			t.Fatalf("upgrade: %+v", next)
		}
		use := next.InUse[0]
		if use.ContributionType != "upstream" || use.ContributionID != "acme-e2e" || use.ResourceID != account.ID {
			t.Fatalf("upstream %q: %+v", account.ID, use)
		}
	})
}
