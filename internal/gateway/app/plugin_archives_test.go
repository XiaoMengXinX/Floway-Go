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

type archiveDiagnostic struct {
	Side, Severity, Code, Message, Detail string
}

type archiveReport struct {
	Name     string
	Manifest *struct {
		SchemaVersion int
		HostCompat    struct{ HostContractEpoch int }
	}
	ID, Status, ServerStatus, WebStatus, Version string
	Diagnostics                                  []archiveDiagnostic
	InUse                                        []struct{ ContributionType, ContributionID, ResourceID string }
}

func (r archiveReport) checkActive(t *testing.T, id, web string, uses int) {
	t.Helper()
	if r.Manifest == nil || r.Manifest.SchemaVersion != 2 || r.Manifest.HostCompat.HostContractEpoch != 2 {
		t.Fatalf("%s: unexpected manifest %+v", id, r.Manifest)
	}
	if r.ID != id || r.Status != "active" || r.ServerStatus != "active" || r.WebStatus != web ||
		r.Diagnostics == nil || len(r.Diagnostics) != 0 || r.InUse == nil || len(r.InUse) != uses {
		t.Fatalf("%s: unexpected report %+v", id, r)
	}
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
		stream := rec.Body.String()
		if !strings.Contains(rec.Header().Get("Content-Type"), "text/event-stream") ||
			!strings.Contains(stream, content) || !strings.Contains(stream, `"finish_reason":"stop"`) ||
			!strings.Contains(stream, "data: [DONE]") || strings.Contains(stream, `"error":`) {
			t.Fatalf("unexpected stream: %s", rec.Body.String())
		}
	} else if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
}

func (c archiveClient) upload(t *testing.T, name string, status int) archiveReport {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(c.dir, name+".flwplg"))
	if err != nil {
		t.Fatal(err)
	}
	var report archiveReport
	c.request(t, "POST", "/api/plugins", data, status, "", &report)
	return report
}

func (c archiveClient) install(t *testing.T, name, kind, id string, status int, inUse ...string) archiveReport {
	t.Helper()
	report := c.upload(t, name, status)
	report.checkActive(t, id, "compatible", len(inUse))
	if owner, ok := core.Registry.PluginOwner(kind); !ok || owner != id {
		t.Fatalf("%s owner %q, report %+v", kind, owner, report)
	}
	for i, id := range inUse {
		if report.InUse[i].ContributionType != "upstream" || report.InUse[i].ResourceID != id || report.InUse[i].ContributionID != kind {
			t.Fatal(report.InUse)
		}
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
func archiveDirectory(t *testing.T, env string) string {
	t.Helper()
	dir := os.Getenv(env)
	if dir == "" {
		t.Skipf("set %s to the SDK archive fixture directory", env)
	}
	return dir
}

func archiveTests(t *testing.T, dir string) func(string, func(*testing.T, archiveClient)) {
	initPluginTestPlatform()
	return func(name string, run func(*testing.T, archiveClient)) {
		t.Run(name, func(t *testing.T) {
			platform.InitFetch(newPluginExchanges(j.NewObject()).Fetch, platform.FetchOptions{})
			run(t, archiveClient{newPluginFixture(t, j.NewArray()), dir})
		})
	}
}

var builtinKinds = []string{"azure", "chatgpt", "claude-code", "copilot", "custom", "kimi-code", "ollama", "vertex"}

func TestPluginArchives(t *testing.T) {
	test := archiveTests(t, archiveDirectory(t, "FLOWAY_TEST_PLUGIN_DIR"))
	for _, kind := range builtinKinds {
		test("builtin/"+kind, func(t *testing.T, c archiveClient) { c.legacy(t, "builtin/"+kind, "floway.builtin."+kind, kind) })
	}
	for _, version := range []string{"0.1.0", "0.2.0"} {
		test("acme-"+version, func(t *testing.T, c archiveClient) { c.legacy(t, "acme-"+version, "acme.e2e-upstream", "acme-e2e") })
	}
}

func (c archiveClient) legacy(t *testing.T, name, id, kind string) {
	t.Helper()
	report := c.upload(t, name, 201)
	if _, ok := core.Registry.PluginOwner(kind); ok || report.ID != id || report.Manifest != nil || report.InUse == nil || len(report.InUse) != 0 ||
		report.Status != "incompatible" || report.ServerStatus != "incompatible" || report.WebStatus != "not-provided" || len(report.Diagnostics) != 1 {
		t.Fatalf("%+v", report)
	}
	want := archiveDiagnostic{Side: "server", Severity: "error", Code: "UNSUPPORTED_MANIFEST_SCHEMA",
		Message: "Unsupported plugin manifest schemaVersion 1; host requires schemaVersion 2.", Detail: "schemaVersion=1"}
	if report.Diagnostics[0] != want {
		t.Fatalf("%+v", report.Diagnostics)
	}
}

func TestBuiltinArchives(t *testing.T) {
	test := archiveTests(t, archiveDirectory(t, "FLOWAY_TEST_EPOCH2_BUILTIN_DIR"))
	for _, kind := range builtinKinds {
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
}
