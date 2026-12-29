package openairesponses

import (
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chat/anthropicmessages"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chat/geminigeneratecontent"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chat/openaichatcompletions"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func hostedExchange(items ...any) *j.Object {
	events := j.NewArray(hostedSchema(`{"type":"response.created","response":{"id":"resp_test","model":"gpt-test","output":[],"status":"in_progress"}}`))
	output := j.NewArray()
	for i, v := range items {
		item := hObj(v)
		if q, ok := v.(string); ok {
			item = hostedSchema(`{"type":"function_call","name":"web_search","status":"completed"}`)
			item.Set("id", "fc_"+q)
			item.Set("call_id", "call_"+q)
			item.Set("arguments", `{"search_query":[{"q":"`+q+`"}]}`)
		}
		output.Append(item)
		added := with(item, "status", "in_progress")
		if hType(item) == "function_call" {
			added.Set("arguments", "")
		}
		events.Append(j.NewObject(j.M("type", "response.output_item.added"), j.M("output_index", j.Int(int64(i))), j.M("item", added)),
			j.NewObject(j.M("type", "response.output_item.done"), j.M("output_index", j.Int(int64(i))), j.M("item", item)))
	}
	end := hostedSchema(`{"type":"response.completed","response":{"id":"resp_test","model":"gpt-test","status":"completed","usage":{"input_tokens":2,"output_tokens":1,"total_tokens":3}}}`)
	obj(end, "response").Set("output", output)
	events.Append(end)
	for i, v := range events.All() {
		hObj(v).Set("sequence_number", j.Int(int64(i)))
	}
	return j.NewObject(j.M("events", events))
}

func TestHostedBudgetHTTP(t *testing.T) {
	entry, err := p.Compile(NewRoute(map[core.ProtocolOp]*p.Pipeline{op: Target, core.AnthropicMessages: anthropicmessages.Target, core.GeminiGenerateContent: geminigeneratecontent.Target, core.OpenAIChatCompletions: openaichatcompletions.Target}).Pipeline)
	mustOK(t, err)
	calendar := hostedSchema(`{"type":"function","name":"calendar"}`)
	client := hostedSchema(`{"type":"function_call","id":"fc_client","name":"calendar","call_id":"call_client","arguments":"{}","status":"completed"}`)
	native := hostedSchema(`{"type":"file_search_call","id":"fs_a","queries":[],"status":"completed"}`)
	reasoning := hostedSchema(`{"type":"reasoning","id":"rs_a","summary":[]}`)
	subset := hostedSchema(`{"type":"allowed_tools","mode":"auto","tools":[{"type":"function","name":"calendar"}]}`)
	mixed := hostedSchema(`{"type":"allowed_tools","mode":"required","tools":[{"type":"web_search"},{"type":"function","name":"calendar"}]}`)
	for _, tc := range []struct {
		name             string
		choice, followup any
		replies          *j.Array
		status           int64
		stream           bool
	}{
		{"auto", "auto", "auto", j.NewArray(hostedExchange("first", "second"), hostedExchange("late", client)), 200, false},
		{"mixed", mixed, subset, j.NewArray(hostedExchange("first", "second"), hostedExchange("late", client)), 200, false},
		{"native first", "auto", nil, j.NewArray(hostedExchange(native, "first")), 200, false},
		{"native overtakes deferred", "auto", nil, j.NewArray(hostedExchange("first", native)), 200, false},
		{"none", "none", nil, j.NewArray(hostedExchange("first")), 500, false},
		{"forced client", calendar, nil, j.NewArray(hostedExchange("first")), 500, false},
		{"client subset", subset, nil, j.NewArray(hostedExchange("first")), 500, false},
		{"reasoning only", "auto", "auto", j.NewArray(hostedExchange(reasoning, "first"), hostedExchange(with(reasoning, "id", "rs_b"), "late")), 200, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				raw := hostedSchema(`{"dump":false,"upstreams":[{"models":[{"options":{"openaiResponsesWebSearch":"shim"}}]}],"search":{"queries":{"first":{"result":{"type":"ok","results":[{"source":"https://example.org","title":"Example","content":[{"type":"text","text":"result"}]}]}}}}}`)
				db := &scenarioDB{raw: raw, usage: j.NewArray()}
				r, closeDB := db.open()
				defer closeDB()
				settings := contracts.ResolveClientSettings(nil, nil, nil)
				auth := &common.GatewayAuth{APIKey: &repo.APIKey{ID: "key_test", ServerSecret: strings.Repeat("ab", 32)}, User: &repo.User{ID: 1, IsAdmin: true}, ClientSettings: &settings}
				base := &common.GatewayServices{Auth: auth, GatewayRepo: r, RuntimeLocation: "LOCAL"}
				base.SubRequestServices = func() *common.GatewayServices {
					return &common.GatewayServices{Auth: auth, GatewayRepo: r, RuntimeLocation: "LOCAL"}
				}
				x := &exchanges{replies: tc.replies, trace: j.NewArray(), requests: j.NewArray(), idle: make(chan struct{}, 1)}
				defer x.install()()
				mock := configureHostedScenario(t, raw, base, x.log)
				h, err := common.ResponsesContentHasherFor(auth)
				mustOK(t, err)
				sc := scenario{&scenarioValues{t: t}, x, db, base, entry, &scenarioState{memoryBacking: newSessionMemory().scoped(h), snapshots: map[string]snapshot{}, trace: x.log}}
				body := hostedSchema(`{"model":"gpt-test","input":"hello","max_tool_calls":1,"tools":[{"type":"web_search"},{"type":"function","name":"calendar"}]}`)
				body.Set("tool_choice", tc.choice)
				body.Set("stream", tc.stream)
				result := sc.http(j.NewObject(j.M("body", body)))
				if integer(result.Field("status")) != tc.status || x.requests.Len() != tc.replies.Len() {
					t.Fatalf("rounds %d, response %s", x.requests.Len(), protocol.JSONText(result))
				}
				var queries, want []string
				for _, v := range x.trace.All() {
					row := hArr(v)
					if row.At(0) == "search" {
						queries = append(queries, str(hObj(row.At(1)), "query"))
					}
				}
				if tc.followup != nil {
					want = []string{"first"}
					next := obj(hObj(x.requests.At(1)), "payload")
					if next.Has("max_tool_calls") || !j.Equal(next.Field("tools"), j.NewArray(calendar)) || !j.Equal(next.Field("tool_choice"), tc.followup) {
						t.Fatalf("follow-up %s", protocol.JSONText(next))
					}
				}
				if !slices.Equal(queries, want) || mock.requests.Load() != int64(len(want)) {
					t.Fatalf("queries %v, usage %d", queries, mock.requests.Load())
				}
				if tc.stream {
					frames := arr(result, "frames")
					n := frames.Len()
					if n < 3 || str(hObj(frames.At(n-1)), "data") != "[DONE]" {
						t.Fatalf("frames %s", protocol.JSONText(frames))
					}
					e := hostedSchema(str(hObj(frames.At(n-3)), "data"))
					end := hostedSchema(str(hObj(frames.At(n-2)), "data"))
					res := obj(end, "response")
					if hType(e) != "error" || e.Field("code") != "server_error" || e.Field("param") != nil || e.Field("message") != "Upstream model only invoked disallowed hosted tools and produced no answer." || hType(end) != "response.failed" || res.Field("status") != "failed" || obj(res, "error").Field("code") != "server_error" || integer(obj(res, "usage").Field("total_tokens")) != 6 {
						t.Fatalf("frames %s", protocol.JSONText(frames))
					}
					return
				}
				res := hostedSchema(str(result, "body"))
				output := arr(res, "output")
				switch {
				case tc.status == 500:
					if hType(res) != "error" || res.Field("param") != nil || res.Field("code") != "server_error" || res.Field("message") != "Upstream model only invoked disallowed hosted tools and produced no answer." {
						t.Fatal(str(result, "body"))
					}
				case tc.followup == nil:
					if output.Len() != 2 || hType(hObj(output.At(0))) != "reasoning" || !j.Equal(output.At(1), native) {
						t.Fatal(str(result, "body"))
					}
				default:
					search := hObj(output.At(1))
					if output.Len() != 3 || hType(hObj(output.At(0))) != "reasoning" || hType(search) != "web_search_call" || search.Has("results") || obj(search, "action").Has("sources") || hObj(output.At(2)).Field("name") != "calendar" {
						t.Fatal(str(result, "body"))
					}
				}
			})
		})
	}
}

func TestHostedBudgetDeclarations(t *testing.T) {
	payload := hostedSchema(`{
		"tools":[{"type":"file_search"},{"type":"function","name":"web_search_2"},{"type":"shell","environment":{}},{"type":"tool_search_call"}],
		"input":[
			{"type":"message","content":"hello"},
			{"type":"additional_tools","tools":[{"type":"web_search_preview_2025_03_11"},{"type":"tool_search","execution":"client"},{"type":"shell","environment":{"type":"local"}},{"type":"function","name":"web_search_2","namespace":null}]},
			{"type":"tool_search_output","call_id":"abc","tools":[{"type":"mcp"},{"type":"image_generation"},{"type":"code_interpreter_call"}]}
		],
		"max_tool_calls":1,"tool_choice":"required"
	}`)
	loop := hostedLoop{hostedRequest: &hostedRequest{payload: payload, canonicalInput: arr(payload, "input"), dispatchers: map[string]*hostedTool{"web_search_2": {}}}, merge: createMergeState(), limited: true}
	next, err := loop.nextPayload()
	mustOK(t, err)
	want := hostedSchema(`{"tools":[],"input":[{"type":"message","content":"hello"},{"type":"additional_tools","tools":[{"type":"tool_search","execution":"client"},{"type":"shell","environment":{"type":"local"}},{"type":"function","name":"web_search_2","namespace":null}]},{"type":"tool_search_output","call_id":"abc","tools":[]}],"tool_choice":"auto"}`)
	if !j.Equal(next, want) {
		t.Fatalf("filtered payload %s", protocol.JSONText(next))
	}
	payload.Set("tool_choice", hostedSchema(`{"type":"allowed_tools","mode":"required","tools":[{"type":"function","name":"web_search_2"}]}`))
	next, err = loop.nextPayload()
	mustOK(t, err)
	if next.Field("tool_choice") != "none" || arr(hObj(loop.canonicalInput.At(1)), "tools").Len() != 4 {
		t.Fatalf("subset or history %s", protocol.JSONText(next))
	}
}

func TestHostedBudgetCallFrames(t *testing.T) {
	events := j.NewArray()
	loop := &hostedLoop{hostedRequest: &hostedRequest{dispatchers: map[string]*hostedTool{"search": {name: "search"}}}, merge: createMergeState(), limited: true, remaining: 1, yield: func(result p.Result[*j.Object]) { events.Append(result.Value) }}
	round := hostedRound{hostedLoop: loop, payload: hostedSchema(`{"tool_choice":"none"}`), open: make(map[int64]*openHostedItem)}
	for _, raw := range []string{
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"a","call_id":"a","name":"search"}}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"a","call_id":"a","name":"search","arguments":"bad"}}`,
		`{"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","id":"b","call_id":"b","name":"search"}}`,
		`{"type":"response.function_call_arguments.delta","output_index":1,"item_id":"wrong","delta":"{}"}`,
		`{"type":"response.output_item.done","output_index":1,"item":{"type":"function_call","id":"b","call_id":"b","name":"search","namespace":null,"arguments":"{}","status":"completed"}}`,
	} {
		mustOK(t, round.consumeEvent(hostedSchema(raw)))
	}
	want := hostedSchema(`{"events":[
		{"type":"response.output_item.added","output_index":0,"sequence_number":0,"item":{"type":"function_call","id":"b","call_id":"b","name":"search","namespace":null,"arguments":"","status":"in_progress"}},
		{"type":"response.function_call_arguments.delta","output_index":0,"sequence_number":1,"item_id":"b","delta":"{}"},
		{"type":"response.output_item.done","output_index":0,"sequence_number":2,"item":{"type":"function_call","id":"b","call_id":"b","name":"search","namespace":null,"arguments":"{}","status":"completed"}}
	]}`)
	if !round.rejected || !round.answer || !round.clientCall || loop.remaining != 1 || !j.Equal(events, arr(want, "events")) || !j.Equal(loop.merge.output[0], obj(hObj(events.At(2)), "item")) {
		t.Fatalf("call frames %s", protocol.JSONText(events))
	}
}

func TestHostedBudgetEcho(t *testing.T) {
	loop := &hostedLoop{hostedRequest: &hostedRequest{}, merge: createMergeState()}
	round := hostedRound{hostedLoop: loop, iteration: 1}
	round.captureUpstreamSnapshot(hostedSchema(`{"tools":null,"tool_choice":"none"}`))
	round.captureUpstreamSnapshot(hostedSchema(`{"tools":[],"tool_choice":"auto","max_tool_calls":1}`))
	round.captureUpstreamSnapshot(hostedSchema(`{"tools":[{"type":"function","name":"late"}],"tool_choice":"required","max_tool_calls":2}`))
	prologue, err := round.syntheticPrologueResponse("in_progress")
	mustOK(t, err)
	round.iteration = 2
	loop.merge.model = "m"
	round.captureUpstreamSnapshot(hostedSchema(`{"tools":[{"type":"function","name":"calendar"}],"tool_choice":"auto"}`))
	terminal, err := loop.synthesizeTerminalEnvelope("completed", nil)
	mustOK(t, err)
	for _, r := range []*j.Object{prologue, terminal} {
		if !j.Equal(r.Field("tools"), j.NewArray()) || r.Field("tool_choice") != "required" || integer(r.Field("max_tool_calls")) != 2 {
			t.Fatal(protocol.JSONText(r))
		}
	}
}
