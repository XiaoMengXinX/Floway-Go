package core_test

import (
	"context"
	"regexp"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

var extraNeeds = pipeline.Spec{pipeline.NewKey[any]("p.a").Required(), pipeline.NewKey[any]("p.b").Optional()}

func slots(spec pipeline.Spec) *jsonx.Array {
	result := jsonx.NewArray()
	for _, slot := range spec {
		presence := "required"
		if slot.Presence == pipeline.Optional {
			presence = "optional"
		}
		result.Append(jsonx.NewArray(slot.Key, presence))
	}
	return result
}
func edge(e pipeline.Edge) *jsonx.Object {
	keys := jsonx.NewArray()
	for _, key := range e.Consumes {
		keys.Append(key.Name())
	}
	return obj("needs", slots(e.Needs), "provides", slots(e.Provides), "consumes", keys)
}
func stagePorts(c *testvec.Case) {
	symbol, _ := c.Raw.String("symbol")
	label, _ := c.Raw.String("name")
	_, op, _ := strings.Cut(label, " ")
	var name string
	var needs pipeline.Spec
	var consumes pipeline.Keys
	if strings.Contains(label, "named") {
		name = "x"
	}
	if strings.Contains(label, "with needs") {
		needs = extraNeeds
	}
	if strings.Contains(label, "and consumes") {
		consumes = pipeline.Keys{pipeline.NewKey[any]("p.a")}
	}
	var def any
	switch symbol {
	case "UPSTREAM_REQUEST":
		def = core.UpstreamRequest
	case "UPSTREAM_ANTHROPIC_REQUEST":
		def = core.UpstreamAnthropicRequest
	case "UPSTREAM_OPENAI_RESPONSES_REQUEST":
		def = core.UpstreamOpenAIResponsesRequest
	case "OPERATION_RESPONSE":
		def = core.OperationResponseSpec
	case "sendHttpStage":
		def = core.TestSendDef
	case "readHttpResponseStage":
		def = core.TestReadDef
	case "attachAnthropicBetaHeaderStage":
		def = core.TestAttachDef
	case "createFilterInboundHeadersStage":
		def = core.TestFilterDef(name)
	case "createBuildHttpRequestStage":
		def = core.TestBuildDef(core.ProtocolOp(op), core.BuildHTTPRequestOptions{Name: name, Needs: needs, Consumes: consumes})
	case "createDecodeProtocolResponseStage":
		def = core.TestDecodeDef(core.ProtocolOp(op), core.DecodeResponseOptions{Name: name})
	case "createDecodeOpenAIResponsesStage":
		def = core.TestResponsesDef(core.DecodeOpenAIResponsesOptions{Name: name})
	case "createSendOpenAIResponsesWebSocketStage":
		def = core.TestWSDef(core.SendResponsesWebSocketOptions{Name: name, Needs: needs})
	case "createManageOpenAIResponsesSessionBranch":
		def = core.TestSessionDef(core.ResponsesSessionOptions{Name: "x", Needs: needs})
	}
	var got any
	switch d := def.(type) {
	case pipeline.Spec:
		got = slots(d)
	case pipeline.TerminalDef:
		got = obj("kind", "terminal", "name", d.Name, "request", slots(d.Request), "response", slots(d.Response))
	case pipeline.StepDef:
		got = obj("kind", "step", "name", d.Name, "request", edge(d.Request), "response", edge(d.Response), "shortCircuit", shortCircuit(d.ShortCircuit))
	case pipeline.BranchDef:
		edges := jsonx.NewObject()
		for _, e := range d.Edges {
			req := edge(e.Request)
			req.Delete("needs")
			edges.Set(e.Name, obj("request", req, "response", edge(e.Response)))
		}
		got = obj("kind", "branch", "name", d.Name, "request", slots(d.Request), "shortCircuit", shortCircuit(d.ShortCircuit), "edges", edges)
	default:
		c.Fatalf("unexpected stage %q", label)
	}
	c.Check(got, nil)
}
func shortCircuit(s pipeline.Spec) any {
	if s == nil {
		return nil
	}
	return slots(s)
}

func requestStage(c *testvec.Case) {
	args := c.Args()
	input := raw(args[len(args)-1])
	var request pipeline.Record
	var spec pipeline.Spec
	for k, v := range input.All() {
		switch k {
		case "upstream":
			v = &shared.UpstreamSnapshot{ID: str(raw(v).Field("id"))}
		case "action":
			v = core.ResponsesAction(str(v))
		case "anthropicBeta":
			var features []string
			for _, f := range v.(*jsonx.Array).All() {
				features = append(features, str(f))
			}
			v = features
		case "inbound.http.headers", "outbound.http.headers":
			v = coretest.Headers(v)
		}
		spec = append(spec, pipeline.NewKey[any](k).Required())
		request = request.With(pipeline.F(k, v))
	}
	var stage *pipeline.Step
	switch c.Raw.Field("symbol") {
	case "attachAnthropicBetaHeaderStage":
		stage = core.AttachAnthropicBetaHeaderStage
	case "createFilterInboundHeadersStage":
		var matchers []core.HeaderMatcher
		for _, entry := range args[0].(*jsonx.Array).All() {
			if matcher, ok := entry.(core.HeaderMatcher); ok {
				matchers = append(matchers, matcher)
			} else {
				matchers = append(matchers, core.HeaderNames(str(entry)))
			}
		}
		stage = core.NewFilterInboundHeadersStage("", matchers...)
	case "createBuildHttpRequestStage":
		opts := raw(args[1])
		config := core.BuildHTTPRequestOptions{Build: func(in core.BuildInput) (core.HTTPRequest, error) {
			if msg, ok := opts.String("throws"); ok {
				return core.HTTPRequest{}, jsonx.TypeErrorf("%s", msg)
			}
			keys := jsonx.NewArray("upstream", "model", "payload", "headers")
			if in.Action != "" {
				keys.Append("action")
			}
			for key := range in.Extra.All() {
				keys.Append(key)
			}
			a, _ := in.Extra.Get("p.a")
			b, _ := in.Extra.Get("p.b")
			body := obj("keys", keys, "headers", in.Headers, "action", nullable(string(in.Action)), "a", a, "b", b)
			return core.HTTPRequest{URL: "https://u.example/", Method: "PUT", Headers: pipeline.Headers{pipeline.Plain("only", "this")}, Body: common.HTTPRequestBody{Kind: common.BodyJSON, Value: body}}, nil
		}}
		if opts.Has("needs") {
			config.Needs = extraNeeds
		}
		consumes, _ := opts.Array("consumes")
		for _, key := range consumes.All() {
			config.Consumes = append(config.Consumes, pipeline.NewKey[any](str(key)))
		}
		stage = core.NewBuildHTTPRequestStage(core.ProtocolOp(str(args[0])), config)
	}
	got := jsonx.NewObject()
	tail := pipeline.MustTerminal(pipeline.TerminalDef{Name: "observe", Response: pipeline.Spec{}, Execute: func(_ context.Context, r pipeline.Record, _ *pipeline.StageScope) (pipeline.Record, error) {
		for k, v := range r.All() {
			if u, ok := v.(*shared.UpstreamSnapshot); ok {
				v = obj("id", u.ID)
			}
			got.Set(k, v)
		}
		return pipeline.Record{}, nil
	}})
	p := pipeline.MustCompose(pipeline.PipelineDef{Name: "request", Spaces: []*pipeline.Space{core.UpstreamSpace}, Request: spec, Response: pipeline.Spec{}, Stages: []pipeline.Stage{stage, tail}})
	compiled, err := pipeline.Compile(p)
	if err != nil {
		c.Fatal(err)
	}
	host := pipeline.NewHost(c.Context(), pipeline.HostOptions{})
	call := host.Run(compiled, request, nil)
	_, err = call.Wait()
	if e := host.Cancel(call); e != nil {
		c.Error(e)
	}
	if e := host.Close(); e != nil {
		c.Error(e)
	}
	host.DrainBackground()
	coretest.Check(c, got, err)
}

func regexpMarker(_ *testvec.Decoder, o *jsonx.Object) (any, error) {
	pair, _ := o.Array("$regexp")
	expr, err := regexp.Compile(str(pair.At(0)))
	if err != nil {
		return nil, err
	}
	return core.HeadersMatching(expr), nil
}
