package anthropicmessages

import (
	"fmt"
	"testing"
	"testing/synctest"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestSearchLimitValidation(t *testing.T) {
	for _, raw := range []string{"-1", "9007199254740992", "1.0000000000000001", `"1"`, "false"} {
		payload := mustJSONObject(t, `{"tools":[{"name":"calendar"},{"type":"web_search_20260209","max_uses":`+raw+`}],"tool_choice":{"type":"none"},"messages":[{"role":"user"}]}`)
		_, _, msg, err := prepareSearch(payload)
		if err != nil || msg != "tools.1.web_search_20260209.max_uses: Expected a non-negative safe integer." {
			t.Errorf("%s: %q %v", raw, msg, err)
		}
	}
	for _, raw := range []string{"null", "0", "1.0", "9007199254740991"} {
		payload := mustJSONObject(t, `{"tools":[{"type":"web_search_20260209","max_uses":`+raw+`}],"tool_choice":{"type":"tool","name":"web_search"},"messages":[]}`)
		_, state, msg, err := prepareSearch(payload)
		if err != nil || msg != "" || state.mode != "active" || (state.remainingUses == nil) != (raw == "null") {
			t.Fatalf("%s: %v %q %v", raw, state, msg, err)
		}
	}
}

func TestSearchTurnBudget(t *testing.T) {
	calendar := fields("type", "tool_result", "tool_use_id", "calendar", "content", "done")
	for _, tc := range []struct {
		name                 string
		caller, result, next any
		want                 int64
	}{
		{"direct empty", "direct", j.NewArray(), j.NewArray(calendar), 0},
		{"failed", nil, fields("type", "web_search_tool_result_error", "error_code", "unavailable"), j.NewArray(calendar), 0},
		{"mixed", "direct", j.NewArray(), j.NewArray(calendar, fields("type", "text", "text", "more")), 1},
		{"code", "code_execution_20250825", j.NewArray(), j.NewArray(calendar), 1},
		{"fresh", "direct", j.NewArray(), "new prompt", 1},
		{"empty array", "direct", j.NewArray(), j.NewArray(), 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := mustJSONObject(t, `{"tools":[{"type":"web_search_20260209","max_uses":1.0}],"messages":[]}`)
			use := fields("type", "server_tool_use", "name", "web_search", "id", "srvtoolu_a", "caller", fields("type", tc.caller))
			result := fields("type", "web_search_tool_result", "tool_use_id", "srvtoolu_a", "content", tc.result)
			messages := array(payload.Field("messages"))
			messages.Append(fields("role", "assistant", "content", j.NewArray(use, result)), fields("role", "user", "content", tc.next))
			_, state, msg, err := prepareSearch(payload)
			if err != nil || msg != "" || state.remainingUses == nil || *state.remainingUses != tc.want {
				t.Fatalf("state %s, %q %v", protocol.JSONText(searchValue(state)), msg, err)
			}
		})
	}
	payload := mustJSONObject(t, `{"tools":[{"type":"web_search_20260209","max_uses":1}],"messages":[{"role":"assistant","content":[{"type":"server_tool_use","name":"web_search","id":"a"},{"type":"server_tool_use","name":"web_search","id":"a"}]}]}`)
	_, state, msg, err := prepareSearch(payload)
	if err != nil || msg != "" || state.remainingUses == nil || *state.remainingUses != -1 {
		t.Fatal(state, msg, err)
	}
}

func TestSearchBudgetRoute(t *testing.T) {
	previous, err := core.Registry.ReplaceAllBuiltinsForTesting([]*core.Registration{{Kind: "custom", Pipelines: map[core.ProtocolOp]*p.Pipeline{generate: fixtureUpstream(generate)}}})
	check(t, err)
	defer func() { _, err := core.Registry.ReplaceAllBuiltinsForTesting(previous); check(t, err) }()
	for _, tc := range []struct {
		name, limit, choice string
		queries             []string
		text                bool
		status              int
		reason              string
	}{
		{"path", "1", `{"type":"auto"}`, []string{"floway v11"}, false, 200, "pause_turn"},
		{"budget", "3", `{"type":"auto"}`, []string{"empty", "rate limited", " ", "over budget"}, false, 200, "pause_turn"},
		{"precision", "1.0000000000000001", `{"type":"none"}`, nil, false, 400, "invalid_request_error"},
		{"forced calendar", "1", `{"type":"tool","name":"calendar"}`, []string{"hidden"}, false, 500, "api_error"},
		{"kept answer", "1", `{"type":"none"}`, []string{"hidden", "hidden again"}, true, 200, "end_turn"},
		{"no calls", "1", `{"type":"none"}`, nil, true, 200, "end_turn"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := mustJSONObject(t, `{"route":"anthropicMessages","upstreams":[{"id":"up1","models":[{"id":"m","endpoints":{"anthropicMessages":{}},"options":{"anthropicMessagesWebSearch":"shim"}}]}],"request":{"headers":[["content-type","application/json"]],"body":{"model":"m","max_tokens":64,"messages":[{"role":"user","content":"hi"}],"tools":[{"type":"web_search_20250305","name":"web_search","max_uses":`+tc.limit+`},{"name":"calendar","input_schema":{"type":"object"}}],"tool_choice":`+tc.choice+`}},"exchanges":[],"search":{"resolve":{"type":"disabled"},"results":{"empty":{"type":"ok","results":[]},"rate limited":{"type":"error","errorCode":"too_many_requests"}}}}`)
			if tc.name == "path" {
				body := child(child(raw, "request"), "body")
				tool := object(array(body.Field("tools")).At(0))
				tool.Set("type", "web_search_20260209")
				tool.Set("allowed_domains", j.NewArray("floway.example/guide/*/docs"))
				child(child(raw, "search"), "results").Set("floway v11", mustJSONObject(t, `{"type":"ok","results":[{"source":"https://floway.example/guide/v1/docs","title":"Guide","content":[{"type":"text","text":"v1"}]}]}`))
			}
			if tc.name == "budget" || tc.name == "path" {
				child(child(raw, "search"), "resolve").Set("type", "enabled")
			}
			frames := j.NewArray()
			emit := func(e *j.Object) {
				frames.Append("event: " + str(e, "type") + "\ndata: " + protocol.JSONText(e) + "\n\n")
			}
			emit(mustJSONObject(t, `{"type":"message_start","message":{"id":"msg_up","type":"message","role":"assistant","model":"m","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":7,"output_tokens":1}}}`))
			for i, q := range tc.queries {
				emit(blockStart(int64(i), fields("type", "tool_use", "id", fmt.Sprintf("toolu_ws_%d", i), "name", "web_search", "input", fields())))
				emit(fields("type", "content_block_delta", "index", j.Int(int64(i)), "delta", fields("type", "input_json_delta", "partial_json", protocol.JSONText(fields("query", q)))))
				emit(blockStop(int64(i)))
			}
			if tc.text {
				i := int64(len(tc.queries))
				emit(blockStart(i, fields("type", "text", "text", "")))
				emit(fields("type", "content_block_delta", "index", j.Int(i), "delta", fields("type", "text_delta", "text", "Kept answer")))
				emit(blockStop(i))
			}
			emit(mustJSONObject(t, `{"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"output_tokens":5}}`))
			emit(fields("type", "message_stop"))
			if tc.status != 400 {
				array(raw.Field("exchanges")).Append(fields("response", fields("status", j.Int(200), "headers", j.NewArray(j.NewArray("content-type", "text/event-stream")), "body", frames)))
			}
			var out *j.Object
			synctest.Test(t, func(t *testing.T) { out = runRoute(t, raw, messageTargets()) })
			if number(out, "status") != tc.status {
				t.Fatalf("status %d body %s", number(out, "status"), str(out, "body"))
			}
			body := mustJSONObject(t, str(out, "body"))
			calls := array(out.Field("search"))
			if tc.name != "budget" && tc.name != "path" && calls.Len() != 0 {
				t.Fatal(protocol.JSONText(calls))
			}
			if tc.status != 200 {
				problem := child(body, "error")
				want := "Upstream model only invoked disallowed web_search tool calls and produced no answer."
				if tc.status == 400 {
					want = "tools.0.web_search_20250305.max_uses: Expected a non-negative safe integer."
				}
				if str(problem, "type") != tc.reason || str(problem, "message") != want {
					t.Fatal(str(out, "body"))
				}
				return
			}
			blocks := array(body.Field("content"))
			if str(body, "stop_reason") != tc.reason || str(object(blocks.At(0)), "type") != "redacted_thinking" {
				t.Fatal(str(out, "body"))
			}
			if tc.text {
				if blocks.Len() != 2 || str(object(blocks.At(1)), "text") != "Kept answer" {
					t.Fatal(str(out, "body"))
				}
				return
			}
			if tc.name == "path" {
				if calls.Len() != 1 || protocol.JSONText(array(calls.At(0)).At(3)) != `{"query":"floway v11","allowedDomains":["floway.example/guide/*/docs"]}` {
					t.Fatal(protocol.JSONText(calls))
				}
				replay, _, msg, err := prepareSearch(fields("messages", j.NewArray(fields("role", "assistant", "content", blocks))))
				if err != nil || msg != "" {
					t.Fatal(msg, err)
				}
				messages := array(replay.Field("messages"))
				result := object(array(object(messages.At(1)).Field("content")).At(0))
				if str(object(array(result.Field("content")).At(0)), "source") != "https://floway.example/guide/v1/docs" {
					t.Fatal(protocol.JSONText(replay))
				}
				return
			}
			if blocks.Len() != 9 || calls.Len() != 2 || number(child(child(body, "usage"), "server_tool_use"), "web_search_requests") != 2 {
				t.Fatal(str(out, "body"), protocol.JSONText(calls))
			}
			for i, code := range []string{"", "too_many_requests", "invalid_tool_input", "max_uses_exceeded"} {
				use, result := object(blocks.At(1+i*2)), object(blocks.At(2+i*2))
				id := fmt.Sprintf("srvtoolu_ws_%d", i)
				if str(use, "type") != "server_tool_use" || str(use, "id") != id || str(result, "type") != "web_search_tool_result" || str(result, "tool_use_id") != id {
					t.Fatal(str(out, "body"))
				}
				if i < 2 && str(object(array(calls.At(i)).At(3)), "query") != tc.queries[i] {
					t.Fatal(protocol.JSONText(calls))
				}
				if i == 0 {
					if protocol.JSONText(result.Field("content")) != "[]" {
						t.Fatal(protocol.JSONText(result))
					}
				} else if str(child(result, "content"), "type") != "web_search_tool_result_error" || str(child(result, "content"), "error_code") != code {
					t.Fatal(protocol.JSONText(result))
				}
			}
		})
	}
}

func TestSearchDomainValidation(t *testing.T) {
	previous, err := core.Registry.ReplaceAllBuiltinsForTesting([]*core.Registration{{Kind: "custom", Pipelines: map[core.ProtocolOp]*p.Pipeline{generate: fixtureUpstream(generate)}}})
	check(t, err)
	defer func() { _, err := core.Registry.ReplaceAllBuiltinsForTesting(previous); check(t, err) }()
	const invalid = ": Expected a list of domains with optional paths."
	const conflict = ": Specify only one of allowed_domains and blocked_domains."
	for _, tc := range []struct{ params, want string }{
		{`"allowed_domains":"example.com"`, ".allowed_domains" + invalid},
		{`"allowed_domains":[1]`, ".allowed_domains" + invalid},
		{`"allowed_domains":[" "]`, ".allowed_domains" + invalid},
		{`"allowed_domains":["good.example","https://example.com"]`, ".allowed_domains" + invalid},
		{`"allowed_domains":["*.example.com"]`, ".allowed_domains" + invalid},
		{`"allowed_domains":["example.com:443"]`, ".allowed_domains" + invalid},
		{`"allowed_domains":["example.com/path?query"]`, ".allowed_domains" + invalid},
		{`"allowed_domains":["example.com/path#fragment"]`, ".allowed_domains" + invalid},
		{`"blocked_domains":["example.com/a\\b"]`, ".blocked_domains" + invalid},
		{`"blocked_domains":["example.com/a\ufeffb"]`, ".blocked_domains" + invalid},
		{`"allowed_domains":[],"blocked_domains":[]`, conflict},
		{`"allowed_domains":1,"blocked_domains":false`, conflict},
		{`"allowed_domains":["example.com"],"blocked_domains":["other.com"]`, conflict},
	} {
		raw := mustJSONObject(t, `{"route":"anthropicMessages","upstreams":[{"id":"up1","models":[{"id":"m","endpoints":{"anthropicMessages":{}},"options":{"anthropicMessagesWebSearch":"shim"}}]}],"request":{"headers":[["content-type","application/json"]],"body":{"model":"m","max_tokens":64,"messages":[{"role":"user","content":"hi"}],"tools":[{"name":"calendar","input_schema":{"type":"object"}},{"type":"web_search_20250305","max_uses":-1,`+tc.params+`}],"tool_choice":{"type":"none"}}},"exchanges":[],"search":{"resolve":{"type":"disabled"}}}`)
		var out *j.Object
		synctest.Test(t, func(t *testing.T) { out = runRoute(t, raw, messageTargets()) })
		problem := child(mustJSONObject(t, str(out, "body")), "error")
		if number(out, "status") != 400 || str(problem, "type") != "invalid_request_error" || str(problem, "message") != "tools.1.web_search_20250305"+tc.want || array(out.Field("search")).Len() != 0 {
			t.Errorf("%s: %s", tc.params, protocol.JSONText(out))
		}
	}
}
