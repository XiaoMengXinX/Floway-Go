package dial

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"testing/synctest"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type listFunc func(context.Context) ([]*repo.Proxy, error)

func (list listFunc) List(ctx context.Context) ([]*repo.Proxy, error) { return list(ctx) }

func TestConcurrentClientsRetrySharedListing(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		release := make(chan struct{})
		outage := errors.New("offline")
		stores := Stores{Proxies: listFunc(func(ctx context.Context) ([]*repo.Proxy, error) {
			if calls.Add(1) == 1 {
				<-release
				return nil, outage
			}
			return []*repo.Proxy{{ID: "bad", URL: "gibberish"}}, nil
		})}
		main := NewOnDemandDialFactory(stores, nil, nil)
		child := NewOnDemandDialFactory(stores, nil, main.SharedProxyCatalog)
		u := upstream("u", "bad")
		requests := []func() error{
			func() error { _, err := main.Fetcher(u)(t.Context(), "https://h/", httpx.FetchInit{}); return err },
			func() error { _, err := child.WebSocketDialer(u)(t.Context(), "wss://h/", WebSocketInit{}); return err },
		}
		var wg sync.WaitGroup
		for _, request := range requests {
			for range 2 {
				wg.Go(func() {
					if err := request(); err != outage {
						t.Errorf("shared listing failure = %v", err)
					}
				})
			}
		}
		synctest.Wait()
		close(release)
		wg.Wait()
		if n := calls.Load(); n != 1 {
			t.Fatalf("first listing called %d times", n)
		}
		for _, request := range requests {
			wg.Go(func() {
				if err := request(); err == nil || err.Error() != "upstream u references malformed proxy bad: malformed proxy URI: gibberish" {
					t.Errorf("retry = %v", err)
				}
			})
		}
		wg.Wait()
		if n := calls.Load(); n != 2 {
			t.Fatalf("calls after retry = %d", n)
		}
	})
}

func TestSharedCatalogConcurrentLookups(t *testing.T) {
	t.Parallel()
	rows := []*repo.Proxy{{ID: "a", URL: "http://h:8080"}, {ID: "b", URL: "socks5://h:1080"}, {ID: "c", URL: "bad"}}
	sharedCatalog := NewSharedProxyCatalog(listFunc(func(context.Context) ([]*repo.Proxy, error) { return rows, nil }))
	catalog, err := sharedCatalog.EnsureProxies(t.Context(), []string{"a"})
	if err != nil {
		t.Fatal(err)
	}
	rows = append(rows, &repo.Proxy{ID: "later", URL: "http://h:8080"})
	var wg sync.WaitGroup
	for _, id := range []string{"b", "c", "later", "a", "b"} {
		wg.Go(func() {
			current, err := sharedCatalog.EnsureProxies(t.Context(), []string{id})
			if err != nil || current != catalog {
				t.Errorf("catalog = %p, %v", current, err)
			}
			if _, ok := catalog.Lookup("a"); !ok {
				t.Error("previous lookup disappeared")
			}
			catalog.ParseError("c")
		})
	}
	wg.Wait()
	if _, ok := catalog.Lookup("b"); !ok || catalog.ParseError("c") == nil {
		t.Error("new entries not visible to earlier callers")
	}
	if _, ok := catalog.Lookup("later"); ok {
		t.Error("listing changed after success")
	}
}

func TestStreamingFetchPreservesReadFailure(t *testing.T) {
	t.Parallel()
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	readErr := errors.New("late response error")
	fetch := NewFetcher(FetcherConfig{
		FallbackConfig: FallbackConfig{FallbackList: []shared.ProxyFallbackEntry{{ID: shared.DirectFetchID}}},
		DirectFetch: func(_ context.Context, _ string, init httpx.FetchInit) (*httpx.Response, error) {
			if init.Stream != reader {
				t.Fatal("request stream changed")
			}
			return &httpx.Response{Status: 200, Body: io.NopCloser(iotest.ErrReader(readErr))}, nil
		},
	})
	resp, err := fetch(t.Context(), "https://h", httpx.FetchInit{Stream: reader})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if _, err := io.ReadAll(resp.Body); err != readErr {
		t.Errorf("response read error = %v", err)
	}
}

func TestCancelDuringDial(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	cause := errors.New("caller left")
	started := make(chan struct{})
	finished := make(chan error, 1)
	fetch := NewFetcher(FetcherConfig{
		FallbackConfig: FallbackConfig{SocketDial: func() platform.SocketDial { return refusedSocket{} }, FallbackList: []shared.ProxyFallbackEntry{{ID: shared.DirectConnectID}, {ID: shared.DirectFetchID}}},
		DirectConnect: func(ctx context.Context, _ proxy.RequestTarget, _ *httpx.Request, _ proxy.Options) (*httpx.Response, error) {
			close(started)
			<-ctx.Done()
			return nil, context.Cause(ctx)
		},
		DirectFetch: func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
			return nil, errors.New("unexpected fallback")
		},
	})
	go func() { _, err := fetch(ctx, "https://h/", httpx.FetchInit{}); finished <- err }()
	<-started
	cancel(cause)
	if err := <-finished; err != cause {
		t.Errorf("cancellation = %v", err)
	}
}

func TestPreparedBodyIsolationAndRetry(t *testing.T) {
	t.Parallel()
	init := &RequestInit{Body: strings.NewReader("unsupported")}
	owner := NewReplayableRequest(t.Context(), "https://h", init)
	if _, err := owner.Prepared(); err == nil {
		t.Fatal("expected body error")
	}
	data := []byte("abc")
	init.Body = data
	prepared, err := owner.Prepared()
	if err != nil {
		t.Fatal(err)
	}
	data[0] = 'A'
	if got := string(prepared.Request.Body.(httpx.BytesBody)); got != "Abc" {
		t.Fatalf("prepared body = %q", got)
	}
	rebuilt := owner.FetchInit().Body.(httpx.BytesBody)
	rebuilt[0] = 'z'
	if string(data) != "Abc" {
		t.Fatal("fetch modified the prepared body")
	}
}
