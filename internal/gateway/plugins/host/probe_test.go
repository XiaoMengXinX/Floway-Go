package host

import (
	"context"
	"fmt"
	"io"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	gw "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/azure"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/chatgpt"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/claudecode"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/copilot"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/custom"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/kimicode"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/ollama"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/vertex"
)

func TestProbe(t *testing.T) {
	platform.InitEnv(func(name string) (string, bool) { return "production", name == "NODE_ENV" })
	platform.InitRuntimeKind(platform.RuntimeNode)
	var trace *jsonx.Array
	platform.InitFetch(func(ctx context.Context, url string, opts httpx.FetchInit) (*httpx.Response, error) {
		if opts.Method != "POST" || url != "https://plain.test/x" {
			return nil, fmt.Errorf("Unexpected fetch: %s %s", opts.Method, url)
		}
		body, err := httpx.ReadReplayableBody(ctx, opts.Body)
		if err != nil {
			return nil, err
		}
		h := jsonx.NewArray()
		for _, line := range opts.Headers {
			h.Append(jsonx.NewArray(line.Name, line.Value))
		}
		trace.Append(object("url", url, "method", opts.Method, "headers", h, "body", string(body)))
		return &httpx.Response{Status: 202, Headers: httpx.NewHeaders([]httpx.HeaderLine{{Name: "x-r", Value: "v"}}), Body: io.NopCloser(strings.NewReader("plain"))}, nil
	}, platform.FetchOptions{})
	db, err := sqldb.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = migrations.Apply(t.Context(), db, migrations.Files); err != nil {
		t.Fatal(err)
	}
	repository := repo.New(db, repo.Options{})
	repo.Init(repository)
	defer repo.Init(nil)
	data, err := os.ReadFile("../testdata/plugins/probe.flwplg")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repository.Plugins.Insert(t.Context(), &repo.Plugin{ID: "acme.probe", Name: "Probe", Version: "1.0.0", Enabled: true, SHA256: platform.SHA256Hex(data), ArchiveKey: "probe.flwplg", CreatedAt: "2026-01-01T00:00:00.000Z", UpdatedAt: "2026-01-01T00:00:00.000Z", ManifestJSON: "{}"}); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadFile("../../app/testdata/vectors/BUILTIN_UPSTREAM_REGISTRATIONS.json")
	if err != nil {
		t.Fatal(err)
	}
	v, err := jsonx.Parse(string(entries))
	if err != nil {
		t.Fatal(err)
	}
	var builtins []*core.Registration
	available := map[string]*core.Registration{}
	for _, r := range []*core.Registration{custom.Registration, azure.Registration, vertex.Registration, kimicode.Registration, ollama.Registration, chatgpt.Registration, claudecode.Registration, copilot.Registration} {
		available[r.Kind] = r
	}
	for _, item := range asArray(asObject(asArray(v).At(0)).Field("result")).All() {
		kind := str(asObject(item).Field("kind"))
		r := available[kind]
		if r == nil {
			t.Fatalf("missing builtin %s", kind)
		}
		builtins = append(builtins, r)
	}
	old, err := core.Registry.ReplaceAllBuiltinsForTesting(builtins)
	if err != nil {
		t.Fatal(err)
	}
	defer core.Registry.ReplaceAllBuiltinsForTesting(old)
	reg := loadFixture(t, "probe")
	if _, err := core.Registry.SetPluginOverlay("acme.probe", []*core.Registration{reg.Runtime}); err != nil {
		t.Fatal(err)
	}
	handler := reg.CreateRoutes(cp.RouteDeps{})
	for _, group := range []string{"host", "platform", "language"} {
		testvec.RunFile(t, "../testdata/vectors/"+group+"Cases.json", testvec.Options{}, func(c *testvec.Case) {
			name, _ := c.Raw.String("name")
			w := httptest.NewRecorder()
			request := httptest.NewRequest("GET", "http://gw.test/run/"+group+"/"+url.PathEscape(name), nil)
			trace = jsonx.NewArray()
			handler.ServeHTTP(w, request.WithContext(WithBindings(request.Context(), &gw.Bindings{Repo: repository})))
			if want, ok := c.Raw.Array("trace"); ok && !jsonx.Equal(want, trace) {
				c.Errorf("fetch trace: %s", testvec.Diff(want, trace))
			}
			response, err := jsonx.Parse(w.Body.String())
			if err != nil {
				c.Fatal(w.Body.String())
			}
			actual := asObject(response)
			if !actual.Has("result") {
				c.Fatalf("%s", w.Body.String())
			}
			want := c.Raw.Field("result")
			got := actual.Field("result")
			if !jsonx.Equal(want, got) {
				b, _ := jsonx.Encode(want)
				c.Errorf("%s got %s want %s", strings.TrimSpace(name), w.Body.String(), b)
			}
		})
	}
}
