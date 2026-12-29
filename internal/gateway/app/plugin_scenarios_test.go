package app_test

import (
	"bytes"
	"crypto/subtle"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/app"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/server"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

const pluginData = "../plugins/testdata/"

func initPluginTestPlatform() {
	platform.InitEnv(func(k string) (string, bool) {
		switch k {
		case "NODE_ENV":
			return "production", true
		case "ADMIN_KEY":
			return "admin-secret", true
		}
		return "", false
	})
	platform.InitRuntimeKind(platform.RuntimeNode)
	platform.InitTimingSafeEqual(func(a, b []byte) bool { return subtle.ConstantTimeCompare(a, b) == 1 })
	platform.InitContentEncoders(server.NodeHTTPContentEncoders)
}

func TestPluginScenarios(t *testing.T) {
	initPluginTestPlatform()
	for _, name := range []string{"broken", "control", "pipelines"} {
		testvec.RunFile(t, pluginData+"vectors/"+name+".json", testvec.Options{}, runPluginScenario)
	}
}

type pluginFixture struct {
	*app.App
	options app.Options
	files   platform.FileStore
	clock   time.Time
	tasks   sync.WaitGroup
}

func newPluginFixture(t *testing.T, upstreams *j.Array) *pluginFixture {
	t.Helper()
	ctx := t.Context()
	db, err := sqldb.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err = migrations.Apply(ctx, db, migrations.Files); err != nil {
		t.Fatal(err)
	}

	seedPluginDB(t, db, upstreams)
	files, err := server.NewFsFileStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	platform.InitFileStore(files)
	loader, err := server.NewNodePluginServerLoader(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	plugins.InitPluginServerLoader(loader)
	t.Cleanup(plugins.ResetPluginServerLoaderForTesting)
	f := &pluginFixture{files: files, clock: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)}
	now := func() time.Time { return f.clock }
	store := repo.New(db, repo.Options{Now: now, FileStore: files})
	repo.Init(store)
	t.Cleanup(func() { repo.Init(nil) })
	bindings := &gwruntime.Bindings{Repo: store, FileStore: files, DumpStore: dump.NewFileDumpStore(db, files), DumpBroker: server.NewEventTargetChannelBroker(dump.DumpCodec)}
	// Plugin fixtures run with production pipeline assertions.
	f.options = app.Options{
		Now: now, Assertions: pipeline.AssertNever, Repo: store,
		PluginManagerOptions: plugins.PluginManagerOptions{Now: now},
		Resolvers: gwruntime.Resolvers{
			Bindings:   func(*http.Request) *gwruntime.Bindings { return bindings },
			Background: func(*http.Request) platform.BackgroundScheduler { return f.tasks.Go },
		},
	}
	f.App, err = app.CreateApp(f.options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		f.tasks.Wait()
		if err := f.PluginManager.ResetForTesting(); err != nil {
			t.Error(err)
		}
		f.Close()
	})

	return f
}

func runPluginScenario(c *testvec.Case) {
	t := c.TB.(*testing.T)
	upstreams, _ := c.Raw.Array("upstreams")
	f := newPluginFixture(t, upstreams)
	for i, v := range testvec.Field[*j.Array](c, "steps").All() {
		f.clock = f.clock.Add(time.Second)
		step := v.(*j.Object)
		exchanges := newPluginExchanges(step)
		platform.InitFetch(exchanges.Fetch, platform.FetchOptions{})
		c.Logf("step %d: %v %v", i+1, step.Field("install"), step.Field("path"))
		func() {
			defer capturePluginLogs(c, step)()
			defer exchanges.Check(c)
			defer f.tasks.Wait()
			if step.Field("restart") == true {
				if err := f.PluginManager.ResetForTesting(); err != nil {
					c.Fatal(err)
				}
				f.Close()
				next, err := app.CreateApp(f.options)
				if err != nil {
					c.Fatal(err)
				}
				f.App = next
				reports, err := f.PluginManager.LoadAllEnabled(c.Context(), plugins.FromRepo(f.options.Repo), f.files)
				if err != nil {
					c.Fatal(err)
				}
				want, _ := step.Array("reports")
				if reports.Len() != want.Len() {
					c.Fatalf("got %d reports, want %d", reports.Len(), want.Len())
				}
				for n, w := range want.All() {
					got := j.NewObject()
					for k := range w.(*j.Object).All() {
						got.Set(k, reports.At(n).(*j.Object).Field(k))
					}
					c.Diff("restart report", w, got)
				}
				return
			}
			checkPluginResponse(c, step, f, pluginRequest(c, step))
		}()
	}
}

func pluginRequest(c *testvec.Case, s *j.Object) *http.Request {
	path, _ := s.String("path")
	method, _ := s.String("method")
	var body []byte
	var err error
	if install, ok := s.String("install"); ok {
		body, err = os.ReadFile(pluginData + "plugins/" + install + ".flwplg")
		if path == "" {
			path = "/api/plugins"
		}
	} else if v, ok := s.Get("json"); ok {
		body, err = j.Encode(v)
	} else if text, ok := s.String("body"); ok {
		body = []byte(text)
	}
	if err != nil {
		c.Fatal(err)
	}
	if method == "" && body != nil {
		method = "POST"
	}
	var source io.Reader
	if body != nil {
		source = bytes.NewReader(body)
	}
	r := httptest.NewRequestWithContext(c.Context(), method, "http://gw.test"+path, source)
	as, explicit := s.String("as")
	if !explicit && s.Has("install") {
		as = "admin"
	}
	switch as {
	case "admin":
		r.Header.Set("x-floway-admin-key", "admin-secret")
	case "key":
		r.Header.Set("Authorization", "Bearer raw-k_admin")
	case "alice":
		r.Header.Set("Authorization", "Bearer raw-k_alice")
	}
	if s.Has("json") {
		r.Header.Set("Content-Type", "application/json")
	}
	headers, _ := s.Array("headers")
	for _, v := range headers.All() {
		pair := v.(*j.Array)
		r.Header.Add(pair.At(0).(string), pair.At(1).(string))
	}
	return r
}
