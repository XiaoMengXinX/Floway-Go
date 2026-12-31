package websearch

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type observedBody struct {
	*strings.Reader
	closed bool
}

func (b *observedBody) Close() error { b.closed = true; return errors.New("close failed") }

func TestProviderErrorBodyLimit(t *testing.T) {
	t.Parallel()
	prefix := strings.Repeat("a", 8191)
	body := &observedBody{Reader: strings.NewReader(prefix + "é and more")}
	backend := NewTavily("test", BackendOptions{Fetch: func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
		return &httpx.Response{Status: 400, Body: body}, nil
	}})
	result, err := backend.Search(t.Context(), j.NewObject(j.M("query", "test")))
	if err != nil || result.Field("message") != prefix+"�" {
		t.Errorf("expected capped UTF-8 error message, err = %v", err)
	}
	if !body.closed || body.Len() != len("é and more")-1 {
		t.Errorf("closed = %t, unread = %d", body.closed, body.Len())
	}
}

func TestCancelDuringRetry(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		body := &observedBody{Reader: strings.NewReader("busy")}
		calls := 0
		backend := NewMicrosoftWebIQ("test", BackendOptions{Fetch: func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
			calls++
			return &httpx.Response{Status: 503, Body: body}, nil
		}})
		ctx, cancel := context.WithCancelCause(t.Context())
		done := make(chan *j.Object, 1)
		go func() {
			result, err := backend.Search(ctx, j.NewObject(j.M("query", "test")))
			if err != nil {
				t.Error(err)
			}
			done <- result
		}()
		synctest.Wait()
		if !body.closed || body.Len() != 4 {
			t.Error("retry did not discard the response before waiting")
		}
		cancel(errors.New("request cancelled"))
		result := <-done
		if calls != 1 || result.Field("message") != "request cancelled" {
			t.Errorf("calls = %d, message = %v", calls, result.Field("message"))
		}
	})
}

func TestConcurrentPageFetch(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		started := make(chan string, 2)
		gates := map[string]chan struct{}{"a": make(chan struct{}), "b": make(chan struct{})}
		backend := NewJina("test", BackendOptions{Fetch: func(ctx context.Context, _ string, init httpx.FetchInit) (*httpx.Response, error) {
			raw, err := httpx.ReadReplayableBody(ctx, init.Body)
			if err != nil {
				return nil, err
			}
			req, err := j.Parse(string(raw))
			if err != nil {
				return nil, err
			}
			url := stringField(object(req), "url")
			started <- url
			<-gates[url]
			return &httpx.Response{Status: 200, Body: io.NopCloser(strings.NewReader(`{"code":200,"data":{"content":"body"}}`))}, nil
		}})
		done := make(chan *j.Object, 1)
		go func() {
			out, err := backend.FetchPage(t.Context(), j.NewObject(j.M("urls", j.NewArray("a", "b"))))
			if err != nil {
				t.Error(err)
			}
			done <- out
		}()
		synctest.Wait()
		if len(started) != 2 {
			t.Error("both pages must start before either completes")
		}
		close(gates["b"])
		synctest.Wait()
		close(gates["a"])
		pages := array((<-done).Field("pages"))
		if pages.Len() != 2 || object(pages.At(0)).Field("url") != "a" || object(pages.At(1)).Field("url") != "b" {
			t.Error("expected pages in request order")
		}
	})
}

type pendingSearch struct {
	Backend
	release chan struct{}
	failure error
}

func (p *pendingSearch) Search(_ context.Context, r *j.Object) (*j.Object, error) {
	if r.Field("query") == "first" {
		<-p.release
		return j.NewObject(j.M("type", "ok"), j.M("results", j.NewArray())), nil
	}
	return nil, p.failure
}

func TestMultiRejectsWhileOtherQueriesFinish(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		store := newMockStore(j.NewObject())
		s := store.service().CreateSession(SessionOptions{APIKeyID: "key"})
		backend := &pendingSearch{release: make(chan struct{}), failure: errors.New("left")}
		s.GetBackend = func(context.Context) (*ConfiguredBackend, error) {
			return &ConfiguredBackend{Type: "enabled", Backend: contracts.Jina, Impl: backend}, nil
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		done := make(chan error, 1)
		go func() {
			_, err := RunBackendSearchMulti(ctx, []Operation{{Kind: "search", Query: "first"}, {Kind: "search", Query: "second"}}, s)
			done <- err
		}()
		synctest.Wait()
		select {
		case err := <-done:
			if err != backend.failure {
				t.Errorf("got %v, want original backend error", err)
			}
		default:
			t.Error("expected rejection before the pending query completes")
		}
		close(backend.release)
		synctest.Wait()
		if store.calls.Len() != 2 {
			t.Errorf("usage records = %d", store.calls.Len())
		}
	})
}

func TestExplicitEmptyDomains(t *testing.T) {
	store := newMockStore(j.NewObject())
	s := store.service().CreateSession(SessionOptions{APIKeyID: "key", Filters: j.NewObject()})
	backend := &mockBackend{calls: j.NewArray(), spec: j.NewObject(j.M("backendResult", j.NewObject(j.M("type", "ok"), j.M("results", j.NewArray()))))}
	s.GetBackend = func(context.Context) (*ConfiguredBackend, error) {
		return &ConfiguredBackend{Type: "enabled", Backend: contracts.Jina, Impl: backend}, nil
	}
	ir, err := RunBackendSearchMulti(t.Context(), []Operation{{Kind: "search", Query: "x", Domains: []string{}}}, s)
	if err != nil || backend.calls.Len() != 0 || array(ir.Field("results")).Len() != 0 {
		t.Fatalf("ir=%v calls=%v err=%v", ir, backend.calls, err)
	}
}

func TestMissingBatchOutcome(t *testing.T) {
	for _, kind := range []string{"open", "find"} {
		_, err := ExecuteOperationToIR(t.Context(), Operation{Kind: kind, URL: "https://x.test", Pattern: "x"}, nil, j.NewObject())
		var typeErr *j.TypeError
		if !errors.As(err, &typeErr) || err.Error() != "Cannot read properties of undefined (reading 'ok')" {
			t.Errorf("%s: %v", kind, err)
		}
	}
}

func TestHostlessURLFilters(t *testing.T) {
	const url = "mailto:a@example.org"
	if IsURLAllowed(url, j.NewObject()) || IsURLAllowed(url, j.NewObject(j.M("allowedDomains", j.NewArray("example.org")))) || !IsURLAllowed("https://example.org", j.NewObject()) {
		t.Error("unexpected mailto filtering")
	}
}

func TestMicrosoftPendingBrowse(t *testing.T) {
	body := &observedBody{Reader: strings.NewReader("pending")}
	backend := NewMicrosoftWebIQ("test", BackendOptions{Fetch: func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
		return &httpx.Response{Status: 202, Body: body}, nil
	}})
	result, err := backend.FetchPage(t.Context(), j.NewObject(j.M("urls", j.NewArray("https://x.test"))))
	if err != nil || body.closed || body.Len() != 7 || object(array(result.Field("failures")).At(0)).Field("message") != "live crawl pending" {
		t.Errorf("result=%v closed=%t err=%v", result, body.closed, err)
	}
}

func TestNegativeTruncation(t *testing.T) {
	if got := TruncatePreservingCodePoints("😀", -1); got != "\xed\xa0\xbd" {
		t.Errorf("got %x", got)
	}
}

func TestUndefinedCommandsAndRequestFields(t *testing.T) {
	commands := j.NewObject()
	for _, key := range []string{"search_query", "open", "find"} {
		commands.Define(key, j.Undefined)
	}
	if got := ParseWebSearchOperations(commands); got.Kind != "ops" || len(got.Ops) != 0 {
		t.Fatal(got)
	}
	request := searchRequest(Operation{Query: "q"}, &Session{})
	for _, key := range []string{"maxResults", "allowedDomains", "blockedDomains", "userLocation"} {
		if v, ok := request.Get(key); !ok || v != j.Undefined {
			t.Errorf("%s = %v, present=%t", key, v, ok)
		}
	}
}

func TestSearchInputBoundaries(t *testing.T) {
	filter, err := ResolveWebSearchDateFilter(j.NewObject(j.M("publishedAfter", "2020-01-01\x00xyz")))
	if err != nil || filter == nil || filter.AfterMS == nil || *filter.AfterMS != 1577836800000 {
		t.Errorf("date filter = %v, err=%v", filter, err)
	}
	if got := FindMatches("AΣ"+strings.Repeat("\u0301", 31)+"B", "σ", 1, 0); got.Len() != 1 {
		t.Error("expected medial sigma match")
	}
	if _, err := SaveWebSearchConfig(t.Context(), nil, nil); err == nil || err.Error() != "Repo not initialized — call initRepo() first" {
		t.Errorf("save error = %v", err)
	}
}

func TestDispatchWaitsForFetchBoundary(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		prepare, release := make(chan struct{}), make(chan struct{})
		defer close(release)
		backend := NewJina("test", BackendOptions{Fetch: func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
			<-release
			return &httpx.Response{Status: 400, Body: io.NopCloser(strings.NewReader("bad request"))}, nil
		}})
		next := make(chan struct{})
		go func() {
			startDispatch(t.Context(), func(ctx context.Context) {
				<-prepare
				_, _ = backend.Search(ctx, j.NewObject(j.M("query", "first")))
			})
			close(next)
		}()
		synctest.Wait()
		select {
		case <-next:
			t.Fatal("next request started during preparation")
		default:
		}
		close(prepare)
		synctest.Wait()
		select {
		case <-next:
		default:
			t.Error("next request waited for response")
		}
	})
}

func TestSearchUsageValidation(t *testing.T) {
	store := newMockStore(j.NewObject())
	service := store.service()
	fetches := 0
	backend := &ConfiguredBackend{Backend: contracts.Tavily, Impl: NewTavily("test", BackendOptions{Fetch: func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
		fetches++
		return &httpx.Response{Status: 400, Body: io.NopCloser(strings.NewReader("bad query"))}, nil
	}})}
	for _, search := range []func(context.Context, *ConfiguredBackend, string, *j.Object) (*j.Object, error){service.Search, service.SearchImages} {
		for _, tc := range []struct{ query, code, message string }{
			{" \t\ufeff", "invalid_tool_input", "Search query must not be empty."},
			{strings.Repeat("x", 1001), "query_too_long", "Search query must be at most 1000 characters."},
			{strings.Repeat("😀", 500) + "x", "query_too_long", "Search query must be at most 1000 characters."},
		} {
			got, err := search(t.Context(), backend, "key", j.NewObject(j.M("query", tc.query)))
			if err != nil || got.Field("type") != "error" || got.Field("errorCode") != tc.code || got.Field("message") != tc.message {
				t.Fatal(got, err)
			}
		}
	}
	if fetches != 0 || store.calls.Len() != 0 {
		t.Fatal(fetches, store.calls.Items())
	}
	got, err := service.Search(t.Context(), backend, "key", j.NewObject(j.M("query", "Floway")))
	if err != nil || got.Field("errorCode") != "invalid_tool_input" || fetches != 1 || store.calls.Len() != 1 {
		t.Fatal(got, err, fetches, store.calls.Items())
	}
	record := object(array(store.calls.At(0)).At(1))
	if record.Field("action") != "search" || record.Field("requests") != j.Int(1) {
		t.Fatal(record)
	}
}
