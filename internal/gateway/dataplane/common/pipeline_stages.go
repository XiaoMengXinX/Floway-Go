package common

import (
	"context"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

type RoutePluginAnchors struct {
	ReadBody                                             bool
	BeforeReadBody, AfterParse, AfterRouting, PerAttempt []pipeline.Stage
}

func (a RoutePluginAnchors) Count() int {
	return len(a.BeforeReadBody) + len(a.AfterParse) + len(a.AfterRouting) + len(a.PerAttempt)
}

func (a RoutePluginAnchors) HTTP(stages []pipeline.Stage) []pipeline.Stage {
	if len(a.BeforeReadBody)+len(a.AfterParse) == 0 {
		return stages
	}
	out := make([]pipeline.Stage, 0, len(stages)+len(a.AfterParse)+1)
	out = append(out, stages[0])
	out = append(out, a.AfterParse...)
	out = append(out, pluginResponseBytes)
	return append(out, stages[1:]...)
}

func (a RoutePluginAnchors) Routing(stages []pipeline.Stage) []pipeline.Stage {
	i := slices.Index(stages, pipeline.Stage(RunFailoverStage))
	out := make([]pipeline.Stage, 0, len(stages)+len(a.AfterRouting)+len(a.PerAttempt))
	before := i
	if i > 0 && stages[i-1] == ApplyTranslationDumpStage {
		before--
	}
	out = append(out, stages[:before]...)
	out = append(out, a.AfterRouting...)
	out = append(out, stages[before:i+1]...)
	out = append(out, a.PerAttempt...)
	return append(out, stages[i+1:]...)
}

func DefineRoutedHTTP(def pipeline.PipelineDef, render HostErrorRenderer) GatewayHTTPRoute {
	route := DefineHTTPRoute(pipeline.MustCompose(def), render)
	route.WithStages = func(a RoutePluginAnchors) *pipeline.Pipeline {
		next := def
		next.Stages = a.HTTP(a.Routing(def.Stages))
		return a.ComposeHTTP(next)
	}
	return route
}

var RawHTTPRequest = pipeline.Spec{InboundHTTPURL.Required(), InboundHTTPMethod.Required(), core.InboundHTTPHeaders.Required(), InboundHTTPRaw.Required()}

func (a RoutePluginAnchors) ComposeHTTP(def pipeline.PipelineDef) *pipeline.Pipeline {
	if a.ReadBody {
		def.Request = RawHTTPRequest
		def.Stages = slices.Concat(a.BeforeReadBody, []pipeline.Stage{ReadInboundBodyStage}, def.Stages)
	}
	return pipeline.MustCompose(def)
}

var ReadInboundBodyStage = pipeline.MustStep(pipeline.StepDef{Name: "gateway:read-body",
	Services:     pipeline.ServiceSpec{Provides: pipeline.Service()},
	Request:      pipeline.Edge{Needs: pipeline.Spec{InboundHTTPRaw.Required(), MaxBodyBytes.Optional(), core.InboundHTTPHeaders.Required()}, Consumes: pipeline.Keys{InboundHTTPRaw, MaxBodyBytes}, Provides: pipeline.Spec{InboundHTTPBody.Required()}},
	ShortCircuit: InboundHTTPResponse,
	Execute: func(_ context.Context, req pipeline.Record, s *pipeline.StepScope) (pipeline.Record, error) {
		return pipeline.ServicesOf[*GatewayServices](s).ReadInboundBody(s, req)
	}})

var pluginResponseBytes = pipeline.MustStep(pipeline.StepDef{Name: "gateway:encode-plugin-response",
	Response: pipeline.Edge{Needs: InboundHTTPResponse, Provides: InboundHTTPResponse},
	Execute: func(_ context.Context, req pipeline.Record, s *pipeline.StepScope) (pipeline.Record, error) {
		res, err := s.Next(req).Wait()
		if err != nil {
			return pipeline.Record{}, err
		}
		v := InboundHTTPResponseKey.Get(res)
		if v.Stream == nil {
			return res, nil
		}
		stream, err := pipeline.TransformStream(s, *v.Stream, func(frame protocol.SSEFrame, out *pipeline.Emitter[[]byte]) error {
			text, err := frame.Serialize()
			if err != nil {
				return err
			}
			out.Emit(shared.UTF8Bytes(text))
			return nil
		})
		if err != nil {
			return pipeline.Record{}, err
		}
		v.Stream = nil
		v.Bytes = &stream
		return res.With(InboundHTTPResponseKey.Of(v)), nil
	}})
