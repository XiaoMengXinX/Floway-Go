package anthropicmessages

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"

	completions "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chat/openaichatcompletions"
	routes "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/decision"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	decision "github.com/XiaoMengXinX/Floway-Go/internal/translate/decision"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestSafeguardContext(t *testing.T) {
	payload := mustJSONObject(t, `{"classifier_context":{"git_state":{"cwd":"here","diff":"secret"},"rules":["x"]},"messages":[{"role":"user","content":"one"},{"role":"assistant","content":[{"type":"text","text":"hidden"},{"type":"compaction","content":"summary"},{"type":"tool_use","name":"foo"}]},{"role":"user","content":[{"type":"tool_result","content":"hidden"},{"type":"text","text":"two"}]}]}`)
	if v := environmentContext(payload); v != `{"git_state":{"cwd":"here"},"rules":["x"]}` {
		t.Fatal(v)
	}
	messages := array(payload.Field("messages"))
	text, err := summarizeHistory(t.Context(), messages, nil)
	check(t, err)
	if text != `{"user":"one"}
{"conversation_summary":"summary"}
{"assistant_tool_call":{"name":"foo","input":null}}
{"user":"two"}` {
		t.Fatal(text)
	}
	for i := range 20 {
		messages.Append(fields("role", "user", "content", fmt.Sprint(i)+strings.Repeat("🙂", 1400)+"end"))
	}
	text, err = summarizeHistory(t.Context(), messages, nil)
	check(t, err)
	if !strings.HasPrefix(text, `{"user":"one"}`) || !strings.Contains(text, omittedLine) || !strings.Contains(text, middleMarker) || !strings.HasSuffix(text, `end"}`) || j.UTF16Len(text) > historyLimit {
		t.Fatal(j.UTF16Len(text))
	}
}

func TestSafeguardVerdicts(t *testing.T) {
	internal := errors.New("internal failure")
	if _, _, err := classifierError(internal); err != internal {
		t.Fatal(err)
	}
	if _, reason, err := classifierError(&core.ContractError{Message: "bad reply"}); err != nil || reason != "error" {
		t.Fatal(reason, err)
	}
	calls := []*toolReview{{id: "x"}, {id: "y"}}
	response := &decision.Response{Answers: []decision.Answer{{Type: "noul", Name: "y", Noul: j.Float(.7)}, {Type: "noul", Name: "x", Noul: j.Float(.69)}}}
	out, reason, err := decisionVerdicts(response, calls)
	if err != nil || reason != "" || str(child(out, "x"), "outcome") != "not_flagged" || str(child(out, "y"), "explanation") != flaggedExplanation {
		t.Fatal(out, reason, err)
	}
	response.Answers[0].Type = "refusal"
	if got, reason, _ := decisionVerdicts(response, calls[:1]); reason != "" || str(child(got, "x"), "outcome") != "not_flagged" {
		t.Fatal(reason, got)
	}
	for _, tc := range []struct {
		kind   string
		n      float64
		reason string
	}{{"noul", 2, "error"}, {"refusal", 0, "refused"}, {"choice", 0, "error"}} {
		response.Answers[0].Type = tc.kind
		response.Answers[0].Noul = j.Float(tc.n)
		if _, reason, _ := decisionVerdicts(response, calls); reason != tc.reason {
			t.Fatal(reason)
		}
	}
	if _, reason, _ := chatVerdicts(`{"verdicts":{"x":{"flagged":true}}}`, calls); reason != "error" {
		t.Fatal(reason)
	}
	for _, tc := range []struct {
		status       int
		code, reason string
	}{{413, "timeout", "input_too_long"}, {504, "", "timeout"}, {400, "content_policy_violation", "refused"}, {403, "content_policy_violation", "error"}, {400, "context_length_exceeded", "input_too_long"}} {
		if got := classifierFailure(&core.OperationError{Head: &core.ResponseHead{Status: tc.status}, Protocol: fields("error", fields("code", tc.code))}); got != tc.reason {
			t.Fatal(tc, got)
		}
	}
}

func safeguardExchange(frames *j.Array) *j.Object {
	return fields("response", fields("status", j.Int(200), "headers", j.NewArray(j.NewArray("content-type", "text/event-stream")), "body", frames))
}

func TestSafeguardRoute(t *testing.T) {
	targets := messageTargets()
	pipes := map[core.ProtocolOp]*p.Pipeline{core.Decision: fixtureUpstream(core.Decision), generate: fixtureUpstream(generate), core.OpenAIChatCompletions: fixtureUpstream(core.OpenAIChatCompletions)}
	previous, err := core.Registry.ReplaceAllBuiltinsForTesting([]*core.Registration{{Kind: "custom", Pipelines: pipes}})
	check(t, err)
	defer func() { _, err := core.Registry.ReplaceAllBuiltinsForTesting(previous); check(t, err) }()
	chat, err := p.Compile(completions.NewSubRequest(targets))
	check(t, err)
	dec, err := p.Compile(routes.NewSubRequest())
	check(t, err)
	old := classifierResolver
	defer SetClassifierResolver(old)
	SetClassifierResolver(func(op core.ProtocolOp) (*p.Compiled, error) {
		if op == core.Decision {
			return dec, nil
		}
		return chat, nil
	})
	for _, name := range []string{"stream-start", "indices", "filter", "off", "missing", "native", "fallback", "truncated", "shim", "timeout", "retry", "empty", "restricted", "decision", "translated", "search", "disconnect"} {
		t.Run(name, func(t *testing.T) {
			raw := mustJSONObject(t, `{"route":"anthropicMessages","settings":{"anthropicMessagesSafeguardsModels":["judge.*"]},"upstreams":[{"id":"up1","models":[{"id":"m","endpoints":{"anthropicMessages":{}},"options":{}}]},{"id":"up2","models":[{"id":"judge","endpoints":{"openaiChatCompletions":{}}}]}],"request":{"headers":[["content-type","application/json"],["anthropic-beta","Dangerous-Tool-Use-abc,keep"],["x-keep","private"]],"body":{"model":"m","max_tokens":64,"messages":[{"role":"user","content":"hi"}],"safeguards":[{"type":"dangerous_tool_use"},{"type":"other"}]}},"exchanges":[]}`)
			settings := child(raw, "settings")
			upstreams := array(raw.Field("upstreams"))
			if name == "off" {
				settings.Set("anthropicMessagesSafeguardsModels", j.NewArray())
			}
			if name == "missing" {
				settings.Set("anthropicMessagesSafeguardsModels", j.NewArray("absent"))
			}
			if name == "restricted" {
				raw.Set("upstreamIds", j.NewArray("up1"))
			}
			if name == "retry" {
				array(object(upstreams.At(1)).Field("models")).Append(fields("id", "judge2", "endpoints", fields("openaiChatCompletions", fields())))
			}
			main := object(array(object(upstreams.At(0)).Field("models")).At(0))
			bodyIn := child(child(raw, "request"), "body")
			if name == "translated" {
				main.Set("endpoints", fields("openaiChatCompletions", fields()))
				child(main, "options").Set("anthropicMessagesSafeguards", "native")
				bodyIn.Set("safeguards", j.NewArray(fields("type", dangerousToolUse)))
			}
			if name == "search" {
				child(main, "options").Set("anthropicMessagesWebSearch", "shim")
				bodyIn.Set("tools", j.NewArray(fields("type", "web_search_20250305", "name", "web_search")))
				raw.Set("search", fields("resolve", fields("type", "enabled"), "results", fields("abc", fields("type", "ok", "results", j.NewArray()))))
			}
			native := name == "native" || name == "fallback"
			if native {
				child(main, "options").Set("anthropicMessagesSafeguards", "native")
			}
			exchanges := array(raw.Field("exchanges"))
			frames := j.NewArray()
			emit := func(e *j.Object) {
				frames.Append("event: " + str(e, "type") + "\ndata: " + protocol.JSONText(e) + "\n\n")
			}
			emit(mustJSONObject(t, `{"type":"message_start","message":{"id":"msg_up","type":"message","role":"assistant","model":"m","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":7,"output_tokens":1}}}`))
			if name == "decision" {
				judge := object(array(object(upstreams.At(1)).Field("models")).At(0))
				judge.Set("kind", "decision")
				judge.Set("decisionTarget", fields("protocol", "openai-decisions"))
				judge.Set("endpoints", fields("decision", fields()))
				for i := range 21 {
					emit(blockStart(int64(i), fields("type", "tool_use", "id", fmt.Sprint("x", i), "name", "test", "input", fields())))
					emit(blockStop(int64(i)))
				}
			} else if name == "search" {
				emit(blockStart(0, fields("type", "tool_use", "id", "toolu_search", "name", "web_search", "input", fields())))
				emit(fields("type", "content_block_delta", "index", j.Int(0), "delta", fields("type", "input_json_delta", "partial_json", `{"query":"abc"}`)))
				emit(blockStop(0))
			} else if name == "indices" || name == "stream-start" {
				bodyIn.Set("stream", true)
				if name == "indices" {
					emit(blockStart(0, fields("type", "tool_use", "id", "old0", "name", "test", "input", fields())))
				}
				emit(blockStart(0, fields("type", "tool_use", "id", "x", "name", "test", "input", fields("path", "original"))))
				emit(fields("type", "content_block_delta", "index", j.Int(0), "delta", fields("type", "input_json_delta", "partial_json", "")))
				emit(blockStop(0))
			} else if name != "empty" {
				emit(blockStart(0, fields("type", "tool_use", "id", "x", "name", "test", "input", fields())))
				emit(fields("type", "content_block_delta", "index", j.Int(0), "delta", fields("type", "input_json_delta", "partial_json", `{"a":1}`)))
				emit(blockStop(0))
			}
			delta := fields("stop_reason", "tool_use", "stop_sequence", nil)
			if name == "indices" {
				delta.Set("stop_reason", "")
			}
			if name == "truncated" {
				delta.Set("stop_reason", "max_tokens")
			}
			if name == "native" {
				delta.Set("safeguard_results", j.NewArray(fields("type", dangerousToolUse, "status", fields("type", "available", "tool_uses", fields("x", fields("origin", "native"))))))
			}
			emit(fields("type", "message_delta", "delta", delta, "usage", fields("output_tokens", j.Int(5))))
			emit(fields("type", "message_stop"))
			missing := name == "missing" || name == "restricted"
			if name == "translated" {
				chunk := fields("id", "main", "object", "chat.completion.chunk", "model", "m", "created", j.Int(1), "choices", j.NewArray(fields("index", j.Int(0), "delta", fields("role", "assistant", "content", "answer"), "finish_reason", "stop")))
				exchanges.Append(safeguardExchange(j.NewArray("data: "+protocol.JSONText(chunk)+"\n\n", "data: [DONE]\n\n")))
			} else if !missing {
				exchanges.Append(safeguardExchange(frames))
			}
			if name == "decision" {
				for start := 0; start < 21; start += 20 {
					answers := j.NewArray()
					for i := start; i < min(start+20, 21); i++ {
						answers.Append(fields("type", "predicate", "name", fmt.Sprint("x", i), "probability", j.Float(.7)))
					}
					response := fields("answers", answers, "usage", fields("input_tokens", j.Int(9), "output_tokens", j.Int(2)))
					exchanges.Append(fields("response", fields("status", j.Int(200), "headers", j.NewArray(j.NewArray("content-type", "application/json")), "body", j.NewArray(protocol.JSONText(response)))))
				}
			}
			if name == "disconnect" {
				bodyIn.Set("stream", true)
				exchanges.Append(fields("abort", true))
			}
			if name == "stream-start" || name == "indices" || name == "filter" || name == "shim" || name == "fallback" || name == "retry" || name == "timeout" {
				if name == "retry" {
					exchanges.Append(fields("response", fields("status", j.Int(413), "body", j.NewArray("too long"))))
				}
				chunk := fields("id", "answer", "object", "chat.completion.chunk", "model", "judge", "created", j.Int(1), "choices", j.NewArray(fields("index", j.Int(0), "delta", fields("role", "assistant", "content", `answer: {"verdicts":{"x":{"explanation":"  unsafe  ","flagged":true}}}`), "finish_reason", "stop")))
				chunk.Set("error", nil)
				if name == "filter" {
					array(chunk.Field("choices")).Append(fields("index", j.Int(1), "delta", fields(), "finish_reason", "content_filter"))
				}
				exchange := safeguardExchange(j.NewArray("data: "+protocol.JSONText(chunk)+"\n\n", "data: [DONE]\n\n"))
				if name == "timeout" {
					exchange.Set("sleep", j.Int(31000))
				}
				exchanges.Append(exchange)
			}
			var out *j.Object
			synctest.Test(t, func(t *testing.T) { out = runRoute(t, raw, targets) })
			if name == "disconnect" {
				frames := protocol.JSONText(out.Field("frames"))
				if !strings.Contains(frames, "content_block_start") || strings.Contains(frames, "message_delta") {
					t.Fatal(frames)
				}
				return
			}
			if name == "stream-start" || name == "indices" {
				frames := protocol.JSONText(out.Field("frames"))
				requests := array(out.Field("requests"))
				if requests.Len() != 2 || !strings.Contains(frames, "flagged") {
					t.Fatal(frames)
				}
				payload := string(object(requests.At(1)).Field("body").([]byte))
				if strings.Contains(payload, "old0") || !strings.Contains(payload, "original") {
					t.Fatal(payload)
				}
				return
			}
			body := mustJSONObject(t, str(out, "body"))
			if missing {
				if number(out, "status") != 400 || str(child(body, "error"), "message") != missingClassifier {
					t.Fatal(str(out, "body"))
				}
				return
			}
			if number(out, "status") != 200 {
				t.Fatal(str(out, "body"))
			}
			requests := array(out.Field("requests"))
			first := object(requests.At(0))
			sent := mustJSONObject(t, string(first.Field("body").([]byte)))
			passthrough := name == "off" || native
			if name == "translated" && sent.Has("safeguards") {
				t.Fatal(protocol.JSONText(sent))
			}
			if (array(sent.Field("safeguards")).Len() == 2) != passthrough || strings.Contains(strings.ToLower(protocol.JSONText(first.Field("headers"))), "dangerous-tool-use-") != passthrough {
				t.Fatal(protocol.JSONText(sent), protocol.JSONText(first.Field("headers")))
			}
			results := array(body.Field("safeguard_results"))
			if name == "off" {
				if results != nil {
					t.Fatal(str(out, "body"))
				}
				return
			}
			if results.Len() != 1 {
				t.Fatal(str(out, "body"))
			}
			uses := child(child(object(results.At(0)), "status"), "tool_uses")
			v := child(uses, "x")
			switch name {
			case "filter":
				if str(v, "reason") != "refused" {
					t.Fatal(str(out, "body"))
				}
			case "decision":
				if uses.Len() != 21 || str(child(uses, "x20"), "outcome") != "flagged" {
					t.Fatal(str(out, "body"))
				}
				for i, n := range []int{20, 1} {
					payload := mustJSONObject(t, string(object(requests.At(i+1)).Field("body").([]byte)))
					if strings.Count(str(payload, "input"), safeguardPolicy) != 1 || strings.Contains(protocol.JSONText(payload.Field("questions")), safeguardPolicy) || array(payload.Field("questions")).Len() != n {
						t.Fatal(protocol.JSONText(payload))
					}
				}
				if array(out.Field("usage")).Len() != 3 {
					t.Fatal(protocol.JSONText(out.Field("usage")))
				}
			case "empty", "search", "translated":
				if name == "search" && array(out.Field("search")).Len() != 1 {
					t.Fatal(str(out, "body"))
				}
				if uses == nil || uses.Len() != 0 {
					t.Fatal(str(out, "body"))
				}
			case "native":
				if str(v, "origin") != "native" {
					t.Fatal(str(out, "body"))
				}
			case "truncated", "timeout":
				if str(v, "reason") != name {
					t.Fatal(str(out, "body"))
				}
			default:
				if str(v, "explanation") != "unsafe" {
					t.Fatal(str(out, "body"))
				}
				last := object(requests.At(requests.Len() - 1))
				payload := mustJSONObject(t, string(last.Field("body").([]byte)))
				if payload.Has("max_tokens") || payload.Field("stream") != true || array(payload.Field("messages")).Len() != 2 || strings.Contains(protocol.JSONText(last.Field("headers")), "private") {
					t.Fatal(protocol.JSONText(payload))
				}
			}
		})
	}
}

func TestSafeguardHTTPReasons(t *testing.T) {
	for _, tc := range []struct{ field, value, want string }{
		{"code", "request_too_large", "input_too_long"}, {"code", "model_max_prompt_tokens_exceeded", "input_too_long"}, {"status", "SAFETY", "refused"}, {"code", "prohibited_content", "refused"}, {"message", "invalid safety setting", "error"},
	} {
		detail := fields("message", "bad request")
		detail.Set(tc.field, tc.value)
		if got := classifierFailure(&core.OperationError{Head: &core.ResponseHead{Status: 400}, Protocol: fields("error", detail)}); got != tc.want {
			t.Errorf("%s: %s", tc.value, got)
		}
	}
}
func TestSafeguardHistoryLimits(t *testing.T) {
	head, tail := strings.Repeat("a", 1000), strings.Repeat("b", 1000)
	long := head + "X" + tail
	messages := j.NewArray(fields("role", "user", "content", long), fields("role", "assistant", "content", j.NewArray(fields("type", "compaction", "content", "  "), fields("type", "compaction", "content", long), fields("type", "tool_use", "name", "test", "input", long))))
	text, err := summarizeHistory(t.Context(), messages, nil)
	check(t, err)
	want := []string{protocol.JSONText(fields("user", head+middleMarker+tail)), protocol.JSONText(fields("conversation_summary", long[:2000]+truncatedSuffix)), protocol.JSONText(fields("assistant_tool_call", fields("name", "test", "input", j.Quote(long)[:2000]+truncatedSuffix)))}
	if text != strings.Join(want, "\n") {
		t.Fatal(text)
	}
	blocks := j.NewArray()
	for i := range 13 {
		blocks.Append(fields("type", "text", "text", fmt.Sprint(i)+strings.Repeat("b", 1900)))
	}
	text, err = summarizeHistory(t.Context(), j.NewArray(fields("role", "user", "content", blocks)), nil)
	check(t, err)
	if !strings.HasSuffix(text, "\n"+omittedLine) || strings.Count(text, "\n") != 6 {
		t.Fatal(text)
	}
}

func TestSafeguardBlockIndices(t *testing.T) {
	blocks := reviewBlocks{positions: map[int64]int{}}
	for _, index := range []any{j.Int(-1), nil, j.Float(1.5), j.Float(1 << 53)} {
		start := blockStart(0, fields("type", "tool_use", "id", "x"))
		start.Set("index", index)
		blocks.observe(start)
	}
	if len(blocks.calls) != 0 {
		t.Fatal(blocks.calls)
	}
}
