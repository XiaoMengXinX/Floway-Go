package common

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
)

// ApplyTranslationDumpStage records the metadata selected by failover.
var ApplyTranslationDumpStage = pipeline.MustStep(pipeline.StepDef{
	Name:     "gateway:apply-translation-dump",
	Response: pipeline.Edge{Needs: pipeline.Spec{UpstreamTranslation.Optional()}, Consumes: pipeline.Keys{UpstreamTranslation}},
	Execute: func(_ context.Context, req pipeline.Record, scope *pipeline.StepScope) (pipeline.Record, error) {
		res, err := scope.Next(req).Wait()
		if err != nil {
			return pipeline.Record{}, err
		}
		if meta, ok := UpstreamTranslation.Lookup(res); ok {
			if d := pipeline.ServicesOf[*GatewayServices](scope).Dump; d != nil {
				d.SetUpstreamTargetAPI(meta.TargetAPI)
				if e := meta.ErrorEnvelope; e != nil {
					d.UpstreamAPIError(e.Status, e.Headers, e.Body)
				}
			}
		}
		return res.Without(UpstreamTranslation), nil
	},
})
