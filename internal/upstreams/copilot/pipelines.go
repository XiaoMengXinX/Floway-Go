package copilot

import (
	"cmp"
	"context"
	"slices"
	"time"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/decision"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiimages"
	responses "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	translate "github.com/XiaoMengXinX/Floway-Go/internal/translate/decision"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

var authSpace = p.DefineSpace()
var authKey = p.NewKey[*j.Object]("copilot.auth")
var authenticateStage = p.MustStep(p.StepDef{
	Name:         "copilot:authenticate-request",
	Request:      p.Edge{Needs: p.Spec{core.Upstream.Required()}, Provides: p.Spec{authKey.Required()}},
	Response:     p.Edge{Needs: p.Spec{core.Response.Required()}},
	ShortCircuit: p.Spec{core.Response.Required()},
	Execute:      authenticate,
})

func authenticate(ctx context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
	abort := func() p.Record { return p.NewRecord(core.Response.Of(core.AbortedErrorResult(ctx, nil))) }
	if ctx.Err() != nil {
		return abort(), nil
	}
	up := core.Upstream.Get(req)
	config, err := ParseConfigFromSnapshot(up)
	if err != nil {
		return p.Record{}, err
	}
	auth := authFor(up.ID, up.Version, config)
	services := core.ServicesOf(scope)
	opts := TokenOptions{Detach: core.DetachFrom(&scope.StageScope), Log: scope.Log()}
	fetch := services.Fetcher(up)
	for retry := false; ; retry = true {
		result, err := ResolveToken(ctx, auth, fetch, services.Repo, opts)
		if err != nil {
			return p.Record{}, err
		}
		if !result.OK() {
			return p.NewRecord(core.Response.Of(p.Err[core.OperationResponse](result.Err))), nil
		}
		token := result.Value.Token
		call := scope.Next(req.With(authKey.Of(token)))
		res, err := call.Wait()
		if err != nil || retry || result.Value.FreshlyMinted || !core.IsUnauthorized(core.Response.Get(res)) {
			return res, err
		}
		if err := scope.Cancel(call); err != nil {
			return p.Record{}, err
		}
		if ctx.Err() != nil {
			return abort(), nil
		}
		if err := InvalidateToken(context.WithoutCancel(ctx), up.ID, text(token, "token"), services.Repo); err != nil {
			return p.Record{}, err
		}
		if ctx.Err() != nil {
			return abort(), nil
		}
	}
}

func detachQuota(id string, headers p.Headers, scope *p.StepScope) {
	q, err := ParseQuotaHeaders(headers, time.Now())
	if err != nil {
		scope.Log().Warn("Failed to parse Copilot quota snapshot for "+id, p.F("error", err))
		return
	}
	if q == nil {
		return
	}
	repo := core.ServicesOf(scope).Repo
	warn := func(log *p.Logger, err error) {
		log.Warn("Failed to persist Copilot quota snapshot for "+id, p.F("error", err))
	}
	if err := scope.Detach(func(ctx context.Context, _ any, log *p.Logger) error {
		if err := PutQuota(ctx, id, q, repo); err != nil {
			warn(log, err)
		}
		return nil
	}); err != nil {
		warn(scope.Log(), err)
	}
}

var captureQuotaStage = p.MustStep(p.StepDef{
	Name:     "copilot:capture-quota",
	Request:  p.Edge{Needs: p.Spec{core.Upstream.Required()}},
	Response: p.Edge{Needs: p.Spec{core.OutboundHTTPFramed.Required()}},
	Execute: func(_ context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
		res, err := scope.Next(req).Wait()
		if err != nil {
			return res, err
		}
		frame := core.OutboundHTTPFramed.Get(res)
		head := frame.Value.Head
		if frame.OK() && frame.Value.Failure == nil && (head.Status >= 200 && head.Status < 300 || head.Status == 429) {
			detachQuota(core.Upstream.Get(req).ID, head.Headers, scope)
		}
		return res, nil
	},
})

func selectionHints(op core.ProtocolOp, req p.Record) SelectionHints {
	body := obj(core.Payload.Get(req))
	var h SelectionHints
	switch op {
	case core.OpenAIChatCompletions:
		h.ReasoningEffort = text(body, "reasoning_effort")
	case core.OpenAIResponses:
		h.Fast = common.IsFastServiceTier(text(body, "service_tier"))
		if core.Action.Get(req) != core.ActionCompact {
			h.ReasoningEffort = text(child(body, "reasoning"), "effort")
		}
	case core.AnthropicMessages, core.AnthropicMessagesCountTokens:
		return SelectionHints{Context1M: slices.Contains(core.AnthropicBeta.Get(req), Context1MBeta), Fast: op == core.AnthropicMessages && body.Field("speed") == "fast", ReasoningEffort: text(child(body, "output_config"), "effort")}
	}
	if h.ReasoningEffort == "none" {
		h.ReasoningEffort = ""
	}
	return h
}

func selectVariantStage(op core.ProtocolOp) *p.Step {
	endpoint := op
	needs := p.Spec{core.RequestModel.Required(), core.Payload.Required()}
	switch op {
	case core.AnthropicMessages, core.AnthropicMessagesCountTokens:
		endpoint = core.AnthropicMessages
		needs = needs.With(core.AnthropicBeta.Required())
	case core.OpenAIResponses:
		needs = needs.With(core.Action.Required())
	}
	return p.MustStep(p.StepDef{
		Name:    "copilot:" + op.Slug() + ":select-variant",
		Request: p.Edge{Needs: needs, Provides: p.Spec{core.RequestModel.Required()}},
		Execute: func(_ context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
			model := core.RequestModel.Get(req)
			raw, err := RawModelFor(model, endpoint, selectionHints(op, req))
			if err != nil {
				return p.Record{}, err
			}
			if id := text(raw, "id"); id != text(model, "upstreamModelId") {
				req = req.With(core.RequestModel.Of(with(model, "upstreamModelId", id)))
			}
			return scope.Next(req).Wait()
		},
	})
}

func compressStage(op core.ProtocolOp) *p.Step {
	if op == core.AnthropicMessagesCountTokens {
		op = core.AnthropicMessages
	}
	return p.MustStep(p.StepDef{
		Name:    "copilot:" + op.Slug() + ":compress-images",
		Request: p.Edge{Needs: p.Spec{core.RequestModel.Required(), core.Payload.Required()}, Provides: p.Spec{core.Payload.Required()}},
		Execute: func(ctx context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
			services := core.ServicesOf(scope)
			body, err := CompressImages(ctx, core.ObjectPayload.Get(req), text(core.RequestModel.Get(req), "upstreamModelId"), op, services.ImageProcessor, services.FileStore)
			if err != nil {
				return p.Record{}, err
			}
			return scope.Next(req.With(core.Payload.Of(body))).Wait()
		},
	})
}

var paths = map[core.ProtocolOp]string{
	core.OpenAIChatCompletions:        "/chat/completions",
	core.OpenAIResponses:              "/responses",
	core.AnthropicMessages:            "/v1/messages",
	core.AnthropicMessagesCountTokens: "/v1/messages/count_tokens",
	core.OpenAIEmbeddings:             "/embeddings",
	core.OpenAIImagesGenerations:      "/v1/images/generations",
	core.OpenAIImagesEdits:            "/v1/images/edits",
	core.Decision:                     "",
}

func buildRequest(op core.ProtocolOp, in core.BuildInput) (core.HTTPRequest, error) {
	token := authKey.Get(in.Extra)
	path := paths[op]
	model := text(in.Model, "upstreamModelId")
	req := core.HTTPRequest{Method: "POST", Body: common.HTTPRequestBody{Kind: common.BodyJSON}}
	var headers p.Headers
	switch op {
	case core.OpenAIImagesEdits:
		req.Body = openaiimages.EditsBody(in.Payload.(*openaiimages.EditsRequest), model)
	case core.Decision:
		target, err := s.RequireDecisionTarget(in.Model)
		if err != nil {
			return req, err
		}
		path = cmp.Or(target.Path, decision.DefaultPaths[target.Protocol])
		req.Body.Value, err = translate.SerializeRequest(target.Protocol, model, in.Payload.(*translate.Request))
		if err != nil {
			return req, err
		}
	default:
		payload := in.Payload.(*j.Object)
		wire := payload
		switch op {
		case core.OpenAIChatCompletions:
			wire = AttachCacheControlMarkers(SplitGeminiToolCallContent(payload, model))
			headers = ChatHeaders(array(wire, "messages"))
		case core.OpenAIResponses:
			prepared, err := responses.FillEmptyNamespaceDescriptions(payload)
			if err != nil {
				return req, err
			}
			wire, err = StripImageGeneration(StripServiceTier(prepared))
			if err != nil {
				return req, err
			}
			input := array(wire, "input")
			if in.Action == core.ActionCompact {
				input = input.ShallowCopy()
				input.Append(compactionTrigger)
			}
			wire = with(wire, "input", input)
			wire.Set("stream", in.Action != core.ActionCompact)
			headers = ResponsesHeaders(input)
		case core.AnthropicMessages:
			prepared, _ := StripKnownSpeed(payload)
			prepared, err := StripCacheControlExtensions(ApplyTopLevelCacheControl(prepared))
			if err != nil {
				return req, err
			}
			wire = StripEagerInputStreaming(prepared)
			headers = AnthropicMessagesHeaders(payload, wire)
		case core.AnthropicMessagesCountTokens:
			headers = AnthropicCountTokensHeaders(payload)
		case core.OpenAIEmbeddings:
			if input, ok := payload.String("input"); ok {
				wire = with(payload, "input", j.NewArray(input))
			}
		}
		body := with(wire, "model", model)
		if op == core.AnthropicMessages || op == core.OpenAIChatCompletions {
			body.Set("stream", true)
		}
		req.Body.Value = body
	}
	req.URL = text(token, "baseUrl") + path
	req.Headers = BuildHeaders(text(token, "token"), CopilotHeaderOptions{ExtraHeaders: headers.Without("authorization")})
	return req, nil
}

func buildStage(op core.ProtocolOp) *p.Step {
	return core.NewBuildHTTPRequestStage(op, core.BuildHTTPRequestOptions{Name: "copilot:" + op.Slug() + ":build-http-request", Needs: p.Spec{authKey.Required()}, Consumes: p.Keys{authKey}, Build: func(in core.BuildInput) (core.HTTPRequest, error) { return buildRequest(op, in) }})
}

func compose(op core.ProtocolOp) *p.Pipeline {
	name := "copilot:" + op.Slug()
	def := p.PipelineDef{Name: name, Spaces: []*p.Space{core.UpstreamSpace, op.Space(), authSpace}, Request: core.UpstreamRequest,
		Response: core.OperationResponseSpec,
	}
	if op == core.AnthropicMessages {
		def.Stages = append(def.Stages, speedStage)
	}
	def.Stages = append(def.Stages, selectVariantStage(op))
	switch op {
	case core.AnthropicMessages, core.AnthropicMessagesCountTokens:
		def.Request = core.UpstreamAnthropicRequest
		def.Stages = append(def.Stages, compressStage(op))
		if op == core.AnthropicMessages {
			def.Stages = append(def.Stages, thinkingStage)
		}
		def.Stages = append(def.Stages, betaStage)
	case core.OpenAIResponses:
		def.Request = core.UpstreamOpenAIResponsesRequest
		def.Stages = append(def.Stages, compressStage(op), itemIDStage)
	case core.OpenAIChatCompletions:
		def.Stages = append(def.Stages, compressStage(op))
	}
	def.Request = def.Request.With(core.InboundHTTPHeaders.Optional())
	def.Stages = append(def.Stages, authenticateStage, buildStage(op))
	switch op {
	case core.AnthropicMessages, core.AnthropicMessagesCountTokens:
		def.Stages = append(def.Stages, core.AttachAnthropicBetaHeaderStage)
		if op == core.AnthropicMessages {
			def.Stages = append(def.Stages, interactionStage, contextErrorStage)
		}
	case core.OpenAIResponses, core.OpenAIChatCompletions:
		def.Stages = append(def.Stages, guardStage(op))
	}
	if op == core.OpenAIResponses {
		def.Stages = append(def.Stages, core.NewDecodeOpenAIResponsesStage(core.DecodeOpenAIResponsesOptions{Name: name + ":decode-protocol-response", Compact: decodeCompaction}))
	} else {
		def.Stages = append(def.Stages, core.NewDecodeProtocolResponseStage(op, core.DecodeResponseOptions{}))
	}
	def.Stages = append(def.Stages, captureQuotaStage, core.ReadHTTPResponseStageFor(op), core.SendHTTPStage)
	return p.MustCompose(def)
}

var Pipelines = func() map[core.ProtocolOp]*p.Pipeline {
	m := make(map[core.ProtocolOp]*p.Pipeline)
	for op := range paths {
		m[op] = compose(op)
	}
	return m
}()
