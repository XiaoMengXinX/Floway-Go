// Package image serves OpenAI image generation and editing requests.
package image

import (
	"context"
	"errors"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/imagecommon"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiimages"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/images"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	upstream "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

// Routes exposes the same cores to HTTP clients and hosted image tools.
type Routes struct {
	Generations, Edits                     common.GatewayHTTPRoute
	GenerationsSubRequest, EditsSubRequest *pipeline.Pipeline
}

func NewRoutes(geminiTarget *pipeline.Pipeline) Routes {
	var r Routes
	r.Generations, r.GenerationsSubRequest = newRoute(core.OpenAIImagesGenerations, imagecommon.ImageGenerationTargetPreference, imagecommon.OpenAIImagesGenerationsTarget, geminiTarget)
	r.Edits, r.EditsSubRequest = newRoute(core.OpenAIImagesEdits, imagecommon.ImageEditTargetPreference, imagecommon.OpenAIImagesEditsTarget, geminiTarget)
	return r
}

func newRoute(op core.ProtocolOp, preference []core.ProtocolOp, self, gemini *pipeline.Pipeline) (common.GatewayHTTPRoute, *pipeline.Pipeline) {
	name := "gateway:" + op.Slug()
	endpoint := "/images/" + strings.TrimPrefix(op.Slug(), "openai-images-")
	picker := imagecommon.ImageTargetPicker(op, preference)
	spaces := []*pipeline.Space{common.GatewaySpace, op.Space(), core.GeminiGenerateContent.Space()}
	coreDef := pipeline.PipelineDef{
		Name: name + ":core", Spaces: spaces, Request: common.GatewayCoreRequest, Response: common.GatewayCoreResponse,
		Stages: []pipeline.Stage{
			collectStreamStage(op),
			common.NewResolveCandidatesStage(common.ResolveCandidatesOptions{
				Kind:     upstream.Generation,
				Supports: func(c catalog.ModelCandidate) bool { return picker.CanServe(c.Model) },
				MissingModelError: func(id string) core.OperationResult {
					return common.LocalAPIError(404, "Model "+id+" is not available on any configured upstream.", jsonx.NewObject(jsonx.M("code", "model_not_found")))
				},
				UnsupportedModelError: func(id string) core.OperationResult {
					return common.LocalAPIError(400, "Model "+id+" does not support the "+endpoint+" endpoint.", jsonx.NewObject(jsonx.M("code", "model_not_supported")))
				},
			}),
			common.ApplyTranslationDumpStage, common.RunFailoverStage,
			routeTargetStage(op, picker, self, gemini),
		},
	}
	sub := pipeline.MustCompose(coreDef)
	build := func(anchors common.RoutePluginAnchors, tail *pipeline.Pipeline) *pipeline.Pipeline {
		return anchors.ComposeHTTP(pipeline.PipelineDef{Name: name, Spaces: spaces, Request: common.InboundHTTPRequest, Response: common.InboundHTTPResponse, Stages: anchors.HTTP([]pipeline.Stage{parseHTTPStage(op), common.EncodeHTTPStage, encodeStage(op), tail})})
	}
	route := common.DefineHTTPRoute(build(common.RoutePluginAnchors{}, sub), common.RenderOpenAIHostError)
	route.WithStages = func(a common.RoutePluginAnchors) *pipeline.Pipeline {
		next := coreDef
		next.Stages = a.Routing(coreDef.Stages)
		return build(a, pipeline.MustCompose(next))
	}
	return route, sub
}

func renderInputError(e *shared.InputError) pipeline.Record {
	extra := jsonx.NewObject()
	if e.Param != nil {
		extra.Set("param", *e.Param)
	}
	if e.Code != nil {
		extra.Set("code", *e.Code)
	}
	return pipeline.NewRecord(core.Response.Of(common.LocalAPIError(400, e.Message, extra)))
}

func wrapEvent(event *jsonx.Object) openaiimages.StreamItem {
	frame, _ := openaiimages.FrameToSSE(protocol.EventFrame(event))
	return openaiimages.StreamItem{Event: event, Frame: frame}
}

func dispatchViaGemini(s *pipeline.BranchScope, req pipeline.Record, trip *images.Trip[*jsonx.Object]) (pipeline.Record, error) {
	res, err := s.To("gemini", req.With(core.Payload.Of(trip.Target))).Wait()
	if err != nil {
		return pipeline.Record{}, err
	}
	translated, err := imagecommon.ExecuteImageStreamTranslation(&s.StageScope, core.Response.Get(res), imagecommon.TranslationOptions[*jsonx.Object, openaiimages.StreamItem]{
		TargetAPI: core.GeminiGenerateContent, TranslateError: trip.Error, TranslateEvents: trip.Events,
		UnwrapTargetEvent: func(event *jsonx.Object) *jsonx.Object { return event }, WrapSourceEvent: wrapEvent,
	})
	if err != nil {
		return pipeline.Record{}, err
	}
	return res.With(core.Response.Of(core.Response.Get(translated)), common.UpstreamTranslation.Of(common.UpstreamTranslation.Get(translated))), nil
}

func editTrip(ctx context.Context, edit *openaiimages.EditsRequest, s *common.GatewayServices) (images.Result[*images.Trip[*jsonx.Object]], error) {
	var result images.Result[*images.Trip[*jsonx.Object]]
	parsed, err := images.ParseOpenAIEditsForGemini(edit)
	if err != nil || parsed.Failure != nil {
		result.Failure = parsed.Failure
		return result, err
	}
	inputs, err := imagecommon.ResolveOpenAIImagesEditsSourcesToInline(ctx, edit.Images, s)
	if err != nil {
		if errors.As(err, &result.Failure) {
			return result, nil
		}
		return result, err
	}
	return images.RouteOpenAIEditsViaGemini(parsed.Value, inputs, images.RouteOptions{})
}

func routeTargetStage(op core.ProtocolOp, picker imagecommon.TargetPicker, self, gemini *pipeline.Pipeline) *pipeline.BoundBranch {
	return pipeline.MustBranch(pipeline.BranchDef{
		Name: "gateway:" + op.Slug() + ":route-target", Request: pipeline.Spec{core.RequestModel.Required(), core.Payload.Required()}, ShortCircuit: common.GatewayCoreResponse,
		Edges: []pipeline.BranchEdge{{Name: "self"}, {Name: "gemini", Request: pipeline.Edge{Provides: pipeline.Spec{core.Payload.Required()}}, Response: common.TranslatedResponseEdge()}},
		Execute: func(ctx context.Context, req pipeline.Record, s *pipeline.BranchScope) (pipeline.Record, error) {
			target, err := picker.Pick(core.RequestModel.Get(req))
			if err != nil {
				return pipeline.Record{}, err
			}
			if target == op {
				return s.To("self", req).Wait()
			}
			var result images.Result[*images.Trip[*jsonx.Object]]
			payload := core.Payload.Get(req)
			if op == core.OpenAIImagesGenerations {
				result, err = images.RouteOpenAIGenerationsViaGemini(payload.(*jsonx.Object), images.RouteOptions{})
			} else {
				result, err = editTrip(ctx, payload.(*openaiimages.EditsRequest), pipeline.ServicesOf[*common.GatewayServices](s))
				if err != nil && errors.Is(err, context.Cause(ctx)) {
					return pipeline.NewRecord(core.Response.Of(core.AbortedErrorResult(ctx, nil))), nil
				}
			}
			if err != nil {
				return pipeline.Record{}, err
			}
			if result.Failure != nil {
				return renderInputError(result.Failure), nil
			}
			return dispatchViaGemini(s, req, result.Value)
		},
	}).MustBind(pipeline.Targets{{Key: "self", Pipeline: self}, {Key: "gemini", Pipeline: gemini}})
}
