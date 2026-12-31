//go:build integration

package app_test

import (
	"archive/zip"
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
)

// FLOWAY_TEST_SDK_NODE_MODULES points to an offline installation of the pinned SDK.
func buildEpochArchives(t *testing.T, modules string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.Symlink(modules, filepath.Join(root, "node_modules")); err != nil {
		t.Fatal(err)
	}
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), filepath.Join(modules, ".bin", "floway-plugin"), args...)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + root, "TMPDIR=" + root}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("floway-plugin %v: %v\n%s", args, err, out)
		}
	}
	build := func(dir, name string) {
		t.Helper()
		run(dir, "build")
		file := name + ".flwplg"
		run(dir, "check", filepath.Join("dist", file))
		if err := os.Rename(filepath.Join(dir, "dist", file), filepath.Join(root, file)); err != nil {
			t.Fatal(err)
		}
	}
	for _, v := range []string{"0.1.0", "0.2.0"} {
		run(root, "init", v, "--id", "acme.e2e-upstream", "--kind", "acme-e2e", "--version", v, "--name", "Acme", "--display-name", "Acme")
		build(filepath.Join(root, v), "acme.e2e-upstream-"+v)
	}
	for name, source := range map[string]string{
		"floway.plugin.ts": `export default {
  id: 'acme.probe', name: {en:'Catalog probe','zh-Hans':'目录'}, version:'1.0.0',
  server:{entry:'./server.ts'},
  contributions:{
    controlRoutes:{auth:'admin'},
    customModelMetadata:{},
    modelsCatalog:{transforms:[{id:'acme.probe:visit'}],formatters:[{id:'acme.probe:summary'}]},
    pipelineStages:[{id:'acme.probe:trace',anchor:'before-read-body',routes:['openaiChatCompletions']}],
    scheduledJobs:[{id:'acme.probe:refresh',intervalMs:60000}]
  }
}
`,
		"server.ts": `import {Hono} from 'hono'
import {defineStep} from '@floway-dev/pipeline'
export function setup(ctx) {
  ctx.registerCustomModelMetadata(entries => entries.map(({model, rawItem}) => ({
    ...model, publicModelId: rawItem.alias
  })))
  let attempts = 0
  ctx.registerPipelineStage('acme.probe:trace',defineStep({
    name:'trace',
    execute(request,scope) {
      attempts++
      return scope.next(request)
    }
  }))
  const app = new Hono()
  app.get('/state', async c => c.json({id:ctx.pluginId, attempts, refreshed:(await ctx.kv.get('refresh'))?.value, visit:await ctx.kv.get('visit')}))
  ctx.registerControlRoutes(app)
  ctx.registerScheduledJob('acme.probe:refresh',async job => {await job.kv.set('refresh',true)})
  ctx.registerModelsTransform('acme.probe:visit',async (entries,req)=>{
    await req.kv.set('visit',req.url.pathname)
    return entries
  })
  ctx.registerModelsFormatter('acme.probe:summary',{
    match:req=>req.url.searchParams.get('format')==='summary',
    format:(entries,req)=>Response.json({id:req.pluginId,models:entries.map(entry => entry.model.id)})
  })
}
`,
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
	}
	build(root, "acme.probe-1.0.0")
	return root
}

func TestEpochArchives(t *testing.T) {
	var dir string
	if modules := os.Getenv("FLOWAY_TEST_SDK_NODE_MODULES"); modules != "" {
		dir = buildEpochArchives(t, modules)
	} else {
		dir = archiveDirectory(t, "FLOWAY_TEST_EPOCH2_DIR")
	}
	test := archiveTests(t, dir)
	test("contract", func(t *testing.T, c archiveClient) {
		// A current schema isolates the epoch check from the earlier schema check.
		var buf bytes.Buffer
		w := zip.NewWriter(&buf)
		for name, source := range map[string]string{
			"manifest.json": `{"schemaVersion":2,"hostCompat":{"hostContractEpoch":1},"id":"acme.old","version":"1","name":"Old","contributions":{},"server":{"entry":"s.mjs"},"web":{"entry":"w.mjs"}}`,
			"s.mjs":         "export default () => ({setup(){throw new Error('unexpected setup')}})",
			"w.mjs":         "export default () => ({setup(){}})",
		} {
			entry, err := w.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = entry.Write([]byte(source)); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		var r archiveReport
		c.request(t, "POST", "/api/plugins", buf.Bytes(), 201, "", &r)
		if r.ID != "acme.old" || r.Status != "incompatible" || r.ServerStatus != "incompatible" || r.WebStatus != "incompatible" || len(r.Diagnostics) != 2 {
			t.Fatalf("%+v", r)
		}
		for i, side := range []string{"web", "server"} {
			want := archiveDiagnostic{Side: side, Severity: "error", Code: "CONTRACT_EPOCH_MISMATCH",
				Message: "Plugin targets host contract epoch 1, but host requires epoch 2."}
			if r.Diagnostics[i] != want {
				t.Fatalf("%+v", r.Diagnostics)
			}
		}
	})
	test("contributions", func(t *testing.T, c archiveClient) {
		r := c.upload(t, "acme.probe-1.0.0", 201)
		r.checkActive(t, "acme.probe", "not-provided", 0)
		if r.Name != "Catalog probe" || r.Version != "1.0.0" {
			t.Fatalf("%+v", r)
		}
		c.request(t, "POST", "/api/upstreams", []byte(`{"kind":"custom","name":"Catalog","hue":210,"enabled":true,
   "proxy_fallback_list":[{"id":"direct_fetch"}],"config":{"baseUrl":"https://plugin-custom.example.com","apiKey":"sk-plugin-custom",
   "endpoints":{"openaiChatCompletions":{}},"ingressHeadersRules":[],"modelsFetch":{"enabled":true,"authStyle":"bearer","endpoint":"/v1/models"},
   "metadataProviders":["acme.probe"]}}`), 201, `{"url":"https://plugin-custom.example.com/v1/models","body":{"data":[{"id":"gpt-plugin-test","alias":"probe-chat"}]}}`, nil)
		var summary struct {
			ID     string
			Models []string
		}
		c.request(t, "GET", "/v1/models?format=summary", nil, 200, "", &summary)
		if summary.ID != "acme.probe" || len(summary.Models) != 1 || summary.Models[0] != "probe-chat" {
			t.Fatal(summary)
		}
		if err := c.ScheduledJobs.RunJob(t.Context(), "acme.probe", "acme.probe:refresh", nil, plugins.FromRepo(c.options.Repo), c.files); err != nil {
			t.Fatal(err)
		}
		c.request(t, "POST", "/v1/chat/completions", []byte("{"), 400, "", nil)
		c.chat(t, "probe-chat", "ping", "https://plugin-custom.example.com/v1/chat/completions", "chatcmpl-plugin-1", "hello from plugin", true)
		var state struct {
			Attempts  int
			Refreshed bool
			ID        string
			Visit     struct {
				Value   string
				Version int
			}
		}
		c.request(t, "GET", "/api/plugins/acme.probe/ext/state", nil, 200, "", &state)
		if !state.Refreshed || state.Attempts != 2 || state.ID != "acme.probe" || state.Visit.Value != "/v1/models" || state.Visit.Version != 1 {
			t.Fatal(state)
		}
	})
	test("upgrade", func(t *testing.T, c archiveClient) {
		const id = "acme.e2e-upstream"
		const kind = id + ":acme-e2e"
		first := c.install(t, "acme.e2e-upstream-0.1.0", kind, id, 201)
		if first.Version != "0.1.0" {
			t.Fatal(first.Version)
		}
		var account struct{ ID string }
		c.request(t, "POST", "/api/upstreams", []byte(`{"kind":"acme.e2e-upstream:acme-e2e","name":"Acme E2E Account","hue":160,"enabled":true,
   "proxy_fallback_list":[{"id":"direct_fetch"}],"config":{"baseUrl":"https://acme-e2e.example.com/v1","apiKey":"sk-acme-e2e"},
   "manual_models":[{"upstreamModelId":"acme-chat-1","endpoints":{"openaiChatCompletions":{}}}]}`), 201, "", &account)
		if account.ID == "" {
			t.Fatal("missing upstream ID")
		}
		c.chat(t, "acme-chat-1", "hello", "https://acme-e2e.example.com/v1/chat/completions", "chatcmpl-acme-1", "hello from third-party", false)
		next := c.install(t, "acme.e2e-upstream-0.2.0", kind, id, 200, account.ID)
		if next.Version != "0.2.0" {
			t.Fatalf("upgrade: %+v", next)
		}
		c.chat(t, "acme-chat-1", "after upgrade", "https://acme-e2e.example.com/v1/chat/completions", "chatcmpl-acme-2", "upgraded response", true)
	})
}
