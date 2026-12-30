package copilot

import (
	"context"
	"errors"
	"slices"
	"testing"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func readCopilotEvents(t *testing.T, op core.ProtocolOp, payload *j.Object, frames []string) ([]string, error) {
	t.Helper()
	raw := j.NewObject(j.M("id", "claude-opus-4.8-fast"))
	model := j.NewObject(
		j.M("upstreamModelId", "claude-opus-4.8"),
		j.M("upstreamData", j.NewObject(j.M("rawModels", j.NewArray(raw)))),
	)
	req := p.NewRecord(core.RequestModel.Of(model), core.ObjectPayload.Of(payload))
	def := p.PipelineDef{
		Name:     "copilot-stream",
		Spaces:   []*p.Space{core.UpstreamSpace, op.Space()},
		Request:  p.Spec{core.RequestModel.Required(), core.Payload.Required()},
		Response: core.OperationResponseSpec,
	}
	switch op {
	case core.OpenAIChatCompletions:
		def.Stages = []p.Stage{guardStage(op), core.NewDecodeProtocolResponseStage(op, core.DecodeResponseOptions{})}
	case core.OpenAIResponses:
		req = req.With(core.Action.Of(core.ActionGenerate))
		def.Request = def.Request.With(core.Action.Required())
		def.Stages = []p.Stage{itemIDStage, guardStage(op), core.NewDecodeOpenAIResponsesStage(core.DecodeOpenAIResponsesOptions{})}
	case core.AnthropicMessages:
		def.Stages = []p.Stage{speedStage, thinkingStage, core.NewDecodeProtocolResponseStage(op, core.DecodeResponseOptions{})}
	}
	def.Stages = append(def.Stages, p.MustTerminal(p.TerminalDef{
		Name: "frames", Request: def.Request, Response: p.Spec{core.OutboundHTTPFramed.Required()},
		Execute: func(_ context.Context, _ p.Record, scope *p.StageScope) (p.Record, error) {
			stream, err := p.NewStream(scope, p.StreamOptions{}, func(_ context.Context, _ *p.StageScope, yield p.Yield[common.SSEFrame]) error {
				for _, frame := range frames {
					yield.Ok(common.NewSSEFrame(frame))
				}
				return nil
			})
			if err != nil {
				return p.Record{}, err
			}
			framed := core.FramedResponse{Head: core.ResponseHead{Status: 200}, Events: &stream}
			return p.NewRecord(core.OutboundHTTPFramed.Of(p.OkCarrying(framed))), nil
		},
	}))
	compiled, err := p.Compile(p.MustCompose(def))
	if err != nil {
		t.Fatal(err)
	}
	host := p.NewHost(t.Context(), p.HostOptions{Assertions: p.AssertAlways})
	call := host.Run(compiled, req, nil)
	defer func() {
		if err := errors.Join(host.Cancel(call), host.Close()); err != nil {
			t.Error(err)
		}
		host.DrainBackground()
	}()
	res, err := call.Wait()
	if err != nil {
		t.Fatal(err)
	}
	response := core.Response.Get(res)
	if !response.OK() {
		t.Fatal(response.Err)
	}
	reader, err := response.Value.Body.(p.Stream[*j.Object]).Open(host)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for item, err := range reader.All() {
		if err != nil {
			return got, err
		}
		if !item.OK() {
			t.Fatalf("stream failure after %v: %v", got, item.Err)
		}
		got = append(got, common.JSONText(item.Value))
	}
	return got, nil
}

func TestCopilotStreamEvents(t *testing.T) {
	const (
		chunk     = `{"choices":[{"index":0,"delta":{"content":"hi"}}]}`
		toolCall  = `{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{}"}}]}}]}`
		stop      = `{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`
		usage     = `{"choices":[],"usage":{}}`
		chatError = `{"error":{"message":"busy"}}`
		created   = `{"type":"response.created","response":{"output":[]}}`
		completed = `{"type":"response.completed","response":{"status":"completed","output":[]}}`
		start     = `{"type":"message_start","message":{}}`
		end       = `{"type":"message_stop"}`
	)
	empty := j.NewObject()
	adaptive := j.NewObject(j.M("thinking", j.NewObject(j.M("type", "adaptive"))))
	fast := j.NewObject(j.M("speed", "fast"))
	for _, tc := range []struct {
		name         string
		op           core.ProtocolOp
		payload      *j.Object
		frames, want []string
		failure      string
	}{
		{
			"usage without choices", core.OpenAIChatCompletions, empty,
			[]string{chunk, `{"usage":{}}`, stop},
			[]string{chunk}, "chunk.choices is not iterable",
		},
		{
			"object choices", core.OpenAIChatCompletions, empty,
			[]string{chunk, `{"choices":{}}`, stop},
			[]string{chunk}, "chunk.choices is not iterable",
		},
		{
			"string choices", core.OpenAIChatCompletions, empty,
			[]string{`{"choices":"a"}`, stop},
			nil, "Cannot read properties of undefined (reading 'tool_calls')",
		},
		{
			"null choice", core.OpenAIChatCompletions, empty,
			[]string{`{"choices":[null]}`, stop},
			nil, "Cannot read properties of null (reading 'delta')",
		},
		{
			"filter without delta", core.OpenAIChatCompletions, empty,
			[]string{`{"choices":[{"content_filter_offsets":{}}]}`, stop},
			nil, "Cannot read properties of undefined (reading 'tool_calls')",
		},
		{
			"null finish delta", core.OpenAIChatCompletions, empty,
			[]string{`{"choices":[{"index":0,"delta":null,"finish_reason":"stop"}]}`},
			nil, "Cannot read properties of null (reading 'tool_calls')",
		},
		{
			"top level error", core.OpenAIChatCompletions, empty,
			[]string{`{"type":"error","code":"rate_limit"}`},
			nil, "chunk.choices is not iterable",
		},
		{
			"usage with choices", core.OpenAIChatCompletions, empty,
			[]string{chunk, stop, usage},
			[]string{chunk, stop, usage}, "",
		},
		{
			"tool calls object", core.OpenAIChatCompletions, empty,
			[]string{`{"choices":[{"delta":{"tool_calls":{}}}]}`}, nil, "toolCalls is not iterable",
		},
		{
			"falsy tool calls", core.OpenAIChatCompletions, empty,
			[]string{`{"choices":[{"delta":{"tool_calls":false}}]}`, `{"choices":[{"delta":{"tool_calls":0}}]}`, stop},
			[]string{`{"choices":[{"delta":{"tool_calls":false}}]}`, `{"choices":[{"delta":{"tool_calls":0}}]}`, stop}, "",
		},
		{
			"true tool calls", core.OpenAIChatCompletions, empty,
			[]string{`{"choices":[{"delta":{"tool_calls":true}}]}`}, nil, "toolCalls is not iterable",
		},
		{
			"null tool call", core.OpenAIChatCompletions, empty,
			[]string{`{"choices":[{"delta":{"tool_calls":[null]}}]}`}, nil, "Cannot read properties of null (reading 'function')",
		},
		{
			"tool call", core.OpenAIChatCompletions, empty,
			[]string{toolCall, stop},
			[]string{toolCall, stop}, "",
		},
		{
			"protocol error", core.OpenAIChatCompletions, empty,
			[]string{chatError, stop},
			[]string{chatError}, "",
		},
		{
			"missing output before invalid terminal", core.OpenAIResponses, empty,
			[]string{`{"type":"response.created","response":{}}`, `{"type":"response.completed","response":{}}`},
			nil, "Cannot read properties of undefined (reading 'length')",
		},
		{
			"null response", core.OpenAIResponses, empty,
			[]string{`{"type":"response.created","response":null}`, completed},
			nil, "Cannot read properties of null (reading 'output')",
		},
		{
			"object output", core.OpenAIResponses, empty,
			[]string{`{"type":"response.created","response":{"output":{}}}`, completed},
			nil, "event.response.output.map is not a function",
		},
		{
			"null output", core.OpenAIResponses, empty,
			[]string{`{"type":"response.created","response":{"output":null}}`, completed},
			nil, "Cannot read properties of null (reading 'length')",
		},
		{
			"null fingerprint", core.OpenAIResponses, empty,
			[]string{`{"type":"response.output_item.added","output_index":0,"item":{"type":"program","id":"p","fingerprint":null}}`, completed},
			nil, "Cannot read properties of null (reading 'length')",
		},
		{
			"missing program id and fingerprint", core.OpenAIResponses, empty,
			[]string{`{"type":"response.output_item.added","output_index":0,"item":{"type":"program"}}`, completed},
			nil, "Copilot OpenAI Responses program item has replay state but no upstream id",
		},
		{
			"null agent part before replay state", core.OpenAIResponses, empty,
			[]string{`{"type":"response.output_item.done","output_index":0,"item":{"type":"agent_message","content":[null,{"type":"encrypted_content","encrypted_content":"value"}]}}`, completed},
			nil, "Cannot read properties of null (reading 'type')",
		},
		{
			"agent replay state without id", core.OpenAIResponses, empty,
			[]string{`{"type":"response.output_item.done","output_index":0,"item":{"type":"agent_message","content":[{"type":"encrypted_content","encrypted_content":"value"}]}}`, completed},
			nil, "Copilot OpenAI Responses agent_message item has replay state but no upstream id",
		},
		{
			"object agent content", core.OpenAIResponses, empty,
			[]string{`{"type":"response.output_item.done","output_index":0,"item":{"type":"agent_message","id":"a","content":{}}}`}, nil, "record.content.map is not a function",
		},
		{
			"missing agent content", core.OpenAIResponses, empty,
			[]string{created, `{"type":"response.output_item.done","output_index":0,"item":{"type":"agent_message","id":"a"}}`, completed},
			[]string{`{"type":"response.created","response":{"output":[]},"sequence_number":0}`}, "Cannot read properties of undefined (reading 'map')",
		},
		{
			"missing content block", core.AnthropicMessages, adaptive,
			[]string{start, `{"type":"content_block_start"}`, end},
			[]string{start}, "Cannot read properties of undefined (reading 'type')",
		},
		{
			"missing thinking delta", core.AnthropicMessages, adaptive,
			[]string{start, `{"type":"content_block_delta"}`, end},
			[]string{start}, "Cannot read properties of undefined (reading 'type')",
		},
		{
			"missing fast message", core.AnthropicMessages, fast,
			[]string{`{"type":"message_start"}`, end},
			nil, "Cannot read properties of undefined (reading 'usage')",
		},
		{
			"null fast message", core.AnthropicMessages, fast,
			[]string{`{"type":"message_start","message":null}`, end},
			nil, "Cannot read properties of null (reading 'usage')",
		},
		{
			"fast message", core.AnthropicMessages, fast,
			[]string{start, end},
			[]string{`{"type":"message_start","message":{"usage":{"speed":"fast"}}}`, end}, "",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := readCopilotEvents(t, tc.op, tc.payload, tc.frames)
			if !slices.Equal(got, tc.want) {
				t.Errorf("events = %v, want %v", got, tc.want)
			}
			if tc.failure == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var failure *j.TypeError
			if !errors.As(err, &failure) || failure.Error() != tc.failure {
				t.Errorf("got %T %v, want TypeError %q", err, err, tc.failure)
			}
		})
	}
}

func TestEmptyResponseOutput(t *testing.T) {
	for _, output := range []j.Value{"", j.NewObject(j.M("length", j.Int(0))), j.NewArray()} {
		event := j.NewObject(j.M("type", "response.created"), j.M("response", j.NewObject(j.M("output", output))))
		if got, err := NewStreamItemIDState().NormalizeStreamEvent(event); err != nil || got != event {
			t.Errorf("output %v: %v, %v", output, got, err)
		}
	}
}

func TestNonStringFingerprint(t *testing.T) {
	for _, fingerprint := range []j.Value{true, j.Float(1.5), j.NewArray(), j.NewObject()} {
		item := j.NewObject(j.M("type", "program"), j.M("id", "upstream"), j.M("fingerprint", fingerprint))
		event := j.NewObject(j.M("type", "response.output_item.done"), j.M("output_index", j.Int(0)), j.M("item", item))
		out, err := NewStreamItemIDState().NormalizeStreamEvent(event)
		if err != nil {
			t.Fatal(err)
		}
		public := child(out, "item")
		if _, ok := public.String("fingerprint"); !ok {
			t.Errorf("fingerprint %v is not wrapped: %v", fingerprint, public.Field("fingerprint"))
		}
		body, err := RestoreInputItemIDs(j.NewObject(j.M("input", j.NewArray(public))))
		if err != nil {
			t.Fatal(err)
		}
		if id := obj(array(body, "input").At(0)).Field("id"); id != "upstream" {
			t.Errorf("fingerprint %v: replayed id = %v", fingerprint, id)
		}
	}
}

func TestNullCompactionOutputItem(t *testing.T) {
	compaction := j.NewObject(j.M("type", "compaction"), j.M("encrypted_content", "x"))
	for _, output := range []*j.Array{j.NewArray(compaction, nil), j.NewArray(nil)} {
		_, err := CompactionResponse(j.NewArray(), j.NewObject(j.M("output", output)))
		var failure *j.TypeError
		if !errors.As(err, &failure) || failure.Error() != "Cannot read properties of null (reading 'type')" {
			t.Errorf("got %T %v", err, err)
		}
	}
}
