package scheduled

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func arr(o *jsonx.Object, k string) *jsonx.Array  { v, _ := o.Array(k); return v }
func obj(o *jsonx.Object, k string) *jsonx.Object { v, _ := o.Object(k); return v }
func str(o *jsonx.Object, k string) string        { v, _ := o.String(k); return v }
func num(v any) int64                             { n, _ := jsonx.ReadSafeInteger(v); return n }
func object(pairs ...any) *jsonx.Object {
	o := jsonx.NewObject()
	for i := 0; i < len(pairs); i += 2 {
		o.Set(pairs[i].(string), pairs[i+1])
	}
	return o
}

func TestVectors(t *testing.T) {
	platform.InitFetch(mockFetch, platform.FetchOptions{})
	testvec.Run(t, testvec.Handlers{
		"constants": func(c *testvec.Case) {
			c.Check(map[string]int{"SWEEP_UNITS_PER_TICK": SweepUnitsPerTick, "MAX_FILES_RETIRED_PER_SWEEP_UNIT": MaxFilesRetiredPerSweepUnit}[str(c.Raw, "symbol")], nil)
		},
		"collectSpilledFiles": scenarioVector, "sweepExpirations": scenarioVector, "sweepUpstreamResponsesState": scenarioVector,
		"runScheduledMaintenance": scenarioVector, "runUpstreamScheduledTasks": scenarioVector, "scheduleModelsCacheRefreshes": scenarioVector,
	})
}

type scenario struct {
	ctx         context.Context
	raw         *jsonx.Object
	db          *sql.DB
	stores      *repo.Repo
	runner      *Runner
	files       *jsonx.Object
	location    *string
	jobs        []func()
	fired       map[int]bool
	calls       map[string]int
	mu          sync.Mutex
	trace, logs *jsonx.Array
}

func (s *scenario) record(name string, args ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row := jsonx.NewArray(name)
	row.Append(args...)
	s.trace.Append(row)
}
func (s *scenario) schedule(job func()) {
	s.record("scheduler")
	s.jobs = append(s.jobs, job)
}
func (s *scenario) withKind(ctx context.Context, kind string, run func(context.Context) error) error {
	s.record("enter", kind)
	defer s.record("leave", kind)
	return run(ctx)
}

func errorValue(err error) *jsonx.Object {
	o := object("name", testvec.ErrorName(err), "message", err.Error())
	if cause := errors.Unwrap(err); cause != nil {
		o.Set("cause", errorValue(cause))
	}
	if e, ok := err.(*catalog.AggregateError); ok {
		members := jsonx.NewArray()
		for _, v := range e.Errors {
			members.Append(errorValue(v))
		}
		o.Set("errors", members)
	}
	return o
}
func observedError(err error) error {
	if _, ok := err.(*catalog.AggregateError); ok {
		return testvec.WithErrorFields(err, jsonx.M("errors", errorValue(err).Field("errors")))
	}
	return err
}
func (s *scenario) log(args ...any) {
	if args[0] == "[scheduled-maintenance background]" {
		s.record("job.failed", errorValue(args[1].(error)))
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := len(args) - 1
	args[i] = testvec.ErrorOf(observedError(args[i].(error)))
	s.logs.Append(jsonx.NewArray(args...))
}

type scenarioKey struct{}

func mockFetch(ctx context.Context, url string, _ httpx.FetchInit) (*httpx.Response, error) {
	s := ctx.Value(scenarioKey{}).(*scenario)
	s.record("http", url)
	for _, v := range arr(s.raw, "http").All() {
		response := v.(*jsonx.Object)
		if str(response, "url") == url {
			return &httpx.Response{Status: 200, Headers: httpx.NewHeaders(nil), Body: io.NopCloser(strings.NewReader(str(response, "body")))}, nil
		}
	}
	return nil, fmt.Errorf("unexpected mock request %s", url)
}

func (s *scenario) registrations() []*core.Registration {
	var regs []*core.Registration
	for _, v := range arr(s.raw, "registrations").All() {
		spec := v.(*jsonx.Object)
		mode := shared.UpstreamCatalogMode(str(spec, "catalogMode"))
		if mode == "" {
			mode = shared.RemoteCatalog
		}
		reg := &core.Registration{Kind: str(spec, "kind"), CatalogMode: mode}
		// Stagger mock completions in virtual time to make entropy consumption deterministic.
		reg.GetModels = func(ctx context.Context, u *shared.UpstreamRecord, _ core.ModelsRequest) ([]shared.Model, error) {
			time.Sleep(time.Duration(u.SortOrder))
			s.record("getModels", u.ID)
			if spec.Field("models") == "throw" {
				return nil, errors.New("models failed")
			}
			var models []shared.Model
			for _, model := range arr(spec, "models").All() {
				models = append(models, model.(*jsonx.Object))
			}
			return models, nil
		}
		if task := obj(spec, "task"); task != nil {
			reg.RunScheduledTask = func(ctx context.Context, u *shared.UpstreamRecord, services core.ScheduledTask) error {
				time.Sleep(time.Duration(u.SortOrder))
				s.record("task.start", u.ID)
				if slices.Contains(arr(task, "throwFor").Items(), any(u.ID)) {
					return errors.New("task failed")
				}
				if url, ok := task.String("fetch"); ok {
					time.Sleep(time.Microsecond)
					fetch, err := services.Fetcher(ctx, u)
					if err != nil {
						return err
					}
					response, err := fetch(ctx, url, httpx.FetchInit{})
					if err != nil {
						return err
					}
					defer response.Body.Close()
					data, err := io.ReadAll(response.Body)
					if err != nil {
						return err
					}
					state, err := jsonx.Parse(string(data))
					if err != nil {
						return err
					}
					time.Sleep(time.Microsecond)
					if err = services.Repo.Upstreams.SaveState(ctx, u.ID, func(any, int64) (any, error) { return state, nil }); err != nil {
						return err
					}
				}
				s.record("task.end", u.ID)
				return nil
			}
		}
		regs = append(regs, reg)
	}
	return regs
}

type entropy struct {
	mu sync.Mutex
	bytes.Buffer
}

func (e *entropy) Read(p []byte) (int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.Buffer.Read(p)
}

func (s *scenario) run(t *testing.T) (any, error) {
	s.ctx = context.WithValue(t.Context(), scenarioKey{}, s)
	started := time.Now()
	at := num(s.raw.Field("now"))
	now := func() time.Time { return time.UnixMilli(at + time.Since(started).Milliseconds()) }
	random := &entropy{}
	for _, v := range arr(s.raw, "random").All() {
		b, err := hex.DecodeString(v.(string))
		must(t, err)
		random.Write(b)
	}
	s.stores = repo.New(s.db, repo.Options{Now: now, Random: random})
	r := New(s.stores)
	s.runner = r
	r.lease, r.queue, r.spilled = s, s, s
	r.snapshots = tracedResponses{r.snapshots, "openaiResponsesSnapshots", s}
	r.items = tracedResponses{r.items, "openaiResponsesItems", s}
	r.dumps = func() (dump.DumpStore, error) { return tracedDumps{dump.NewFileDumpStore(s.db, nil), s}, nil }
	r.deleteFiles, r.deleteState = s.deleteFiles, s.deleteState
	r.sweepImages = func(_ context.Context, at time.Time) error {
		return s.before("imageCacheStore.sweepExpired", at.UnixMilli())
	}
	r.now, r.refresh.Now = now, now
	r.log = s.log
	r.refresh.Log = func(msg string, err error) { s.log(msg, err) }
	r.list = func(ctx context.Context) ([]*repo.StoredUpstream, error) {
		if err := s.fault("upstreams.list"); err != nil {
			return nil, err
		}
		return s.stores.Upstreams.List(ctx)
	}
	ids := arr(s.raw, "uuids").Items()
	r.uuid = func() string {
		if len(ids) == 0 {
			t.Fatal("unexpected UUID")
		}
		id := ids[0].(string)
		ids = ids[1:]
		return id
	}
	args := arr(s.raw, "args")
	location, _ := args.At(0).(string)
	s.location = &location
	var with catalog.WithUpstreamKind
	if args.Len() > 1 {
		with = s.withKind
	}
	var result any = jsonx.Undefined
	var err error
	switch str(s.raw, "symbol") {
	case "runScheduledMaintenance":
		err = r.RunScheduledMaintenance(s.ctx, s.location, s.schedule, with)
	case "runUpstreamScheduledTasks":
		err = r.RunUpstreamScheduledTasks(s.ctx, s.location, with)
	case "scheduleModelsCacheRefreshes":
		err = r.ScheduleModelsCacheRefreshes(s.ctx, s.location, s.schedule, with)
	case "sweepExpirations":
		err = r.SweepExpirations(s.ctx, num(args.At(0)))
	case "sweepUpstreamResponsesState":
		result, err = r.SweepUpstreamResponsesState(s.ctx, num(args.At(0)))
	case "collectSpilledFiles":
		err = r.CollectSpilledFiles(s.ctx, num(args.At(0)))
	default:
		t.Fatal("unknown scenario")
	}
	synctest.Wait()
	var wg sync.WaitGroup
	for _, job := range s.jobs {
		wg.Go(job)
	}
	wg.Wait()
	if len(ids) > 0 || random.Len() > 0 {
		t.Errorf("unused UUIDs=%d random=%d", len(ids), random.Len())
	}
	return result, observedError(err)
}

// Preserve order inside each branch while allowing independent branches to interleave.
func branches(trace *jsonx.Array) *jsonx.Array {
	lines := [4]*jsonx.Array{jsonx.NewArray(), jsonx.NewArray(), jsonx.NewArray(), jsonx.NewArray()}
	for _, v := range trace.All() {
		label := v.(*jsonx.Array).At(0).(string)
		index := 0
		switch label {
		case "task.start", "task.end", "http":
			index = 1
		case "scheduler", "getModels":
			index = 2
		case "job.failed":
			index = 3
		}
		lines[index].Append(v)
	}
	return jsonx.NewArray(lines[0], lines[1], lines[2], lines[3])
}

func scenarioVector(c *testvec.Case) {
	t := c.TB.(*testing.T)
	if !c.Raw.Has("registrations") {
		t.Parallel()
	}
	db := testDB(c)
	setupRows(c, db)
	before := snapshot(c, db)
	files := jsonx.NewObject()
	for k, v := range obj(obj(c.Raw, "setup"), "files").All() {
		files.Set(k, c.Decode(v))
	}
	original := files.ShallowCopy()
	s := &scenario{db: db, raw: c.Raw, files: files, fired: map[int]bool{}, calls: map[string]int{}, trace: jsonx.NewArray(), logs: jsonx.NewArray()}
	if c.Raw.Has("registrations") {
		prev, err := core.Registry.ReplaceAllBuiltinsForTesting(s.registrations())
		must(c, err)
		defer func() { _, err := core.Registry.ReplaceAllBuiltinsForTesting(prev); must(c, err) }()
	}
	var result any
	var err error
	synctest.Test(t, func(t *testing.T) { result, err = s.run(t) })
	c.Check(result, err)
	want := arr(c.Raw, "trace")
	if str(c.Raw, "symbol") == "runScheduledMaintenance" || len(s.jobs) > 1 {
		c.Diff("trace", branches(want), branches(s.trace))
	} else {
		c.Diff("trace", want, s.trace)
	}
	logs := arr(c.Raw, "logs")
	if logs == nil {
		logs = jsonx.NewArray()
	}
	c.Diff("logs", logs, s.logs)
	for table, rows := range snapshot(c, db) {
		v, ok := obj(c.Raw, "after").Get(table)
		if !ok {
			v = before[table]
		}
		if marker, ok := v.(*jsonx.Object); ok && marker.Has("$count") {
			c.Diff(table, marker.Field("$count"), rows.At(0))
		} else {
			c.Diff(table, v, testvec.AnyOrder(rows))
		}
	}
	if after := obj(c.Raw, "filesAfter"); after != nil {
		c.Diff("filesAfter", after, testvec.AnyOrder(files))
	} else if diff := testvec.Diff(original, testvec.AnyOrder(files)); diff != "" {
		c.Error(diff)
	}
}
