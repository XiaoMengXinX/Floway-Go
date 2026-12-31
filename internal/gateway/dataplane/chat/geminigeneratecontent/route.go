package geminigeneratecontent

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	cc "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	c "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	im "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/imagecommon"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	g "github.com/XiaoMengXinX/Floway-Go/internal/protocols/geminigeneratecontent"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiimages"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/images"
	routes "github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols"
	translation "github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	u "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

// Target dispatches native generation for all chat routes.
var Target = newTarget(op)

// CountTokensTarget dispatches native token-count requests.
var CountTokensTarget = newTarget(countOp)

func newTarget(api core.ProtocolOp) *p.Pipeline {
	meter := c.RecordMeteringOptions{Operation: "chat"}
	if api == op {
		meter.OperationFor = func(r p.Record) contracts.PerformanceOperation {
			payload := core.ObjectPayload.Get(r)
			if !g.WantsImageOutput(payload) {
				return "chat"
			}
			edit, err := g.HasInlineInputImages(payload)
			if err != nil {
				panic(err)
			}
			if edit {
				return "image_edit"
			}
			return "image_generation"
		}
		meter.MeasureStreamingTiming = func(r p.Record) bool { return !g.WantsImageOutput(core.ObjectPayload.Get(r)) }
		meter.IsFirstOutputToken = func(v any) bool { return cc.IsGeminiGenerateContentFirstOutputToken(as(v)) }
		meter.IsInBandError = func(v any) bool { return g.IsErrorEvent(as(v)) }
		meter.Usage = UsageOptions
	}
	stages := []p.Stage{c.NewRetainAttemptStage(api), c.NewRecordMeteringStage(api, meter), shapeStage}
	if api == op {
		stages = append(stages, cc.NewEnforceStreamCompletenessStage(api, cc.EnforceStreamCompletenessOptions[object]{MissingTerminalMessage: g.MissingTerminalMessage, CreateTracker: newTracker}))
	}
	stages = append(stages, c.NewDispatchUpstreamStage(api, c.DispatchUpstreamOptions{UnsupportedUpstreamError: func(kind string) core.OperationResult {
		return unavailable(fmt.Sprintf("Upstream kind '%s' does not support operation '%s'.", kind, api))
	}}))
	return p.MustCompose(p.PipelineDef{Name: "gateway:" + api.Slug() + ":target", Spaces: []*p.Space{c.GatewaySpace, core.UpstreamSpace, api.Space()}, Request: cc.ChatTargetRequest, Response: c.GatewayCoreResponse, Stages: stages})
}
func responseID() string {
	var b [16]byte
	rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}
func stampID(e object, id string) object {
	if g.IsErrorEvent(e) {
		return e
	}
	return with(e, "responseId", id)
}
func actionPipeline(api core.ProtocolOp, targets map[core.ProtocolOp]*p.Pipeline, provider searchProvider) *p.Pipeline {
	count := api == countOp
	req := p.Spec{core.InboundHTTPHeaders.Required(), c.InboundHTTPBody.Required(), c.ModelID.Required()}
	stages := []p.Stage{parseStage(count), c.EncodeHTTPStage}
	endpoint := "generate"
	if count {
		endpoint = "countTokens"
		stages = append(stages, encodeCountStage)
	} else {
		req = req.With(c.Stream.Required())
		stages = append(stages, encodeStage, c.NewInboundEarlyStreamStage(api, c.EarlyStreamOptions[object]{ToErrorEvent: errorEvent}), collectStage, c.NewStampResponseIDStage(api, c.StampResponseIDOptions[object]{GenerateID: responseID, StampEvent: stampID}))
	}
	stages = append(stages, c.NewResolveCandidatesStage(c.ResolveCandidatesOptions{
		Kind: u.Generation, MissingModelError: missingModel, UnsupportedModelError: unsupportedModel(endpoint),
		Supports: func(candidate catalog.ModelCandidate) bool {
			endpoints := field(candidate.Model, "endpoints")
			if count {
				return u.SupportsTextOutput(candidate.Model) && cc.PickTokenCountTarget(candidate.Upstream.Kind, candidate.Model, op) != ""
			}
			return u.HasChatEndpoint(endpoints) || u.HasImageEndpoint(endpoints)
		}}))
	if !count {
		stages = append(stages, filterCandidatesStage)
	}
	stages = append(stages, cc.NewUnwrapAffinityStage(api, cc.UnwrapAffinityOptions{Unwrap: unwrap, RoutingUnavailableError: unavailable}), c.ApplyTranslationDumpStage, c.RunFailoverStage, cc.NewProjectAffinityIngressStage(api, cc.ProjectAffinityIngressOptions{Project: projectIngress}))
	if !count {
		stages = append(stages, stampStage, hostedStage(provider), suppressStage)
	}
	stages = append(stages, routeTarget(api, targets))
	return p.MustCompose(p.PipelineDef{Name: "gateway:" + api.Slug(), Spaces: []*p.Space{c.GatewaySpace, core.UpstreamSpace, api.Space()}, Request: req, Response: c.InboundHTTPResponse, Stages: stages})
}

// NewRoute serves all three model actions at the shared Gemini endpoint.
func NewRoute(targets map[core.ProtocolOp]*p.Pipeline) c.GatewayHTTPRoute {
	return newRoute(targets, localSearch, false)
}

// NewCountTokensRoute accepts only the countTokens action.
func NewCountTokensRoute(targets map[core.ProtocolOp]*p.Pipeline) c.GatewayHTTPRoute {
	return newRoute(targets, localSearch, true)
}
func newRoute(targets map[core.ProtocolOp]*p.Pipeline, provider searchProvider, countOnly bool) c.GatewayHTTPRoute {
	consume := p.Keys{c.InboundHTTPURL, c.InboundHTTPMethod}
	edges := []p.BranchEdge{{Name: "countTokens", Request: p.Edge{Consumes: consume, Provides: p.Spec{c.ModelID.Required()}}}}
	branches := p.Targets{{Key: "countTokens", Pipeline: actionPipeline(countOp, targets, provider)}}
	if !countOnly {
		edges = append(edges, p.BranchEdge{Name: "generate", Request: p.Edge{Consumes: consume, Provides: p.Spec{c.ModelID.Required(), c.Stream.Required()}}})
		branches = append(branches, p.BranchTarget{Key: "generate", Pipeline: actionPipeline(op, targets, provider)})
	}
	action := p.MustBranch(p.BranchDef{Name: prefix + "route-action", Request: p.Spec{c.InboundHTTPURL.Required(), c.InboundHTTPMethod.Required()}, ShortCircuit: c.InboundHTTPResponse, Edges: edges,
		Execute: func(_ context.Context, r p.Record, s *p.BranchScope) (p.Record, error) {
			id, action, msg := parseURL(c.InboundHTTPURL.Get(r))
			req := r.Without(consume...).With(c.ModelID.Of(id))
			if msg == "" {
				if action == "countTokens" {
					return s.To("countTokens", req).Wait()
				}
				if !countOnly && (action == "generateContent" || action == "streamGenerateContent") {
					return s.To("generate", req.With(c.Stream.Of(action == "streamGenerateContent"))).Wait()
				}
				msg = "Unknown Gemini model action: " + action
			}
			dumpError(&s.StageScope)
			return c.JSONErrorHTTPResponse(404, rpc(404, msg), nil), nil
		}}).MustBind(branches)
	entry := p.MustCompose(p.PipelineDef{Name: prefix + "action", Spaces: []*p.Space{c.GatewaySpace, core.UpstreamSpace}, Request: c.InboundHTTPRequest, Response: c.InboundHTTPResponse, Stages: []p.Stage{action}})
	return c.DefineHTTPRoute(entry, c.RenderGeminiHostError(func(any) int { return 500 }))
}

var translators = map[core.ProtocolOp]composition.Translator{
	core.AnthropicMessages:     routes.RouteGeminiGenerateContentViaAnthropicMessages,
	core.OpenAIChatCompletions: routes.RouteGeminiGenerateContentViaOpenAIChatCompletions,
	core.OpenAIResponses:       routes.RouteGeminiGenerateContentViaOpenAIResponses,
}

func routeTarget(api core.ProtocolOp, targets map[core.ProtocolOp]*p.Pipeline) *p.BoundBranch {
	others := []core.ProtocolOp{core.AnthropicMessages, core.OpenAIChatCompletions, core.OpenAIResponses, core.OpenAIImagesGenerations, core.OpenAIImagesEdits}
	if api == countOp {
		others = []core.ProtocolOp{core.AnthropicMessages, core.OpenAIResponses}
	}
	edges := []p.BranchEdge{{Name: "self"}}
	branches := p.Targets{{Key: "self", Pipeline: targets[api]}}
	for _, other := range others {
		fields := p.Spec{core.Payload.Required()}
		switch other {
		case core.AnthropicMessages:
			fields = fields.With(core.AnthropicBeta.Required())
		case core.OpenAIResponses:
			if api != countOp {
				fields = fields.With(core.Action.Required())
			}
		}
		key := string(other)
		edges = append(edges, p.BranchEdge{Name: key, Request: p.Edge{Provides: fields}, Response: c.TranslatedResponseEdge()})
		if api == countOp {
			other = cc.TokenCountOperation(other)
		}
		branches = append(branches, p.BranchTarget{Key: key, Pipeline: targets[other]})
	}
	return p.MustBranch(p.BranchDef{Name: "gateway:" + api.Slug() + ":route-target", Request: targetNeeds, ShortCircuit: c.GatewayCoreResponse, Edges: edges,
		Execute: func(ctx context.Context, r p.Record, s *p.BranchScope) (p.Record, error) {
			model, payload := core.RequestModel.Get(r), core.ObjectPayload.Get(r)
			var target core.ProtocolOp
			var err error
			if api == countOp {
				target = cc.PickTokenCountTarget(core.Upstream.Get(r).Kind, model, op)
			} else {
				target, err = pickTarget(model, payload)
			}
			if err != nil {
				return p.Record{}, err
			}
			if target == op {
				return s.To("self", r).Wait()
			}
			if isImageTarget(target) {
				return translateImage(ctx, s, r, target)
			}
			call := func(body object) (p.Record, error) {
				next := r.With(core.Payload.Of(body))
				switch target {
				case core.AnthropicMessages:
					next = next.With(core.AnthropicBeta.Of([]string{}))
				case core.OpenAIResponses:
					if api != countOp {
						next = next.With(core.Action.Of(core.ActionGenerate))
					}
				}
				return s.To(string(target), next).Wait()
			}
			if api == countOp {
				return translateCount(ctx, s, target, payload, model, call)
			}
			return cc.ExecutePairwiseTranslation(cc.PairwiseTranslationOptions{SourceAPI: op, TargetAPI: target, Model: model, Payload: payload, Scope: &s.StageScope, Translate: translators[target], RenderInputError: inputError, CallTarget: call})
		}}).MustBind(branches)
}
func countMaxTokens(model object) (any, error) {
	limits := model.Field("limits")
	if limits == nil || limits == j.Undefined {
		kind := "undefined"
		if limits == nil {
			kind = "null"
		}
		return nil, j.TypeErrorf("Cannot read properties of %s (reading 'max_output_tokens')", kind)
	}
	maxTokens := as(limits).Field("max_output_tokens")
	if number, ok := maxTokens.(j.Number); ok {
		return j.Float(number.Float64()), nil
	}
	return maxTokens, nil
}

func translateCount(ctx context.Context, s *p.BranchScope, target core.ProtocolOp, payload, model object, call func(object) (p.Record, error)) (p.Record, error) {
	services := p.ServicesOf[*c.GatewayServices](s)
	payload, msg, err := rewriteHosted(payload, model, target, services)
	if err != nil {
		return p.Record{}, err
	}
	if msg != "" {
		return reply(unavailable(msg)), nil
	}
	factory, err := cc.SidecarCodecFactoryFor(services.Auth)
	if err != nil {
		return p.Record{}, err
	}
	maxTokens, err := countMaxTokens(model)
	if err != nil {
		return p.Record{}, err
	}
	trip, err := translators[target](ctx, payload, composition.Options{SidecarCodec: factory.CodecFor(cc.TranslatedAssistantTurn), FileStore: services.FileStore, FallbackModel: str(model, "id"), FallbackMaxOutputTokens: maxTokens, FallbackMaxOutputTokensSet: maxTokens != j.Undefined})
	if input, ok := errors.AsType[*translation.InputError](err); ok {
		return reply(inputError(input)), nil
	}
	if err != nil {
		return p.Record{}, err
	}
	res, err := call(cc.ProjectTokenCountPayload(target, trip.Target))
	if err != nil {
		return p.Record{}, err
	}
	opts := cc.TranslatedCountTokensOptions{TargetAPI: target, TranslateError: trip.Error,
		InvalidResponseError: func(msg string) object { return rpc(502, msg) }, EncodeCount: func(n int64) any { return j.NewObject(j.M("totalTokens", j.Int(n))) }}
	if target == core.AnthropicMessages {
		opts.FallbackErrorBody = rpc
	}
	shaped, err := cc.ReshapeTranslatedCountTokens(res, opts)
	if err != nil {
		return p.Record{}, err
	}
	return res.With(core.Response.Of(core.Response.Get(shaped)), c.UpstreamTranslation.Of(c.UpstreamTranslation.Get(shaped))), nil
}

func resolvePrompt(ctx context.Context, segments []any, store j.BlobStore) (string, error) {
	var parts []string
	for _, segment := range segments {
		var text string
		if lazy, ok := segment.(j.LazyText); ok {
			value, err := j.UnspillText(ctx, lazy, store, nil)
			if err != nil {
				return "", err
			}
			text = value
		} else {
			text, _ = segment.(string)
		}
		if text = j.Trim(text); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n\n"), nil
}
func emptyImage(head core.ResponseHead) core.OperationResult {
	return core.ProtocolErrorResult(502, rpc(502, "Image upstream response did not contain inline image data."), head.Headers)
}
func translateImage(ctx context.Context, s *p.BranchScope, r p.Record, target core.ProtocolOp) (p.Record, error) {
	services := p.ServicesOf[*c.GatewayServices](s)
	parsed, err := images.ParseGeminiRequest(core.ObjectPayload.Get(r))
	if err != nil {
		return p.Record{}, err
	}
	if parsed.Failure != nil {
		return reply(inputError(parsed.Failure)), nil
	}
	req := parsed.Value
	prompt, err := resolvePrompt(ctx, req.PromptSegments, services.FileStore)
	if err != nil {
		return p.Record{}, err
	}
	if prompt == "" {
		return reply(inputError(&translation.InputError{Message: "Image generation requires a non-empty text prompt.", Param: new("contents")})), nil
	}
	version := str(core.RequestModel.Get(r), "id")
	if target == core.OpenAIImagesGenerations {
		return sendImage(s, r, target, "generate", images.RouteViaOpenAIGenerations(req.Request, prompt, version))
	}
	files, err := parallel(ctx, len(req.InputImages), func(ctx context.Context, i int) (*wire.UploadedFile, error) {
		return im.PrepareOpenAIImagesEditsUploadFromInline(ctx, req.InputImages[i], i, services)
	})
	if input, ok := errors.AsType[*translation.InputError](err); ok {
		return reply(inputError(input)), nil
	}
	if err != nil {
		return p.Record{}, err
	}
	return sendImage(s, r, target, "edit", images.RouteViaOpenAIEdits(req.Request, prompt, files, version))
}
func sendImage[T any](s *p.BranchScope, r p.Record, target core.ProtocolOp, operation string, trip *images.Trip[T]) (p.Record, error) {
	res, err := s.To(string(target), r.With(core.Payload.Of(trip.Target))).Wait()
	if err != nil {
		return p.Record{}, err
	}
	return im.ExecuteImageResponseTranslation(&s.StageScope, core.Response.Get(res), im.TranslationOptions[openaiimages.StreamItem, object]{
		TargetAPI: target, TranslateError: trip.Error, TranslateEvents: trip.Events,
		UnwrapTargetEvent: func(item openaiimages.StreamItem) object { return item.Event }, WrapSourceEvent: func(e object) object { return e },
		ScalarToFrames: func(body object) ([]images.Frame, error) {
			return images.OpenAIImagesResultToProtocolFrames(body, operation)
		}, RenderEmptyScalarError: emptyImage})
}
