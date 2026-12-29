package cptest

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"sync"
	"sync/atomic"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/routing"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	gwruntime "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
)

// Scenario owns the state shared by all steps of one route vector.
// Pass Now, UUID, Random, Token and NotifyDisabled directly as callbacks.
// Trace and Log record one argument list per call. Before is installed on Repo.
type Scenario struct {
	DB        *sql.DB
	Repo      *repo.Repo
	Resolvers gwruntime.Resolvers
	Bindings  *gwruntime.Bindings
	Mux       *routing.Mux
	Registry  cp.Registry
	Fetch     httpx.Fetcher
	Token     func() string
	Stream    func(http.Handler, *http.Request, *j.Array) *http.Response
	Overlay   func(j.Value) error

	c                        *testvec.Case
	actors, faults           *j.Object
	now                      atomic.Int64
	hookMu, mu               sync.Mutex
	hooks                    map[string]*j.Object
	random, uuids, exchanges []j.Value
	trace, logs, output      *j.Array
	background               []func()
	tokens                   map[string]string
}

var platformMu sync.Mutex

func fixture(c *testvec.Case, name string) *j.Object {
	data, err := os.ReadFile("../testdata/" + name + ".json")
	if err != nil {
		c.Fatal(err)
	}
	v, err := j.Parse(string(data))
	if err != nil {
		c.Fatal(err)
	}
	return v.(*j.Object)
}

// New prepares a migrated database, platform mocks and the common routes.
// Register the package's handlers on s.Mux, then call s.Run(c). Use
// testvec.RunWith with cptest.Markers for function vectors in the same suite.
// Platform capabilities are process-wide, so scenarios run serially.
func New(c *testvec.Case) *Scenario {
	c.Helper()
	platformMu.Lock()
	c.Cleanup(platformMu.Unlock)
	base := fixture(c, "base")
	s := &Scenario{DB: openDB(c), c: c, hooks: map[string]*j.Object{}, tokens: map[string]string{}, Token: shared.GenerateAPIKeyToken}
	s.actors, _ = base.Object("actors")
	s.faults, _ = c.Raw.Object("faults")
	hooks, _ := c.Raw.Array("hooks")
	for _, value := range hooks.All() {
		hook := value.(*j.Object)
		s.hooks[hook.Field("on").(string)] = hook
	}
	now, _ := base.Number("now")
	s.now.Store(int64(now.Float64()))
	if c.Raw.Field("fixedTokens") == true {
		s.Token = func() string { return "<api-key-token-1>" }
	}
	env, _ := base.Object("env")
	extra, _ := c.Raw.Object("env")
	env.Assign(extra)
	platform.InitEnv(env.String)
	platform.InitRuntimeKind(platform.RuntimeNode)
	platform.InitSocketDial(blockedSocket{s})
	s.Fetch = s.fetch
	platform.InitFetch(s.Fetch, platform.FetchOptions{})
	files := &fileStore{items: map[string][]byte{}}
	rawFiles, _ := c.Raw.Object("files")
	for key, v := range rawFiles.All() {
		files.items[key] = c.Decode(v).([]byte)
	}
	platform.InitFileStore(files)
	s.Repo = repo.New(s.DB, repo.Options{Now: func() time.Time { return time.UnixMilli(s.Now()) }, Random: s, Before: s.Before, FileStore: files})
	if c.Raw.Field("bare") != true {
		rows, _ := base.Array("rows")
		s.insert(rows)
	}
	if name, ok := c.Raw.String("fixture"); ok {
		rows, _ := fixture(c, name).Array("rows")
		s.insert(rows)
	}
	rows, _ := c.Raw.Array("rows")
	s.insert(rows)
	if err := s.exec(c.Context(), c.Raw); err != nil {
		c.Fatal(err)
	}
	s.Bindings = &gwruntime.Bindings{Repo: s.Repo, FileStore: files}
	if c.Raw.Has("assets") {
		s.Bindings.PluginSDKAssets = s
	}
	s.Resolvers = gwruntime.Resolvers{
		Bindings:   func(*http.Request) *gwruntime.Bindings { return s.Bindings },
		Background: func(*http.Request) platform.BackgroundScheduler { return s.Schedule },
	}
	s.Mux = routing.New(routing.Options{
		Repo: s.Repo, Now: s.Now, NoColor: env.Has("NO_COLOR"),
		LogError: func(err error) { s.Log(err) },
		Output: func(line string) {
			if c.Raw.Field("output") == true {
				s.output.Append(j.NewArray(line))
			}
		},
	})
	s.reset(c.Raw)
	s.initRegistry()
	return s
}

func (s *Scenario) reset(step *j.Object) {
	s.trace = j.NewArray()
	s.logs = j.NewArray()
	s.output = j.NewArray()
	random, _ := step.Array("random")
	s.random = random.Items()
	ids, _ := step.Array("uuids")
	s.uuids = ids.Items()
	exchanges, _ := step.Array("exchanges")
	s.exchanges = exchanges.Items()
	if n, ok := step.Number("now"); ok {
		s.now.Store(int64(n.Float64()))
	}
}

func (s *Scenario) Now() int64 { return s.now.Load() }
func (s *Scenario) UUID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.uuids) == 0 {
		s.c.Error("unexpected UUID request")
		return ""
	}
	id := s.uuids[0].(string)
	s.uuids = s.uuids[1:]
	return id
}
func (s *Scenario) Random(p []byte) error { _, err := s.Read(p); return err }
func (s *Scenario) Read(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.random) == 0 {
		return 0, fmt.Errorf("unexpected request for %d random bytes", len(p))
	}
	data, err := hex.DecodeString(s.random[0].(string))
	if err != nil {
		return 0, err
	}
	if len(data) != len(p) {
		return 0, fmt.Errorf("requested %d random bytes, want %d", len(p), len(data))
	}
	s.random = s.random[1:]
	return copy(p, data), nil
}

func (s *Scenario) Trace(args ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.trace.Append(j.NewArray(args...))
}
func (s *Scenario) Log(args ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, v := range args {
		if err, ok := v.(error); ok {
			var sqlite *sqldb.Error
			if errors.As(err, &sqlite) {
				err = testvec.WithErrorFields(err, j.M("sqlite", true))
			}
			args[i] = testvec.ErrorOf(err)
		}
	}
	s.logs.Append(j.NewArray(args...))
}

func (s *Scenario) NotifyDisabled(ctx context.Context, key, where string) {
	s.Trace("broker.closeChannel", key, dump.DumpDisabledReason)
	if err := s.Before(ctx, "broker.closeChannel"); err != nil {
		s.Log("[dump] closeChannel failed during "+where, key, err)
	}
}

// BeforeCheck queues fixture synchronization before comparing a step's trace.
func (s *Scenario) BeforeCheck(wait func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.background = append(s.background, wait)
}

func (s *Scenario) Schedule(work func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.trace.Append(j.NewArray("background"))
	s.background = append(s.background, work)
}

var apiToken = regexp.MustCompile(`sk-[A-Za-z0-9]{20}T3BlbkFJ[A-Za-z0-9]{20}`)

func (s *Scenario) normalize(text string) string {
	return apiToken.ReplaceAllStringFunc(text, func(key string) string {
		if _, ok := s.tokens[key]; !ok {
			s.tokens[key] = fmt.Sprintf("<api-key-token-%d>", len(s.tokens)+1)
		}
		return s.tokens[key]
	})
}
