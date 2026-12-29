package server

import (
	"bufio"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/app"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/scheduled"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

type failedRefresh struct{ driver.Connector }

func (failedRefresh) Connect(context.Context) (driver.Conn, error) {
	return nil, errors.New("scheduled")
}

type lifecycleListener struct {
	net.Listener
	addr net.Addr
}

func (l lifecycleListener) Addr() net.Addr { return l.addr }

func TestLifecycle(t *testing.T) {
	testvec.RunFile(t, "testdata/vectors/lifecycle.json", testvec.Options{}, runLifecycle)
}

func runLifecycle(c *testvec.Case) {
	env, _ := c.Raw.Object("env")
	fail, _ := c.Raw.String("fail")
	sig, _ := c.Raw.String("signal")
	var trace [][]any
	log := func(name string, args ...any) { trace = append(trace, append([]any{name}, args...)) }
	failure := func(step string) error {
		if step == fail {
			return errors.New(step)
		}
		return nil
	}
	f, p := newPlatformFactories(), newNodeProcess()
	p.lookup = env.String
	f.files = func(string) (*FsFileStore, error) { return NewFsFileStore(c.TempDir()) }
	f.open = func(string) (*sql.DB, error) {
		if err := failure("createNodeSqliteDatabase"); err != nil {
			return nil, err
		}
		return sql.OpenDB(failedRefresh{}), nil
	}
	p.migrate = func(context.Context, *sql.DB, fs.FS) error { return failure("applyMigrations") }
	p.load = func(context.Context, *app.App, *repo.Repo, platform.FileStore) error {
		return failure("loadAllEnabled")
	}
	p.webDir = func(map[string]string) string { return "nodeWebDistDir" }
	var sweep func() error
	p.start = func(run func() error) { sweep = run }
	// Decorate the factories in place so the trace follows the calls made by runNode.
	watch := func(ptr any, name string) {
		slot := reflect.ValueOf(ptr).Elem()
		fn := reflect.ValueOf(slot.Interface())
		slot.Set(reflect.MakeFunc(fn.Type(), func(in []reflect.Value) []reflect.Value {
			switch name {
			case "initRuntimeKind", "FsFileStore", "createNodeSqliteDatabase":
				log(name, in[0].String())
			default:
				log(name)
			}
			if fn.Type().IsVariadic() {
				return fn.CallSlice(in)
			}
			return fn.Call(in)
		}))
	}
	watch(&f.env, "initEnv")
	watch(&f.kind, "initRuntimeKind")
	watch(&f.compare, "initTimingSafeEqual")
	watch(&f.external, "createNodeExternalResourceFetcher")
	watch(&f.setExternal, "initExternalResourceFetcher")
	watch(&f.fetch, "initFetch")
	watch(&f.encoders, "initHttpContentEncoders")
	watch(&f.files, "FsFileStore")
	watch(&f.setFiles, "initFileStore")
	watch(&f.dial, "initSocketDial")
	watch(&f.open, "createNodeSqliteDatabase")
	watch(&f.cache, "SqliteImageCacheStore")
	watch(&f.setCache, "initImageCacheStore")
	watch(&f.images, "createSharpImageProcessor")
	watch(&f.store, "FileDumpStore")
	watch(&f.setStore, "initDumpStore")
	watch(&f.broker, "EventTargetChannelBroker")
	watch(&f.setBroker, "initDumpBroker")
	watch(&p.migrate, "applyMigrations")
	watch(&p.repository, "SqlRepo")
	watch(&p.setRepo, "initRepo")
	watch(&p.sdkDir, "nodePluginSdkDistDir")
	watch(&p.assets, "createNodePluginSdkAssetStore")
	watch(&p.loader, "createNodePluginServerLoader")
	watch(&p.setLoader, "initPluginServerLoader")
	watch(&p.app, "createApp")
	watch(&p.load, "loadAllEnabled")
	watch(&p.webDir, "nodeWebDistDir")
	watch(&p.start, "startScheduledMaintenance")
	var background platform.BackgroundScheduler
	p.resolvers = func() gwruntime.Resolvers {
		rs := nodeResolvers()
		background = rs.Background(nil)
		if background != nil {
			log("initBackgroundSchedulerResolver")
		}
		if rs.Upgrade != nil {
			log("initWebSocketUpgradeResolver")
		}
		return rs
	}
	resolve := p.bindings
	p.bindings = func(b *gwruntime.Bindings) func(*http.Request) *gwruntime.Bindings {
		get := resolve(b)
		first := get(nil)
		v := reflect.ValueOf(first).Elem()
		var keys []string
		for i := 0; i < v.NumField(); i++ {
			if v.Field(i).IsZero() {
				continue
			}
			key := v.Type().Field(i).Name
			key = strings.ReplaceAll(key, "SDK", "Sdk")
			keys = append(keys, strings.ToLower(key[:1])+key[1:])
		}
		log("initGatewayRuntimeBindingsResolver", keys, first == get(nil))
		return get
	}
	p.temp = func(dir, prefix string) (string, error) {
		log("mkdtempSync", filepath.Join(dir, prefix))
		return "mkdtempSync", failure("mkdtempSync")
	}
	names := map[os.Signal]string{os.Interrupt: "SIGINT", syscall.SIGTERM: "SIGTERM"}
	p.shutdown = func(clean func(os.Signal) error, watched ...os.Signal) func() error {
		log("once", "exit")
		for _, s := range watched {
			log("once", names[s])
		}
		return func() error {
			if sig == "exit" {
				return clean(nil)
			}
			for _, s := range watched {
				if names[s] == sig {
					return clean(s)
				}
			}
			return nil
		}
	}
	p.remove = func(path string) error {
		log("rmSync", path, jsonx.NewObject(jsonx.M("recursive", true), jsonx.M("force", true)))
		return failure("rmSync")
	}
	p.resend = func(s os.Signal) error { log("kill", 1, names[s]); return nil }
	p.handler = func(g http.Handler, dir string) (http.Handler, error) {
		if _, ok := g.(*app.App); !ok {
			c.Fatalf("gateway %T", g)
		}
		log("createNodeFetchHandler", "gateway", jsonx.NewObject(jsonx.M("distDir", dir)))
		return NewNodeFetchHandler(g, dir)
	}
	p.server = func(h gwruntime.Handler, host string) *HTTPServer {
		log("createNodeHttpServer", jsonx.NewObject(jsonx.M("fetch", "createNodeFetchHandler"), jsonx.M("hostname", host)))
		return NewHTTPServer(h, host)
	}
	p.listen = func(_, address string) (net.Listener, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		n, err := strconv.Atoi(port)
		if err != nil {
			return nil, err
		}
		log("listen", n, host)
		l := lifecycleListener{}
		if a, ok := c.Raw.Object("address"); ok {
			num, _ := a.Number("port")
			l.addr = &net.TCPAddr{Port: int(num.Float64())}
		} else if path, ok := c.Raw.String("address"); ok {
			l.addr = &net.UnixAddr{Name: path}
		}
		return l, nil
	}
	var out strings.Builder
	p.stdout = &out
	p.serve = func(*HTTPServer, net.Listener) error {
		log("stdout", strings.TrimSuffix(out.String(), "\n"))
		return sweep()
	}
	p.run = func(ctx context.Context, r *scheduled.Runner, loc *string, s platform.BackgroundScheduler) error {
		log("runScheduledMaintenance", *loc)
		if fail == "background" {
			captureBackground(c, ctx, r, loc, background, s, log)
		}
		return nil
	}
	err := runNode(f, p)
	result := jsonx.NewObject()
	if err != nil && strings.HasPrefix(err.Error(), "FATAL:") {
		log("stderr", err.Error())
		result.Set("trace", trace)
		result.Set("exit", 1)
	} else {
		result.Set("trace", trace)
		if err != nil {
			result.Set("error", err.Error())
		}
	}
	c.Check(result, nil)
}

func captureBackground(c *testvec.Case, ctx context.Context, r *scheduled.Runner, loc *string, request, maintenance platform.BackgroundScheduler, log func(string, ...any)) {
	wr, err := os.CreateTemp(c.TempDir(), "stderr")
	if err != nil {
		c.Fatal(err)
	}
	defer wr.Close()
	prev := os.Stderr
	os.Stderr = wr
	defer func() { os.Stderr = prev }()
	wait := func(s platform.BackgroundScheduler) platform.BackgroundScheduler {
		return func(work func()) {
			done := make(chan struct{})
			s(func() { defer close(done); work() })
			<-done
		}
	}
	gwruntime.RunBackground(ctx, wait(request), func(context.Context) error { return errors.New("request") })
	if err := r.ScheduleModelsCacheRefreshes(ctx, loc, wait(maintenance), func(context.Context, string, func(context.Context) error) error {
		c.Error("unexpected refresh")
		return nil
	}); err != nil {
		c.Fatal(err)
	}
	if _, err := wr.Seek(0, 0); err != nil {
		c.Fatal(err)
	}
	lines := bufio.NewScanner(wr)
	for lines.Scan() {
		prefix, message, _ := strings.Cut(lines.Text(), "] ")
		log("stderr", prefix+"]", message)
	}
	if err := lines.Err(); err != nil {
		c.Fatal(err)
	}
}
