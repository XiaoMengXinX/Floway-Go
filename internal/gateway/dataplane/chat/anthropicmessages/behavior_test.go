package anthropicmessages

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"testing/synctest"

	chat "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/websearch"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestConcurrentAffinityProjection(t *testing.T) {
	codec, err := chat.NewAffinityCodec(serverSecret)
	check(t, err)
	compatible := fields("upstreamId", "A", "key", "m")
	foreign := fields("upstreamId", "B", "key", "m")
	original := "c2ln"
	carrier, err := codec.Wrap(&original, chat.AffinityIdentity{AffinityTarget: chat.AffinityTarget{UpstreamID: "A", ModelID: "m"}, Compatibility: compatible}, signatureDomain, chat.AffinityWrapOptions{})
	check(t, err)
	before, after := userMessage("one"), userMessage("two")
	block := fields("type", "thinking", "thinking", "thought", "signature", carrier)
	assistant := fields("role", "assistant", "content", j.NewArray(block))
	payload := fields("messages", j.NewArray(before, assistant, after))
	r, err := unwrapAffinity(payload, codec)
	check(t, err)
	var wg sync.WaitGroup
	for _, target := range []*j.Object{compatible, foreign} {
		wg.Go(func() {
			out, err := projectAffinity(r.Payload, target)
			if err != nil {
				t.Error(err)
				return
			}
			msgs := array(out.Field("messages"))
			if msgs.At(0) != before || msgs.At(msgs.Len()-1) != after {
				t.Error("unrelated messages changed")
			}
			if target == foreign {
				if msgs.Len() != 2 {
					t.Error("incompatible thinking survived projection")
				}
				return
			}
			b := object(array(object(msgs.At(1)).Field("content")).At(0))
			if b.Field("signature") != original || chat.HasOpaqueBlobAffinity(b) {
				t.Error("incorrect signature projection")
			}
		})
	}
	wg.Wait()
	if array(payload.Field("messages")).At(1) != assistant || block.Field("signature") != carrier {
		t.Error("original turn changed")
	}
}

func TestTTLStructuralSharing(t *testing.T) {
	untouched := fields("type", "text", "text", "a")
	original := fields("type", "text", "text", "b", "cache_control", fields("type", "ephemeral"))
	tools := j.NewArray(fields("name", "foo"))
	blocks := j.NewArray(untouched, original)
	payload := fields("tools", tools, "messages", j.NewArray(userMessage(blocks)))
	out, _, err := overrideCacheTTL(payload, nil, "1h")
	check(t, err)
	rewritten := array(object(array(out.Field("messages")).At(0)).Field("content"))
	if out.Field("tools") != tools || rewritten.At(0) != untouched || rewritten.At(1) == original || child(original, "cache_control").Has("ttl") {
		t.Fatal("cache rewrite changed shared input")
	}
}

type blockedSearch struct {
	*fixture
	entered chan context.Context
	release chan struct{}
}

func (b *blockedSearch) Search(ctx context.Context, _ *websearch.ConfiguredBackend, _ string, _ *j.Object) (*j.Object, error) {
	b.entered <- ctx
	<-b.release
	return fields("type", "ok", "results", j.NewArray()), nil
}

func TestSearchBackpressureAndCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, f := newFixture(t, fields("search", fields("resolve", fields("type", "enabled"))))
		backend := &blockedSearch{f, make(chan context.Context, 1), make(chan struct{})}
		stage := searchStage(generate, generatePicker, func(*common.GatewayServices) searchService { return backend })
		items := j.NewArray(blockStart(0, fields("type", "tool_use", "id", "toolu_1", "name", "web_search")),
			fields("type", "content_block_delta", "index", j.Int(0), "delta", fields("type", "input_json_delta", "partial_json", "{\"query\":\"cats\"}")), blockStop(0), fields("type", "ping"))
		tail := p.MustTerminal(p.TerminalDef{Name: "tools", Response: common.GatewayCoreResponse, Execute: func(_ context.Context, _ p.Record, s *p.StageScope) (p.Record, error) {
			return f.reply(s, fields("items", items), 0)
		}})
		req, spec := stageRequest(fields("model", fields("endpoints", fields("openaiResponses", fields())), "payload", fields("tools", j.NewArray(fields("type", "web_search_20250305")), "messages", j.NewArray())))
		entry, err := p.Compile(p.MustCompose(p.PipelineDef{Name: "search", Spaces: []*p.Space{common.GatewaySpace, core.UpstreamSpace, generate.Space()}, Request: spec, Response: common.GatewayCoreResponse, Stages: []p.Stage{stage, tail}}))
		check(t, err)
		h := p.NewHost(ctx, p.HostOptions{})
		call := h.Run(entry, req, f.services())
		res, err := call.Wait()
		check(t, err)
		stream, _ := p.AsStream[*j.Object](core.Response.Get(res).Value.Body)
		reader, err := stream.Open(h)
		check(t, err)
		for _, kind := range []string{"content_block_start", "content_block_stop"} {
			item, ok, err := reader.Next()
			check(t, err)
			if !ok || item.Value.Field("type") != kind {
				t.Fatalf("expected %s", kind)
			}
		}
		synctest.Wait()
		if len(backend.entered) != 0 {
			t.Fatal("backend ran ahead of the consumer")
		}
		read := reader.Start()
		backendCtx := <-backend.entered
		f.cancel(context.Canceled)
		synctest.Wait()
		if backendCtx.Err() == nil {
			t.Error("client abort did not cancel search")
		}
		close(backend.release)
		item, ok, err := read.Wait()
		if ok {
			t.Errorf("emitted an event after cancellation: %v", item.Value)
		}
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		check(t, reader.Discard())
		check(t, h.Cancel(call))
		check(t, h.Close())
		h.DrainBackground()
	})
}

func TestNestedDeferredSearches(t *testing.T) {
	state := searchStream{searchState: searchState{mode: "active"}, blocks: map[int64]*searchBlock{}}
	var seen []string
	state.search = func(_ context.Context, req *j.Object) (websearch.SearchOutcome, error) {
		seen = append(seen, str(req, "query"))
		return websearch.SearchOutcome{Status: websearch.SearchOK, Kind: "search"}, nil
	}
	var indices []int
	send := func(e *j.Object) {
		check(t, state.accept(t.Context(), e, func(item p.Result[*j.Object]) {
			indices = append(indices, number(item.Value, "index"))
		}))
	}
	for i, q := range []string{"first", "second", "third"} {
		send(blockStart(int64(i), fields("type", "tool_use", "name", "web_search", "id", q)))
		send(fields("type", "content_block_delta", "index", j.Int(int64(i)), "delta", fields("type", "input_json_delta", "partial_json", protocol.JSONText(fields("query", q)))))
	}
	send(blockStop(1))
	send(blockStop(2))
	send(blockStop(0))
	if !slices.Equal(seen, []string{"first", "second", "third"}) || !slices.Equal(indices, []int{0, 0, 1, 1, 2, 2, 3, 3, 4, 4, 5, 5}) {
		t.Fatalf("queries %v, indices %v", seen, indices)
	}
}

func TestSearchReplayNullItems(t *testing.T) {
	payload := func(role string, block any) *j.Object {
		return fields("messages", j.NewArray(fields("role", role, "content", j.NewArray(block))))
	}
	for _, tc := range []struct {
		in   *j.Object
		want string
	}{
		{fields(), "Cannot read properties of undefined (reading 'some')"},
		{fields("tools", j.NewArray(fields("type", "web_search_20250305"))), "Cannot read properties of undefined (reading 'some')"},
		{fields("messages", nil), "Cannot read properties of null (reading 'some')"},
		{fields("messages", "x"), "messages.some is not a function"},
		{fields("messages", fields()), "messages.some is not a function"},
		{payload("assistant", fields("type", "text", "citations", j.NewArray(nil))), "Cannot read properties of null (reading 'type')"},
		{payload("user", fields("type", "tool_result", "content", j.NewArray(nil))), "Cannot read properties of null (reading 'type')"},
	} {
		_, _, _, err := prepareSearch(tc.in)
		if err == nil || err.Error() != tc.want {
			t.Error(err)
		}
	}
	in := payload("system", nil)
	out, state, msg, err := prepareSearch(in)
	if out != in || state.mode != "inactive" || msg != "" || err != nil {
		t.Fatal(out, state, msg, err)
	}
}
func TestSignatureEventOrder(t *testing.T) {
	d := fields("type", "signature_delta", "signature", "s", "extra", j.Int(1))
	e := fields("type", "content_block_delta", "index", j.Int(0), "delta", d, "extra", j.Int(2))
	for _, tc := range []struct {
		delayed      bool
		outer, inner []string
	}{{false, e.Keys(), d.Keys()}, {true, []string{"type", "extra", "index", "delta"}, []string{"type", "extra", "signature"}}} {
		got := signatureEvent(e, 1, "wrapped", tc.delayed)
		if !slices.Equal(got.Keys(), tc.outer) || !slices.Equal(child(got, "delta").Keys(), tc.inner) {
			t.Fatal(got.Keys(), child(got, "delta").Keys())
		}
	}
}

func TestSearch20260318Tool(t *testing.T) {
	const version = "web_search_20260318"
	payload := fields("tools", j.NewArray(fields("type", version)), "messages", j.NewArray())
	out, state, msg, err := prepareSearch(payload)
	check(t, err)
	if msg != "" || state.mode != "active" || state.version != version || array(out.Field("tools")).At(0) != searchTool {
		t.Fatalf("unexpected search preparation: state=%+v, msg=%q, payload=%s", state, msg, protocol.JSONText(out))
	}
}

func TestSearchStartInputAndDeltaPrecedence(t *testing.T) {
	for _, tc := range []struct {
		name   string
		deltas []string
		want   string
	}{
		{"start only", nil, "initial"},
		{"split delta", []string{`{"query":`, `"replacement"}`}, "replacement"},
		{"invalid delta", []string{`not JSON`}, ""},
		{"empty delta", []string{""}, ""},
		{"delta missing query", []string{`{}`}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := searchStream{searchState: searchState{mode: "active"}, blocks: map[int64]*searchBlock{}}
			var queries []string
			state.search = func(_ context.Context, req *j.Object) (websearch.SearchOutcome, error) {
				queries = append(queries, str(req, "query"))
				return websearch.SearchOutcome{Status: websearch.SearchOK, Kind: "search"}, nil
			}
			var result *j.Object
			send := func(e *j.Object) {
				check(t, state.accept(t.Context(), e, func(item p.Result[*j.Object]) {
					if block := child(item.Value, "content_block"); block.Field("type") == "web_search_tool_result" {
						result = block
					}
				}))
			}
			send(blockStart(0, fields("type", "tool_use", "name", "web_search", "id", "toolu_1", "input", fields("query", " initial "))))
			for _, delta := range tc.deltas {
				send(fields("type", "content_block_delta", "index", j.Int(0), "delta", fields("type", "input_json_delta", "partial_json", delta)))
			}
			send(blockStop(0))
			if tc.want != "" {
				if !slices.Equal(queries, []string{tc.want}) || result == nil {
					t.Fatalf("got queries %q; result=%s", queries, protocol.JSONText(result))
				}
			} else if len(queries) != 0 || child(result, "content").Field("error_code") != "invalid_tool_input" {
				t.Fatalf("invalid delta must not dispatch: got queries %q, result=%s", queries, protocol.JSONText(result))
			}
		})
	}
}

func TestCanceledSearchDoesNotFlushDeferredEvents(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	state := searchStream{deferred: []*j.Object{fields("type", "ping")}}
	if err := state.accept(ctx, fields("type", "ping"), func(item p.Result[*j.Object]) { t.Fatalf("event after cancel: %v", item.Value) }); err != nil {
		t.Fatal(err)
	}
}
