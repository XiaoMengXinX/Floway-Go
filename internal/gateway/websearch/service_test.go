package websearch

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	v "github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

type mockStore struct {
	mu          sync.Mutex
	spec        *j.Object
	gets        int
	calls, logs *j.Array
}

func newMockStore(o *j.Object) *mockStore {
	return &mockStore{spec: o, calls: j.NewArray(), logs: j.NewArray()}
}

func (m *mockStore) GetConfig(context.Context) (any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls.Append(j.NewArray("webSearchConfig.get"))
	a := array(m.spec.Field("get"))
	if m.gets >= a.Len() {
		return nil, nil
	}
	x := a.At(m.gets)
	m.gets++
	if e, ok := x.(*v.Error); ok {
		return nil, vectorReason(e)
	}
	return x, nil
}

func (m *mockStore) SaveConfig(_ context.Context, cfg contracts.WebSearchConfig) error {
	m.calls.Append(j.NewArray("webSearchConfig.save", cfg.Object()))
	return vectorReason(m.spec.Field("saveError"))
}

func (m *mockStore) Record(ctx context.Context, r contracts.WebSearchUsageRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	item := j.NewObject(j.M("backend", string(r.Backend)), j.M("keyId", r.KeyID), j.M("action", r.Action), j.M("hour", r.Hour), j.M("requests", j.Int(r.Requests)))
	m.calls.Append(j.NewArray("webSearchUsage.record", item))
	return vectorReason(m.spec.Field("recordError"))
}

func (m *mockStore) service() *Service {
	return CreateLocalWebSearchService(ServiceOptions{Store: m, Now: func() time.Time { return time.Date(2026, 6, 21, 0, 0, 0, 0, time.UTC) }, LogError: func(label string, err error) {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.logs.Append(j.NewArray(label, err))
	}})
}

func (m *mockStore) check(c *v.Case, key string) {
	c.Diff(key, c.Raw.Field(key), m.calls)
	if c.Raw.Has("consoleError") {
		c.Diff("consoleError", c.Raw.Field("consoleError"), m.logs)
	} else if m.logs.Len() != 0 {
		c.Errorf("unexpected usage error: %v", m.logs.Items())
	}
}

type mockBackend struct {
	mu      sync.Mutex
	calls   *j.Array
	spec    *j.Object
	indices map[string]int
}

func mockResult(value any) (*j.Object, error) {
	if o, ok := value.(*j.Object); ok {
		return o, nil
	}
	return nil, vectorReason(value)
}

func (m *mockBackend) invoke(ctx context.Context, method string, r *j.Object) (*j.Object, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	// The vector records the JSON representation of the request.
	snapshot := j.NewObject()
	for key, value := range r.All() {
		snapshot.Set(key, value)
	}
	m.calls.Append(j.NewArray(method, snapshot, ctx.Done() != nil))
	if result, ok := m.spec.Get("backendResult"); ok {
		return mockResult(result)
	}
	data := m.spec.Field(method)
	if byQuery := object(data); byQuery != nil {
		return mockResult(byQuery.Field(stringField(r, "query")))
	}
	index := m.indices[method]
	m.indices[method]++
	return mockResult(array(data).At(index))
}

func (m *mockBackend) Search(ctx context.Context, r *j.Object) (*j.Object, error) {
	return m.invoke(ctx, "search", r)
}

func (m *mockBackend) SearchImages(ctx context.Context, r *j.Object) (*j.Object, error) {
	return m.invoke(ctx, "searchImages", r)
}

func (m *mockBackend) FetchPage(ctx context.Context, r *j.Object) (*j.Object, error) {
	return m.invoke(ctx, "fetchPage", r)
}

func repoVector(c *v.Case) {
	ctx := context.Background()
	store := newMockStore(object(c.Field("repo")))
	defer store.check(c, "repoCalls")
	service := store.service()
	symbol := stringField(c.Raw, "symbol")
	if symbol == "loadWebSearchConfig" {
		cfg, err := LoadWebSearchConfig(ctx, store)
		c.Check(cfg.Object(), err)
		return
	}
	arg := object(c.Arg(0))
	key := stringField(arg, "keyId")
	req := object(arg.Field("request"))
	stub := &mockBackend{spec: arg, calls: j.NewArray()}
	b := &ConfiguredBackend{Type: "enabled", Backend: contracts.WebSearchBackendName(stringField(arg, "backendName")), Impl: stub}
	switch symbol {
	case "saveWebSearchConfig":
		cfg, err := SaveWebSearchConfig(ctx, c.Arg(0), store)
		c.Check(cfg.Object(), err)
	case "recordWebSearchUsage":
		var count *int64
		if n, ok := arg.Number("requests"); ok {
			num, _ := n.SafeInteger()
			count = &num
		}
		c.Check(j.Undefined, service.RecordWebSearchUsage(ctx, contracts.WebSearchBackendName(stringField(arg, "backend")), key, stringField(arg, "action"), count))
	case "runWebSearchAndRecordUsage":
		c.Check(service.Search(ctx, b, key, req))
	case "runWebImageSearchAndRecordUsage":
		c.Check(service.SearchImages(ctx, b, key, req))
	case "fetchPageAndRecordUsage":
		c.Check(service.FetchPage(ctx, b, key, req))
	}
	if arg.Has("backendResult") {
		method := map[string]string{"runWebSearchAndRecordUsage": "search", "runWebImageSearchAndRecordUsage": "searchImages", "fetchPageAndRecordUsage": "fetchPage"}[symbol]
		c.Diff("backend calls", j.NewArray(j.NewArray(method, req, false)), stub.calls)
	}
}

func asMap(o *j.Object) *v.Map {
	m := &v.Map{}
	for k, value := range o.All() {
		m.Entries = append(m.Entries, [2]any{k, value})
	}
	return m
}

func sessionOptions(arg *j.Object) SessionOptions {
	return SessionOptions{APIKeyID: stringField(arg, "apiKeyId"), Filters: object(arg.Field("filters")), IncludeSearchActionSources: arg.Field("includeSearchActionSources") == true, ResponseLength: stringField(arg, "responseLength")}
}

func serviceVector(c *v.Case) {
	ctx := context.Background()
	arg := object(c.Arg(0))
	store := newMockStore(arg)
	s := store.service()
	if !c.Raw.Has("steps") {
		session := s.CreateSession(sessionOptions(arg))
		c.Check(j.NewObject(j.M("apiKeyId", session.APIKeyID), j.M("filters", session.Filters), j.M("includeSearchActionSources", session.IncludeSearchActionSources), j.M("responseLength", session.ResponseLength), j.M("pageCache", asMap(session.PageCache))), nil)
		return
	}
	steps := j.NewArray()
	var last *ConfiguredBackend
	for range 2 {
		b, err := s.ResolveBackend(ctx)
		if err != nil {
			steps.Append(j.NewArray("resolveBackend", err))
		} else {
			steps.Append(j.NewArray("resolveBackend", backendObject(b)))
			last = b
		}
	}
	cfg, err := s.LoadConfig(ctx)
	if err != nil {
		c.Fatal(err)
	}
	steps.Append(j.NewArray("loadConfig", cfg.Object()))
	b, err := s.ResolveBackend(ctx)
	if err != nil {
		c.Fatal(err)
	}
	steps.Append(j.NewArray("same backend instance", b == last))
	c.Diff("steps", c.Raw.Field("steps"), steps)
	store.check(c, "repoCalls")
}

func valueOrError[T any](value T, err error) any {
	if err != nil {
		return err
	}
	return value
}

func operationsVector(c *v.Case) {
	arg := object(c.Arg(0))
	options := object(arg.Field("session"))
	store := newMockStore(arg)
	s := store.service().CreateSession(sessionOptions(options))
	s.APIKeyID = "key1"
	if cache, ok := options.Object("pageCache"); ok {
		s.PageCache.Assign(cache)
	}
	ctx := context.Background()
	if state, ok := options.String("signal"); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		defer cancel()
		if state == "aborted" {
			cancel()
		}
	}
	resolves := 0
	stub := &mockBackend{spec: arg, calls: j.NewArray(), indices: map[string]int{}}
	s.GetBackend = func(context.Context) (*ConfiguredBackend, error) {
		resolves++
		cfg, err := mockResult(options.Field("configured"))
		if err != nil {
			return nil, err
		}
		return &ConfiguredBackend{Type: stringField(cfg, "type"), Backend: contracts.WebSearchBackendName(stringField(cfg, "backend")), Impl: stub}, nil
	}
	parsed := ParseWebSearchOperations(object(arg.Field("commands")))
	batch, err := StartBatchFetch(ctx, parsed, s)
	if err != nil {
		c.Diff("batchError", j.NewObject(j.M("$error", c.Raw.Field("batchError"))), err)
	} else {
		c.Diff("batch", c.Raw.Field("batch"), asMap(batch))
		if parsed.Kind == "ops" {
			ir, text := j.NewArray(), j.NewArray()
			var searches []Operation
			for _, op := range parsed.Ops {
				ir.Append(valueOrError(ExecuteOperationToIR(ctx, op, s, batch)))
			}
			for _, op := range parsed.Ops {
				if op.Kind == "search" {
					searches = append(searches, op)
				} else {
					text.Append(valueOrError(ExecuteOperationToText(ctx, op, s, batch)))
				}
			}
			c.Diff("ir", c.Raw.Field("ir"), ir)
			if c.Raw.Has("text") {
				c.Diff("text", c.Raw.Field("text"), text)
			} else if text.Len() != 0 {
				c.Errorf("unexpected text outputs: %d", text.Len())
			}
			if c.Raw.Has("multi") {
				start := stub.calls.Len()
				c.Diff("multi", c.Raw.Field("multi"), valueOrError(RunBackendSearchMulti(ctx, searches, s)))
				// Concurrent calls may enter the mock in any order. IR still compares in full.
				key := func(call any) string { return stringField(object(array(call).At(1)), "query") }
				order := func(a, b any) int { return strings.Compare(key(a), key(b)) }
				got := slices.Clone(stub.calls.Items())
				want := slices.Clone(array(c.Raw.Field("backendCalls")).Items())
				slices.SortFunc(got[start:], order)
				slices.SortFunc(want[start:], order)
				c.Diff("backendCalls", j.NewArray(want...), j.NewArray(got...))
			}
		}
	}
	if !c.Raw.Has("multi") {
		c.Diff("backendCalls", c.Raw.Field("backendCalls"), stub.calls)
	}
	c.Diff("backendResolves", c.Raw.Field("backendResolves"), resolves)
	store.check(c, "usage")
	cache := j.NewArray()
	for k, item := range s.PageCache.All() {
		cache.Append(j.NewArray(k, item))
	}
	c.Diff("pageCache", c.Raw.Field("pageCache"), cache)
}

func TestResolveBackendConcurrent(t *testing.T) {
	t.Parallel()
	cfg := contracts.WebSearchConfig{Backend: "jina", JinaAPIKey: "test"}
	store := newMockStore(j.NewObject(j.M("get", j.NewArray(cfg.Object()))))
	service := store.service()
	var wg sync.WaitGroup
	var first *ConfiguredBackend
	var once sync.Once
	for range 16 {
		wg.Go(func() {
			b, err := service.ResolveBackend(t.Context())
			if err != nil {
				t.Error(err)
				return
			}
			once.Do(func() { first = b })
			if b != first || b.Impl == nil {
				t.Error("expected one shared backend")
			}
		})
	}
	wg.Wait()
	if store.calls.Len() != 1 {
		t.Errorf("got %d config reads", store.calls.Len())
	}
}

func TestRecordErrorAfterCancellation(t *testing.T) {
	t.Parallel()
	store := newMockStore(j.NewObject(j.M("recordError", j.NewObject(j.M("name", "Error"), j.M("message", "write failed")))))
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(errors.New("left"))
	err := store.service().RecordWebSearchUsage(ctx, contracts.Jina, "key", "search", nil)
	if err == nil || err.Error() != "write failed" {
		t.Fatalf("record error = %v", err)
	}
}

func TestSearchUsageAtLimitAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, image := range []bool{false, true} {
		store := newMockStore(j.NewObject())
		service := store.service()
		search := service.Search
		if image {
			search = service.SearchImages
		}
		query := " " + strings.Repeat("😀", 500) + "\ufeff"
		result := j.NewObject(j.M("type", "ok"))
		stub := &mockBackend{calls: j.NewArray(), spec: j.NewObject(j.M("backendResult", result))}
		got, err := search(ctx, &ConfiguredBackend{Backend: contracts.Tavily, Impl: stub}, "key", j.NewObject(j.M("query", query)))
		if err != nil || got != result || stub.calls.Len() != 1 || object(array(stub.calls.At(0)).At(1)).Field("query") != query || store.calls.Len() != 1 || store.logs.Len() != 0 {
			t.Fatal(got, err, stub.calls.Items(), store.calls.Items(), store.logs.Items())
		}
	}
}
