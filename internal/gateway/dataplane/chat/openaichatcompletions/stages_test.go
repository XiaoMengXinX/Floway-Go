package openaichatcompletions

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	chat "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func stageRequest(o *j.Object) p.Record {
	var req p.Record
	for key, v := range o.All() {
		switch key {
		case "upstream":
			req = req.With(core.Upstream.Of(&shared.UpstreamSnapshot{ID: text(object(v), "id"), Kind: "custom", Version: 1}))
		case "candidate":
			req = req.With(common.Candidate.Of(catalog.ModelCandidate{Rules: child(object(v), "rules")}))
		case "model":
			req = req.With(core.RequestModel.Of(model(object(v))))
		default:
			req = req.With(p.F(key, v))
		}
	}
	return req
}

func downstream(scope *p.StageScope, reply *j.Object, cancel context.CancelCauseFunc) (p.Record, error) {
	if problem, ok := reply.Object("err"); ok {
		failure := &core.OperationError{Kind: core.FailureKind(text(problem, "kind")), Protocol: problem.Field("error")}
		if head, ok := problem.Object("head"); ok {
			status, _ := j.ReadSafeInteger(head.Field("status"))
			failure.Head = &core.ResponseHead{Status: int(status), Headers: coretest.Headers(head.Field("headers"))}
		}
		if reason, ok := problem.Get("reason"); ok {
			failure.Cause = &p.Thrown{Value: reason}
		}
		return p.NewRecord(core.Response.Of(p.Err[core.OperationResponse](failure))), nil
	}
	body, err := p.NewStream(scope, p.StreamOptions{}, func(ctx context.Context, _ *p.StageScope, y p.Yield[*j.Object]) error {
		for _, v := range array(reply, "items").All() {
			item := object(v)
			switch {
			case item.Has("$err"):
				e := child(item, "$err")
				y.Err(&protocol.StreamError{Kind: protocol.StreamErrorKind(text(e, "kind")), Message: text(e, "message")})
				return nil
			case item.Has("abort") || item.Has("abortSilently"):
				cancel(errors.New("client gone"))
				<-ctx.Done()
				if item.Has("abort") {
					y.Err(protocol.AbortedStreamError(ctx))
				}
				return nil
			default:
				y.Ok(item)
			}
		}
		return nil
	})
	head := core.ResponseHead{Status: 200, Headers: p.Headers{p.Plain("x-up", "1")}}
	return p.NewRecord(core.Response.Of(core.OperationOK(head, body))), err
}

func readStage(t *testing.T, host *p.Host, r core.OperationResult, out *j.Object) error {
	if r.Err != nil {
		out.Set("error", coretest.Value(r.Err))
		return nil
	}
	out.Set("head", coretest.Value(r.Value.Head))
	stream, ok := p.AsStream[*j.Object](r.Value.Body)
	if !ok {
		out.Set("scalar", r.Value.Body)
		return nil
	}
	items := j.NewArray()
	out.Set("items", items)
	reader, err := stream.Open(host)
	if err != nil {
		return err
	}
	defer reader.Discard()
	for item, err := range reader.All() {
		if err != nil {
			return err
		}
		if item.Err != nil {
			var failure *protocol.StreamError
			if !errors.As(item.Err, &failure) {
				t.Fatal(item.Err)
			}
			detail := fields("kind", string(failure.Kind))
			if failure.Message != "" {
				detail.Set("message", failure.Message)
			}
			if failure.Cause != nil {
				detail.Set("reason", coretest.Value(failure.Cause))
			}
			items.Append(fields("$err", detail))
		} else {
			items.Append(item.Value)
		}
	}
	return nil
}

func stageVector(c *testvec.Case) {
	stages := map[string]*p.Step{
		"collectOpenAIChatCompletionsStreamStage":       CollectStreamStage,
		"normalizeOpenAIChatCompletionsStreamStage":     NormalizeStreamStage,
		"shapeOpenAIChatCompletionsRequestStage":        ShapeRequestStage,
		"shimOpenAIChatCompletionsCustomToolStage":      ShimCustomToolStage,
		"stampOpenAIChatCompletionsAffinityEgressStage": StampAffinityEgressStage,
	}
	stage := stages[text(c.Raw, "stage")]
	req := stageRequest(object(c.Field("request")))
	var request p.Spec
	for k := range req.All() {
		request = append(request, p.NewKey[any](k).Required())
	}
	key := core.Response
	if stage == CollectStreamStage {
		key = common.InboundResponse
	}
	replies := c.Field("downstream").(*j.Array)
	calls := j.NewArray()
	out := fields("downstream", calls)
	synctest.Test(c.TB.(*testing.T), func(t *testing.T) {
		ctx, cancel := context.WithCancelCause(t.Context())
		defer cancel(nil)
		tail := p.MustTerminal(p.TerminalDef{Name: "stub", Response: common.GatewayCoreResponse, Execute: func(_ context.Context, req p.Record, scope *p.StageScope) (p.Record, error) {
			if _, ok := common.Stream.Lookup(req); ok {
				return p.Record{}, errors.New("stream key not consumed")
			}
			v, ok := core.Payload.Lookup(req)
			if !ok {
				v = j.Undefined
			}
			i := calls.Len()
			calls.Append(v)
			if i >= replies.Len() {
				return p.Record{}, errors.New("unexpected next")
			}
			return downstream(scope, object(replies.At(i)), cancel)
		}})
		entry, err := p.Compile(p.MustCompose(p.PipelineDef{Name: "stage", Spaces: []*p.Space{common.GatewaySpace, core.UpstreamSpace, op.Space()}, Request: request, Response: p.Spec{key.Required()}, Stages: []p.Stage{stage, tail}}))
		check(t, err)
		host := p.NewHost(ctx, p.HostOptions{OnBackgroundError: func(err error, _ p.BackgroundErrorSource) error { t.Error(err); return err }})
		services := &common.GatewayServices{Auth: &common.GatewayAuth{APIKey: &repo.APIKey{ServerSecret: serverSecret}}}
		call := host.Run(entry, req, services)
		res, err := call.Wait()
		if err == nil {
			err = readStage(t, host, key.Get(res), out)
		}
		if err != nil {
			out.Set("thrown", errorValue(err))
		}
		check(t, host.Cancel(call))
		check(t, host.Close())
		host.DrainBackground()
	})
	if calls.Len() != replies.Len() && c.Raw.Field("allowUnused") != true {
		c.Error("unused downstream replies")
	}
	compareGolden(c, out, nil)
}

func TestAffinityTerminalDiscardFailure(t *testing.T) {
	refused, terminal := errors.New("refused"), errors.New("terminal")
	host := p.NewHost(t.Context(), p.HostOptions{WaitUntil: func(*p.Task) error { return refused }})
	defer host.DrainBackground()
	defer host.Close()
	tail := p.MustTerminal(p.TerminalDef{Name: "source", Response: common.GatewayCoreResponse, Execute: func(_ context.Context, _ p.Record, scope *p.StageScope) (p.Record, error) {
		source, err := p.NewStream(scope, p.StreamOptions{}, func(_ context.Context, _ *p.StageScope, y p.Yield[*j.Object]) error { y.Err(terminal); return nil })
		if err != nil {
			return p.Record{}, err
		}
		body, err := wrapAffinityEgress(scope, source, chat.AffinityEgressOptions{})
		return p.NewRecord(core.Response.Of(core.OperationOK(core.ResponseHead{Status: 200}, body))), err
	}})
	entry, err := p.Compile(p.MustCompose(p.PipelineDef{Name: "egress", Spaces: []*p.Space{common.GatewaySpace}, Response: common.GatewayCoreResponse, Stages: []p.Stage{tail}}))
	check(t, err)
	call := host.Run(entry, p.Record{}, nil)
	defer host.Cancel(call)
	res, err := call.Wait()
	check(t, err)
	body, _ := p.AsStream[*j.Object](core.Response.Get(res).Value.Body)
	reader, err := body.Open(host)
	check(t, err)
	item, ok, err := reader.Next()
	if !ok || err != nil || item.Err != terminal {
		t.Fatalf("terminal: %v %v %v", item, ok, err)
	}
	if _, _, err := reader.Next(); err != refused {
		t.Fatalf("got %v, want %v", err, refused)
	}
}

func TestLazyChatParse(t *testing.T) {
	text := j.NewText(j.BlobChunk(j.BlobRef{FileKey: "prompt", Encoding: j.BlobUTF8, RawByteLength: 3, TextByteLength: 3, JSONEscapedByteLength: 3}))
	messages := j.NewArray(j.NewObject(j.M("role", "user"), j.M("content", text)))
	prediction := j.NewObject(j.M("type", "content"), j.M("content", text))
	input := j.NewObject(j.M("model", "m"), j.M("messages", messages), j.M("prediction", prediction))
	var payload *j.Object
	var model string
	tail := p.MustTerminal(p.TerminalDef{Name: "capture", Response: common.InboundHTTPResponse, Execute: func(_ context.Context, req p.Record, _ *p.StageScope) (p.Record, error) {
		payload = core.ObjectPayload.Get(req)
		model = common.ModelID.Get(req)
		return common.JSONErrorHTTPResponse(200, j.NewObject(), nil), nil
	}})
	entry, err := p.Compile(p.MustCompose(p.PipelineDef{Name: "parse", Spaces: []*p.Space{common.GatewaySpace, core.UpstreamSpace, op.Space(), openaiStreamUsageSpace}, Request: common.InboundHTTPRequest, Response: common.InboundHTTPResponse, Stages: []p.Stage{ParseHTTPStage, tail}}))
	check(t, err)
	host := p.NewHost(t.Context(), p.HostOptions{})
	req := p.NewRecord(common.InboundHTTPURL.Of("/chat/completions"), common.InboundHTTPMethod.Of("POST"), core.InboundHTTPHeaders.Of(p.Headers{}), common.InboundHTTPBody.Of(common.HTTPRequestBody{Kind: common.BodyJSON, Value: input}))
	call := host.Run(entry, req, &common.GatewayServices{})
	_, err = call.Wait()
	check(t, host.Cancel(call))
	check(t, host.Close())
	check(t, err)
	if model != "m" || payload.Has("model") || payload.Field("messages") != messages || payload.Field("prediction") != prediction {
		t.Fatal("expected separate model and original lazy messages and prediction")
	}
}

func TestCollectorIgnoresNullFunctionCall(t *testing.T) {
	collector := createCollector(core.ResponseHead{}, nil)
	for _, delta := range []*j.Object{
		fields("content", "hel", "function_call", nil),
		fields("function_call", fields("name", "lookup", "arguments", "{")),
		fields("content", "lo", "function_call", nil),
		fields("function_call", fields("arguments", "}")),
	} {
		choice := fields("index", j.Int(0), "delta", delta)
		check(t, collector.Push(fields("choices", j.NewArray(choice))))
	}
	result, err := collector.Finish()
	check(t, err)
	check(t, result.Err)
	choices, _ := result.Value.Array("choices")
	message := child(object(choices.At(0)), "message")
	if message.Field("content") != "hello" || !j.Equal(message.Field("function_call"), fields("name", "lookup", "arguments", "{}")) {
		t.Fatal(protocol.JSONText(message))
	}
}

func TestDisabledSidecarPreservesNativeStream(t *testing.T) {
	delta := fields("reasoning_opaque", "opaque",
		"reasoning_details", j.NewArray(nil, fields("type", "reasoning.encrypted", "data", "ciphertext")),
		"thinking_blocks", j.NewArray("raw", fields("type", "redacted_thinking", "data", "secret")))
	event := fields("choices", j.NewArray(fields("index", j.Int(0), "delta", delta, "finish_reason", nil)))
	tail := p.MustTerminal(p.TerminalDef{Name: "native", Response: common.GatewayCoreResponse, Execute: func(_ context.Context, _ p.Record, scope *p.StageScope) (p.Record, error) {
		return downstream(scope, fields("items", j.NewArray(event)), nil)
	}})
	entry, err := p.Compile(p.MustCompose(p.PipelineDef{Name: "egress", Spaces: []*p.Space{common.GatewaySpace, core.UpstreamSpace, op.Space()},
		Request:  p.Spec{common.Candidate.Required(), core.Upstream.Required(), core.RequestModel.Required()},
		Response: common.GatewayCoreResponse, Stages: []p.Stage{StampAffinityEgressStage, tail}}))
	check(t, err)
	host := p.NewHost(t.Context(), p.HostOptions{})
	defer host.DrainBackground()
	defer host.Close()
	settings := &contracts.ClientSettings{}
	settings.OpenAIChatCompletionsRoundTripSidecar.Value = "off"
	req := stageRequest(fields("candidate", fields(), "upstream", fields(), "model", fields()))
	call := host.Run(entry, req, &common.GatewayServices{Auth: &common.GatewayAuth{ClientSettings: settings}})
	defer host.Cancel(call)
	res, err := call.Wait()
	check(t, err)
	out := fields()
	check(t, readStage(t, host, core.Response.Get(res), out))
	if items := array(out, "items"); items.Len() != 1 || items.At(0) != event {
		t.Fatalf("unexpected native stream: %v", items)
	}
}
