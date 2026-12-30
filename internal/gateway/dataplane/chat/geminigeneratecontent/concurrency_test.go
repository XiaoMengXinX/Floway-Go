package geminigeneratecontent

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/websearch"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

type batchSearch struct {
	websearch.Backend
	websearch.Store
	started chan struct{}
	usage   atomic.Int64
}

func (b *batchSearch) Record(_ context.Context, record contracts.WebSearchUsageRecord) error {
	b.usage.Add(record.Requests)
	return nil
}

func (b *batchSearch) Search(_ context.Context, q object) (object, error) {
	<-b.started
	return fields("type", "ok", "results", j.NewArray(fields("title", q.Field("query"), "source", "https://example.org/"))), nil
}

func (b *batchSearch) SearchImages(context.Context, object) (object, error) {
	<-b.started
	return fields("type", "ok", "images", j.NewArray()), nil
}

func TestLocalSearchBatchValidation(t *testing.T) {
	for _, kind := range []string{webType, imageType} {
		t.Run(kind, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := &batchSearch{started: make(chan struct{})}
				service := websearch.CreateLocalWebSearchService(websearch.ServiceOptions{Store: b})
				runner := toolRunner{search: localService{service}}
				long := strings.Repeat("x", 1001)
				queries := j.NewArray("first", long, "last")
				out, err := runner.runSearch(t.Context(), &backend{Type: "configured", Impl: b}, kind, queries, 1, b.started)
				check(t, err)
				if got := b.usage.Load(); got != 2 {
					t.Fatalf("recorded %d searches, want 2", got)
				}
				const msg = "Search query must be at most 1000 characters."
				response := field(out.result, "response")
				if kind == imageType {
					if !j.Equal(arr(response, "errors"), j.NewArray(fields("query", long, "error", msg))) {
						t.Fatal(quoted(response))
					}
					return
				}
				result := str(response, "result")
				for _, want := range []string{`source_title="first"`, `index="1.2.1", snippet="Search failed: ` + msg + `"`, `source_title="last"`} {
					var ok bool
					_, result, ok = strings.Cut(result, want)
					if !ok {
						t.Fatalf("missing %q in order: %s", want, quoted(response))
					}
				}
			})
		})
	}
}

func TestDispatchBatchFailureBeforeBackend(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cause := errors.New("search failed")
		_, err := dispatchBatch(t.Context(), 1, nil, func(context.Context, int, chan<- struct{}) (object, error) {
			return nil, cause
		})
		if err != cause {
			t.Fatalf("got %v, want %v", err, cause)
		}
	})
}

func TestDispatchBatchCancellationBeforeBackend(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancelCause(t.Context())
		defer cancel(nil)
		cause := errors.New("request canceled")
		started := make(chan struct{})
		_, err := dispatchBatch(ctx, 2, started, func(ctx context.Context, i int, _ chan<- struct{}) (object, error) {
			if i != 0 {
				t.Error("dispatched another query after cancellation")
			}
			cancel(cause)
			<-started
			return nil, ctx.Err()
		})
		if err != cause {
			t.Fatalf("got %v, want %v", err, cause)
		}
	})
}

type blockedSearch struct {
	*fixture
	started, stopped chan string
	resolve, accept  chan struct{}
	release          map[string]chan error
}

func (b *blockedSearch) ResolveBackend(ctx context.Context) (*backend, error) {
	select {
	case <-b.resolve:
		return b.fixture.ResolveBackend(ctx)
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	}
}

func (b *blockedSearch) execute(ctx context.Context, _ *backend, _, _ string, q object, started chan<- struct{}) (object, error) {
	query := str(q, "query")
	b.started <- query
	select {
	case <-b.accept:
	case <-ctx.Done():
	}
	close(started)
	defer func() { b.stopped <- query }()
	select {
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	case err := <-b.release[query]:
		if err != nil {
			return nil, err
		}
		return fields("type", "ok", "results", j.NewArray()), nil
	}
}

func TestHostedStreaming(t *testing.T) {
	for _, name := range []string{"parallel queries", "cancel pending queries", "query failure"} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { testHostedStreaming(t, name) })
		})
	}
}
func firstCandidate(event object) object { return as(arr(event, "candidates").At(0)) }
func firstPart(event object) object      { return as(parts(firstCandidate(event)).At(0)) }
func testHostedStreaming(t *testing.T, name string) {
	ctx, f := newFixture(t, fields("search", fields("resolve", fields("type", "enabled"))))
	queries := []string{"first", "second", "third"}
	b := &blockedSearch{
		fixture: f,
		started: make(chan string, len(queries)), stopped: make(chan string, len(queries)),
		resolve: make(chan struct{}), accept: make(chan struct{}), release: make(map[string]chan error),
	}
	for _, q := range queries {
		b.release[q] = make(chan error)
	}
	stage := hostedStage(func(*common.GatewayServices) searchService { return b })
	payload := fields("contents", j.NewArray(), "tools", j.NewArray(fields("googleSearch", fields())))
	req, spec := stageRequest(fields("payload", payload, "model", fields("id", "m", "endpoints", fields("openaiResponses", fields()))))
	search := func(queries ...any) object {
		return fields("functionCall", fields("name", webName, "args", fields("queries", j.NewArray(queries...))))
	}
	client := fields("functionCall", fields("name", "client"))
	event := fields("candidates", j.NewArray(fields("content", content("model", j.NewArray(search("first", "second"), search("third"))))))
	text := fields("candidates", j.NewArray(fields("safetyRatings", j.NewArray(), "content", content("model", j.NewArray(fields("text", "working"), client)))))
	finish := fields("candidates", j.NewArray(fields("finishReason", "STOP")))
	tail := p.MustTerminal(p.TerminalDef{Name: "mock", Response: common.GatewayCoreResponse, Execute: func(_ context.Context, _ p.Record, s *p.StageScope) (p.Record, error) {
		return f.reply(s, fields("items", j.NewArray(event, text, finish)), 0)
	}})
	entry, err := p.Compile(p.MustCompose(p.PipelineDef{Name: "hosted", Spaces: []*p.Space{common.GatewaySpace, core.UpstreamSpace, op.Space()}, Request: spec, Response: common.GatewayCoreResponse, Stages: []p.Stage{stage, tail}}))
	check(t, err)
	host := p.NewHost(ctx, p.HostOptions{})
	call := host.Run(entry, req, f.services())
	res, err := call.Wait()
	check(t, err)
	reader, err := eventStream(res).Open(host)
	check(t, err)
	defer func() {
		f.cancel(nil)
		check(t, reader.Discard())
		check(t, host.Cancel(call))
		check(t, host.Close())
		host.DrainBackground()
	}()
	item, ok, err := reader.Next()
	check(t, err)
	if !ok || item.Err != nil || str(firstPart(item.Value), "text") != "working" {
		t.Fatal("text must stream while searches are pending")
	}
	close(b.resolve)
	// Hold each submission before it reaches the backend. The next query,
	// including the one in the second call, must wait for this acknowledgment.
	var order []string
	for range queries {
		synctest.Wait()
		if len(b.started) != 1 {
			t.Fatalf("expected one pending submission, got %d", len(b.started))
		}
		order = append(order, <-b.started)
		b.accept <- struct{}{}
	}
	synctest.Wait()
	if !slices.Equal(order, queries) && !slices.Equal(order, []string{"third", "first", "second"}) {
		t.Fatal(order)
	}
	if len(b.stopped) != 0 {
		t.Fatal("queries did not overlap")
	}
	switch name {
	case "query failure":
		failure := errors.New("search failed")
		b.release["second"] <- failure
		_, _, err = reader.Next()
		if !errors.Is(err, failure) || len(b.stopped) != len(queries) {
			t.Fatalf("expected first failure and all queries stopped, got %v and %d stopped", err, len(b.stopped))
		}
		return
	case "cancel pending queries":
		f.abort()
		item, ok, err = reader.Next()
		check(t, err)
		failure, isStreamError := errors.AsType[*wire.StreamError](item.Err)
		if !ok || !isStreamError || failure.Kind != wire.StreamAborted || !errors.Is(failure.Cause, context.Cause(ctx)) {
			t.Fatalf("expected original cancellation reason, got %v", item.Err)
		}
	case "parallel queries":
		for i := len(queries) - 1; i >= 0; i-- {
			q := queries[i]
			close(b.release[q])
			if got := <-b.stopped; got != q {
				t.Fatalf("settled %s, want %s", got, q)
			}
		}
		item, ok, err = reader.Next()
		check(t, err)
		if !ok || item.Err != nil || !j.Equal(firstPart(item.Value), client) {
			t.Fatal("client function call lost")
		}
		item, ok, err = reader.Next()
		check(t, err)
		if !strings.HasPrefix(quoted(firstCandidate(item.Value)), `{"safetyRatings":[],"index":0,"finishReason":"STOP",`) {
			t.Fatal(quoted(item.Value))
		}
		metadata := field(firstCandidate(item.Value), "groundingMetadata")
		if !ok || item.Err != nil || !j.Equal(arr(metadata, "webSearchQueries"), j.NewArray("first", "second", "third")) {
			t.Fatal("query order changed")
		}
	}
	_, ok, err = reader.Next()
	check(t, err)
	if ok {
		t.Fatal("expected stream to end")
	}
	if name == "cancel pending queries" && len(b.stopped) != len(queries) {
		t.Fatal("stream ended with active searches")
	}
}

type delayedLookup struct {
	*fixture
	gate chan struct{}
}

func (d *delayedLookup) ResolveBackend(ctx context.Context) (*backend, error) {
	if gate := d.gate; gate != nil {
		d.gate = nil
		<-gate
	}
	return d.fixture.ResolveBackend(ctx)
}
func TestIndependentBrowse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, f := newFixture(t, fields("search", fields("pages", j.NewArray(fields(), fields()), "resolve", fields("type", "enabled"))))
		defer f.cancel(nil)
		gate := make(chan struct{})
		r := &toolRunner{search: &delayedLookup{f, gate}}
		h := helper{toolSpec: toolSpec{kind: urlType}}
		var wg sync.WaitGroup
		send := func(url string) *slot {
			return h.dispatch(ctx, &wg, r, fields("functionCall", fields("name", urlName, "args", fields("urls", j.NewArray(url)))), 1)
		}
		first := send("https://example.org/1")
		synctest.Wait()
		second := send("https://example.org/2")
		synctest.Wait()
		if f.search.Len() != 1 || !strings.Contains(quoted(f.search), "example.org/2") {
			t.Errorf("pending lookup blocked second request: %s", quoted(f.search))
		}
		close(gate)
		wg.Wait()
		check(t, first.wait(ctx))
		check(t, second.wait(ctx))
		if f.search.Len() != 2 {
			t.Fatal(quoted(f.search))
		}
	})
}
