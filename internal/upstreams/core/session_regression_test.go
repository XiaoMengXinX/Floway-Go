package core_test

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type prefixStore struct {
	core.ResponsesSessionStore
	lookups int
}

func (*prefixStore) PrefixHasher() openairesponses.Hasher { return coretest.Hasher{} }
func (s *prefixStore) LookupLongestPrefix(_ context.Context, _ string, hashes []string, _ float64) (*core.ResponsesSessionRecord, error) {
	s.lookups++
	return &core.ResponsesSessionRecord{PrefixHash: hashes[0], ResponseID: "old"}, nil
}

func sessionMessages() (*jsonx.Object, *jsonx.Object) {
	return obj("type", "message", "role", "assistant", "content", "a"), obj("type", "message", "role", "user", "content", "b")
}

func TestUndefinedSessionReference(t *testing.T) {
	for _, key := range []string{"previous_response_id", "conversation", "prompt"} {
		t.Run(key, func(t *testing.T) {
			t.Parallel()
			a, b := sessionMessages()
			payload := obj("input", jsonx.NewArray(a, b))
			payload.Define(key, jsonx.Undefined)
			store := &prefixStore{}
			var wire []byte
			_, result := runHTTP(t, pipeline.AssertAlways, core.ActionGenerate, payload, store, func(ctx context.Context, _ string, init httpx.FetchInit) (*httpx.Response, error) {
				r, err := init.Body.Open(ctx)
				if err != nil {
					return nil, err
				}
				defer r.Close()
				wire, err = io.ReadAll(r)
				return mockHTTP(400, "application/json", "{}"), err
			})
			v, err := jsonx.Parse(string(wire))
			if err != nil {
				t.Fatal(err)
			}
			req := raw(v)
			if store.lookups != 1 || req.Field("previous_response_id") != "old" || !jsonx.Equal(req.Field("input"), jsonx.NewArray(b)) {
				t.Fatalf("lookups=%d body=%s", store.lookups, wire)
			}
			if failure := core.OperationErrorOf(result); failure == nil || failure.Kind != core.FailureRaw {
				t.Fatalf("result: %+v", result)
			}
		})
	}
}

func (*scriptedSocket) IsHTTPFallbackCoolingDown(string) bool { return false }
func (*scriptedSocket) PeekState(string) any                  { return nil }
func (*scriptedSocket) ActiveGeneration(string) (int64, bool) { return 1, true }
func (s *scriptedSocket) ClearState(string)                   { s.log("clear") }

func TestSessionMalformedTerminal(t *testing.T) {
	const interrupted = `{"type":"response.incomplete","response":{"id":"x","incomplete_details":{"reason":"interrupted"},"output":`
	for _, tc := range []struct{ name, terminal, message string }{
		{"interrupted", `{"type":"response.incomplete","response":{"id":"x","incomplete_details":{"reason":"interrupted"}}}`, "output is not iterable"},
		{"interrupted-string", interrupted + `"a"}}`, "Cannot use 'in' operator to search for 'created_by' in a"},
		{"interrupted-first-character", interrupted + `"😀b"}}`, "Cannot use 'in' operator to search for 'created_by' in 😀"},
		{"incomplete-missing-response", `{"type":"response.incomplete"}`, "Cannot read properties of undefined (reading 'incomplete_details')"},
		{"incomplete-null-response", `{"type":"response.incomplete","response":null}`, "Cannot read properties of null (reading 'incomplete_details')"},
		{"interrupted-number", interrupted + `[1]}}`, "Cannot use 'in' operator to search for 'created_by' in 1"},
		{"interrupted-null", interrupted + `[null]}}`, "Cannot use 'in' operator to search for 'created_by' in null"},
		{"completed-number", `{"type":"response.completed","response":{"id":"x","output":[1]}}`, "Cannot use 'in' operator to search for 'created_by' in 1"},
		{"completed-null", `{"type":"response.completed","response":{"id":"x","output":[null]}}`, "Cannot use 'in' operator to search for 'created_by' in null"},
		{"missing-response", `{"type":"response.completed"}`, "Cannot read properties of undefined (reading 'id')"},
		{"missing-output", `{"type":"response.completed","response":{"id":"x"}}`, "output is not iterable"},
		{"null-output", `{"type":"response.completed","response":{"id":"x","output":null}}`, "output is not iterable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader, socket, store := sessionAfterDelta(t, tc.terminal)
			next, ok, err := reader.Next()
			var typeErr *jsonx.TypeError
			if ok || !errors.As(err, &typeErr) || typeErr.Error() != tc.message {
				t.Errorf("terminal: %+v, error: %T %v, want TypeError %q", next, err, err, tc.message)
			}
			socket.check(t, "read", "read")
			if store.writes != 0 {
				t.Errorf("session writes=%d", store.writes)
			}
		})
	}
}

func sessionAfterDelta(t *testing.T, terminal string) (*pipeline.Reader[*jsonx.Object], *retentionSocket, *retentionStore) {
	t.Helper()
	const delta = `{"type":"response.output_text.delta","delta":"text"}`
	p, err := scenarioPipeline("openaiResponses:session", obj("retentionSeconds", jsonx.Int(60)))
	if err != nil {
		t.Fatal(err)
	}
	socket := &retentionSocket{scriptedSocket: &scriptedSocket{frames: []string{delta, terminal}}}
	store := new(retentionStore)
	_, user := sessionMessages()
	req := operationRequest(obj("input", jsonx.NewArray(user))).With(core.Action.Of(core.ActionGenerate), core.InboundHTTPHeaders.Of(pipeline.Headers{}))
	host, result := runOperation(t, t.Context(), pipeline.AssertAlways, p, req, &core.UpstreamServices{WebSocket: socket, ResponsesSession: store})
	reader := openEvents(t, host, result)
	first, ok, err := reader.Next()
	if err != nil || !ok || first.Err != nil || first.Value.Field("type") != "response.output_text.delta" {
		t.Fatalf("first event: %+v, %v", first, err)
	}
	return reader, socket, store
}

func TestSessionTerminalWrites(t *testing.T) {
	for _, tc := range []struct {
		name, terminal, state string
		writes                int
	}{
		{"completed", `{"type":"response.completed","response":{"id":"x","output":[{"type":"message","role":"assistant","content":[]}]}}`, "set", 1},
		{"interrupted", `{"type":"response.incomplete","response":{"id":"x","incomplete_details":{"reason":"interrupted"},"output":[]}}`, "set", 0},
		{"limit", `{"type":"response.incomplete","response":{"id":"x","incomplete_details":{"reason":"max_output_tokens"}}}`, "clear", 0},
		{"unreplayable", `{"type":"response.completed","response":{"id":"x","output":[{"type":"computer_call_output","status":"failed"},null]}}`, "clear", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader, socket, store := sessionAfterDelta(t, tc.terminal)
			next, ok, err := reader.Next()
			want, errParse := jsonx.Parse(tc.terminal)
			if errParse != nil {
				t.Fatal(errParse)
			}
			raw(want).Set("sequence_number", jsonx.Int(1))
			if err != nil || !ok || next.Err != nil || !jsonx.Equal(next.Value, want) {
				t.Fatalf("terminal: %+v, error: %v, want %s", next, err, tc.terminal)
			}
			socket.check(t, "read", "read", tc.state)
			if store.writes != tc.writes {
				t.Errorf("session writes=%d, want %d", store.writes, tc.writes)
			}
		})
	}
}

func TestIncompleteSessionTargets(t *testing.T) {
	const (
		delta      = `{"type":"response.output_text.delta","delta":"text"}`
		incomplete = `{"type":"response.incomplete","response":{"id":"x","incomplete_details":{"reason":"interrupted"},"output":[null]}}`
	)
	for _, name := range []string{"http", "ws-compacting"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p, err := scenarioPipeline("openaiResponses:session", obj("retentionSeconds", jsonx.Int(60)))
			if err != nil {
				t.Fatal(err)
			}
			services := &core.UpstreamServices{ResponsesSession: &prefixStore{}}
			payload := jsonx.NewObject()
			socket := &scriptedSocket{frames: []string{delta, incomplete}}
			if name == "http" {
				services.Fetcher = func(*shared.UpstreamSnapshot) httpx.Fetcher {
					return func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
						return mockHTTP(200, "text/event-stream", "data: "+delta+"\n\ndata: "+incomplete+"\n\n"), nil
					}
				}
			} else {
				services.WebSocket = socket
				payload.Set("input", jsonx.NewArray(obj("type", "compaction_trigger")))
			}
			req := operationRequest(payload).With(core.Action.Of(core.ActionGenerate), core.InboundHTTPHeaders.Of(pipeline.Headers{}))
			host, result := runOperation(t, t.Context(), pipeline.AssertAlways, p, req, services)
			var last string
			for item, err := range openEvents(t, host, result).All() {
				if err != nil || item.Err != nil {
					t.Fatalf("stream: %v %v", err, item.Err)
				}
				last, _ = item.Value.String("type")
			}
			if last != "response.incomplete" {
				t.Fatal(last)
			}
			if name == "ws-compacting" {
				socket.check(t, "read", "read", "clear")
			}
		})
	}
}

func TestSealedSessionPrefix(t *testing.T) {
	t.Parallel()
	h := coretest.Hasher{}
	seed, err := core.ResponsesPrefixSeed(h, "s", "m")
	if err != nil {
		t.Fatal(err)
	}
	a, b := sessionMessages()
	scan, err := core.ScanResponsesPrefixes(h, seed, []*jsonx.Object{a, b})
	if err != nil || scan.HashedThrough != 1 {
		t.Fatalf("scan: %+v %v", scan, err)
	}
	hashAfter := func(state *openairesponses.HistoryState, items ...*jsonx.Object) string {
		t.Helper()
		state, err := state.Advance(h, items)
		if err != nil {
			t.Fatal(err)
		}
		hash, err := state.Finalize(h)
		if err != nil {
			t.Fatal(err)
		}
		return hash
	}
	if hashAfter(scan.State) != hashAfter(seed, a) {
		t.Error("prefix differs from first message")
	}
	if hashAfter(scan.State, a) == hashAfter(seed, a, a) {
		t.Error("assistant messages merged across the prefix boundary")
	}
}

func TestSessionPropsAndClassification(t *testing.T) {
	t.Parallel()
	v, err := jsonx.Parse(`{"__proto__":1}`)
	if err != nil {
		t.Fatal(err)
	}
	h := coretest.Hasher{}
	want, err := core.ResponsesRequestPropsHash(h, jsonx.NewObject())
	if err != nil {
		t.Fatal(err)
	}
	if got, err := core.ResponsesRequestPropsHash(h, raw(v)); err != nil || got != want {
		t.Errorf("hash: %s %v", got, err)
	}
	for message, want := range map[string]core.PreviousResponseMismatch{"previous response unſupported": core.MismatchNone, "PREVIOUS RESPONSE UNSUPPORTED": core.MismatchUnsupported} {
		result := core.ProtocolErrorResult(400, obj("error", obj("message", message)), nil)
		if got := core.ClassifyPreviousResponseMismatch(core.OperationErrorOf(result)); got != want {
			t.Errorf("%q: %s", message, got)
		}
	}
}
