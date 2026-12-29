package common

import (
	"context"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	upstream "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type MeteringStreamUsageContext struct {
	Upstream *upstream.UpstreamSnapshot
	Model    upstream.Model
	Identity contracts.MeteredModelIdentity
	Head     *core.ResponseHead
}
type MeteringUsageContext struct {
	MeteringStreamUsageContext
	Payload any
}
type MeteringUsageOptions struct {
	CreateStreamAccumulator func(MeteringStreamUsageContext) (StreamUsageAccumulator, error)
	ExtractFromResult       func(any, MeteringUsageContext) ([]UsageEntry, error)
	ExtractFromError        func(*core.OperationError, MeteringUsageContext) ([]UsageEntry, error)
}
type RecordMeteringOptions struct {
	Name                              any // Optional string. nil selects the default stage name.
	Needs                             pipeline.Spec
	Operation                         contracts.PerformanceOperation
	OperationFor                      func(pipeline.Record) contracts.PerformanceOperation
	MeasureStreamingTiming            func(pipeline.Record) bool
	IsFirstOutputToken, IsInBandError func(any) bool
	Usage                             MeteringUsageOptions
}

func NewRecordMeteringStage(op core.ProtocolOp, options RecordMeteringOptions) *pipeline.Step {
	name := stageName(options.Name, "gateway:"+op.Slug()+":record-metering")
	return pipeline.MustStep(pipeline.StepDef{
		Name:     name,
		Request:  pipeline.Edge{Needs: core.UpstreamRequest.With(options.Needs...)},
		Response: pipeline.Edge{Needs: core.OperationResponseSpec, Consumes: pipeline.Keys{core.DialStartedAt}, Provides: GatewayCoreResponse},
		Execute: func(_ context.Context, req pipeline.Record, scope *pipeline.StepScope) (pipeline.Record, error) {
			response, err := scope.Next(req).Wait()
			if err != nil {
				return pipeline.Record{}, err
			}
			dial, _ := core.DialStartedAt.Lookup(response)
			rest := response.Without(core.DialStartedAt)
			result := core.Response.Get(rest)
			op := options.Operation
			if options.OperationFor != nil {
				op = options.OperationFor(req)
			}
			u, m := core.Upstream.Get(req), core.RequestModel.Get(req)
			metrics := PerformanceMetricsContext(u, m, op, pipeline.ServicesOf[*GatewayServices](scope))
			usage := MeteringStreamUsageContext{Upstream: u, Model: m, Identity: MeteredIdentity(u, m), Head: &result.Value.Head}
			if stream, ok := pipeline.AsStream[any](result.Value.Body); result.OK() && ok {
				in := StreamMeteringOptions{Metrics: metrics, IsInBandError: options.IsInBandError}
				if options.MeasureStreamingTiming == nil || options.MeasureStreamingTiming(req) {
					in.DialStartedAt = dial
					in.IsFirstOutputToken = options.IsFirstOutputToken
				}
				if create := options.Usage.CreateStreamAccumulator; create != nil {
					in.Accumulator, err = create(usage)
					if err != nil {
						return pipeline.Record{}, err
					}
				}
				wrapped, err := WrapMeteredStream(&scope.StageScope, stream, in)
				if err != nil {
					return pipeline.Record{}, err
				}
				return rest.With(core.Response.Of(core.OperationOK(result.Value.Head, wrapped))), nil
			}
			scalar := MeteringUsageContext{usage, core.Payload.Get(req)}
			var entries []UsageEntry
			if !result.OK() {
				failure := core.OperationErrorOf(result)
				scalar.Head = failure.Head
				if failure.Kind == core.FailureAborted {
					scalar.Head = nil
				}
				if extract := options.Usage.ExtractFromError; extract != nil {
					entries, err = extract(failure, scalar)
				}
			} else if extract := options.Usage.ExtractFromResult; extract != nil {
				entries, err = extract(result.Value.Body, scalar)
			}
			if err != nil {
				return pipeline.Record{}, err
			}
			return rest, RecordScalarMetering(scope, metrics, result, entries, float64(time.Now().UnixMilli()))
		},
	})
}
