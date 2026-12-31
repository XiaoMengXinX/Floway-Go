package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/app"
	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/scheduled"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

type listenOptions struct {
	port               float64
	hostname, location string
}

func readListenOptions() (listenOptions, error) {
	opts := listenOptions{
		port:     zodx.ToNumber(platform.EnvOr("PORT", "8788")),
		location: gwruntime.GetRuntimeLocation(),
		hostname: platform.EnvOr("HOST", "127.0.0.1"),
	}
	if platform.EnvOr("NODE_ENV", "") == "production" && platform.EnvOr("ADMIN_KEY", "") == "" {
		return opts, errors.New("FATAL: NODE_ENV=production requires ADMIN_KEY. Passwordless admin login is only allowed on dev instances.")
	}
	return opts, nil
}

func (o listenOptions) address() (string, error) {
	if o.port < 0 || o.port > 65535 || math.Trunc(o.port) != o.port {
		return "", fmt.Errorf("RangeError [ERR_SOCKET_BAD_PORT]: options.port should be >= 0 and < 65536. Received type number (%s).", jsonx.FormatFloat(o.port))
	}
	return net.JoinHostPort(o.hostname, strconv.Itoa(int(o.port))), nil
}

func listenError(o listenOptions, err error) error {
	switch {
	case errors.Is(err, syscall.EADDRINUSE):
		return fmt.Errorf("Error: listen EADDRINUSE: address already in use %s:%d", o.hostname, int(o.port))
	case errors.Is(err, syscall.EADDRNOTAVAIL):
		return fmt.Errorf("Error: listen EADDRNOTAVAIL: address not available %s", o.hostname)
	}
	if dns, ok := errors.AsType[*net.DNSError](err); ok && dns.IsNotFound {
		return fmt.Errorf("Error: getaddrinfo ENOTFOUND %s", o.hostname)
	}
	return err
}

func scheduleBackground(work func()) { go work() }

func cleanupPluginCache(dir string) error { return os.RemoveAll(dir) }

// Install handlers only for the lifetime of the cache. Restore the default
// signal action so the parent sees termination by the original signal.
func handleShutdown(clean func(os.Signal) error, watched ...os.Signal) func() error {
	signals := make(chan os.Signal, 1)
	stop := make(chan struct{})
	signal.Notify(signals, watched...)
	go func() {
		select {
		case <-stop:
			return
		case sig := <-signals:
			signal.Stop(signals)
			if err := clean(sig); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
		}
	}()
	return func() error {
		signal.Stop(signals)
		close(stop)
		return clean(nil)
	}
}

func resendSignal(sig os.Signal) error {
	signal.Reset(sig)
	return syscall.Kill(os.Getpid(), sig.(syscall.Signal))
}

func nodeTempDir() string {
	for _, key := range []string{"TMPDIR", "TMP", "TEMP"} {
		if dir := platform.EnvOr(key, ""); dir != "" {
			for len(dir) > 1 && strings.HasSuffix(dir, "/") {
				dir = strings.TrimSuffix(dir, "/")
			}
			return dir
		}
	}
	return "/tmp"
}

func startupError(err error) error {
	if e, ok := errors.AsType[*sqldb.Error](err); ok {
		return fmt.Errorf("Error: %s\n  code: 'ERR_SQLITE_ERROR',\n  errcode: %d,", e.Message, e.Code)
	}
	if e, ok := errors.AsType[*httpx.SystemError](err); ok {
		return fmt.Errorf("%s: %w", e.Name, err)
	}
	return err
}

// Run initializes the process-wide services and serves the gateway.
func Run() error { return runNode(newPlatformFactories(), newNodeProcess()) }

func runNode(f platformFactories, p nodeProcess) (err error) {
	defer func() { err = startupError(err) }()
	ctx := context.Background()
	resolvers := p.resolvers()
	node, err := bootstrapNodePlatform(f, p.lookup)
	if err != nil {
		return err
	}
	defer node.db.Close()
	opts, err := readListenOptions()
	if err != nil {
		return err
	}
	if err = p.migrate(ctx, node.db, migrations.Files); err != nil {
		return err
	}
	bindings := &node.bindings
	db := p.repository(node.db, repo.Options{FileStore: bindings.FileStore})
	p.setRepo(db)
	bindings.Repo = db
	bindings.PluginSDKAssets, err = p.assets(p.sdkDir(nil))
	if err != nil {
		return err
	}
	resolvers.Bindings = p.bindings(bindings)
	cache, err := p.temp(nodeTempDir(), "floway-plugins-")
	if err != nil {
		return err
	}
	stop := p.shutdown(func(sig os.Signal) error {
		if err := p.remove(cache); err != nil {
			return err
		}
		if sig != nil {
			return p.resend(sig)
		}
		return nil
	}, os.Interrupt, syscall.SIGTERM)
	defer func() {
		if e := stop(); e != nil {
			err = e
		}
	}()
	loader, err := p.loader(cache)
	if err != nil {
		return err
	}
	p.setLoader(loader)
	gateway, err := p.app(app.Options{Repo: db, Resolvers: resolvers})
	if err != nil {
		return err
	}
	defer gateway.Close()
	if err = p.load(ctx, gateway, db, bindings.FileStore); err != nil {
		return err
	}
	fetch, err := p.handler(gateway, p.webDir(nil))
	if err != nil {
		return err
	}
	runner := scheduled.New(db)
	runner.SetPluginJobs(gateway.PluginManager, gateway.ScheduledJobs, bindings.FileStore)
	p.start(func() error { return p.run(ctx, runner, &opts.location, scheduleBackground) })
	server := p.server(func(w http.ResponseWriter, r *http.Request) error {
		fetch.ServeHTTP(w, r)
		return nil
	}, opts.hostname)
	address, err := opts.address()
	if err != nil {
		return err
	}
	listener, err := p.listen("tcp", address)
	if err != nil {
		return listenError(opts, err)
	}
	port := int(opts.port)
	if addr, ok := listener.Addr().(*net.TCPAddr); ok {
		port = addr.Port
	}
	fmt.Fprintf(p.stdout, "Floway listening on http://localhost:%d\n", port)
	return p.serve(server, listener)
}

func nodeResolvers() gwruntime.Resolvers {
	return gwruntime.Resolvers{
		Background: func(*http.Request) platform.BackgroundScheduler { return scheduleBackground },
		Upgrade:    UpgradeNodeWebSocket,
	}
}

type nodeProcess struct {
	lookup     func(string) (string, bool)
	resolvers  func() gwruntime.Resolvers
	migrate    func(context.Context, *sql.DB, fs.FS) error
	repository func(*sql.DB, repo.Options) *repo.Repo
	setRepo    func(*repo.Repo)
	sdkDir     func(map[string]string) string
	assets     func(string) (*NodePluginSDKAssetStore, error)
	bindings   func(*gwruntime.Bindings) func(*http.Request) *gwruntime.Bindings
	temp       func(string, string) (string, error)
	shutdown   func(func(os.Signal) error, ...os.Signal) func() error
	remove     func(string) error
	resend     func(os.Signal) error
	loader     func(string) (*NodePluginServerLoader, error)
	setLoader  func(plugins.PluginServerLoader)
	app        func(app.Options) (*app.App, error)
	load       func(context.Context, *app.App, *repo.Repo, platform.FileStore) error
	webDir     func(map[string]string) string
	handler    func(http.Handler, string) (http.Handler, error)
	start      func(func() error)
	run        func(context.Context, *scheduled.Runner, *string, platform.BackgroundScheduler) error
	server     func(gwruntime.Handler, string) *HTTPServer
	listen     func(string, string) (net.Listener, error)
	stdout     io.Writer
	serve      func(*HTTPServer, net.Listener) error
}

func newNodeProcess() nodeProcess {
	return nodeProcess{
		lookup:     os.LookupEnv,
		resolvers:  nodeResolvers,
		migrate:    migrations.Apply,
		repository: repo.New,
		setRepo:    repo.Init,
		sdkDir:     NodePluginSDKDistDir,
		assets:     processSDKAssets,
		bindings: func(b *gwruntime.Bindings) func(*http.Request) *gwruntime.Bindings {
			return func(*http.Request) *gwruntime.Bindings { return b }
		},
		temp:      os.MkdirTemp,
		shutdown:  handleShutdown,
		remove:    cleanupPluginCache,
		resend:    resendSignal,
		loader:    NewNodePluginServerLoader,
		setLoader: plugins.InitPluginServerLoader,
		app:       app.CreateApp,
		load: func(ctx context.Context, a *app.App, db *repo.Repo, files platform.FileStore) error {
			_, err := a.PluginManager.LoadAllEnabled(ctx, plugins.FromRepo(db), files)
			return err
		},
		webDir:  NodeWebDistDir,
		handler: processWebHandler,
		start:   StartScheduledMaintenance,
		run: func(ctx context.Context, r *scheduled.Runner, loc *string, s platform.BackgroundScheduler) error {
			return r.RunScheduledMaintenance(ctx, loc, s, nil)
		},
		server: NewHTTPServer,
		listen: net.Listen,
		stdout: os.Stdout,
		serve:  (*HTTPServer).Serve,
	}
}
