package common

import (
	"context"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	upstream "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

type UsageEntry struct {
	Identity contracts.MeteredModelIdentity
	shared.UsageMeasurement
}

func MeteredIdentity(u *upstream.UpstreamSnapshot, m upstream.Model) contracts.MeteredModelIdentity {
	id, _ := m.String("id")
	p, _ := m.Object("pricing")
	return contracts.MeteredModelIdentity{Model: id, Upstream: u.ID, Pricing: upstream.PricingOf(p)}
}

func PerformanceMetricsContext(u *upstream.UpstreamSnapshot, m upstream.Model, op contracts.PerformanceOperation, s *GatewayServices) contracts.PerformanceMetricsContext {
	id, _ := m.String("id")
	return contracts.PerformanceMetricsContext{KeyID: s.Auth.APIKey.ID, Model: id, Upstream: u.ID, Operation: op, RuntimeLocation: s.RuntimeLocation}
}

func UsageEntryFromTokenUsage(identity contracts.MeteredModelIdentity, usage *jsonx.Object) (UsageEntry, error) {
	measurement, err := shared.TokenUsageMeasurement(usage)
	return UsageEntry{identity, measurement}, err
}

func RequestOnlyUsageEntry(identity contracts.MeteredModelIdentity) UsageEntry {
	return UsageEntry{identity, shared.RequestOnlyUsageMeasurement()}
}

func sumOutputTokens(entries []UsageEntry) float64 {
	var n float64
	for _, entry := range entries {
		if v := entry.Quantities.Field("output_tokens"); v != jsonx.Undefined {
			n += zodx.ToNumber(v)
		}
	}
	return n
}

type MeteringScope interface {
	Services() any
	Detach(pipeline.Worker) error
	Context() context.Context
}

func EmitUsageEntries(scope MeteringScope, entries []UsageEntry) error {
	if len(entries) == 0 {
		return nil
	}
	services := pipeline.ServicesOf[*GatewayServices](scope)
	if dump := services.Dump; dump != nil {
		quantities := make([]contracts.UsageQuantities, len(entries))
		for i, entry := range entries {
			quantities[i] = entry.Quantities
		}
		merged, err := contracts.MergeUsageQuantities(quantities...)
		if err != nil {
			return err
		}
		if merged.Len() == 0 {
			merged = nil
		}
		if err := dump.Success(entries[len(entries)-1].Identity, merged); err != nil {
			return err
		}
	}
	keyID := services.Auth.APIKey.ID
	return scope.Detach(func(ctx context.Context, services any, _ *pipeline.Logger) error {
		db := services.(*GatewayServices).GatewayRepo
		for _, entry := range entries {
			if err := shared.RecordUsage(ctx, keyID, entry.Identity, entry.UsageMeasurement, db); err != nil {
				return err
			}
		}
		return nil
	})
}

func detachPerformance(scope MeteringScope, input shared.PerformanceInput) error {
	return scope.Detach(func(ctx context.Context, services any, _ *pipeline.Logger) error {
		return shared.PersistPerformanceSample(ctx, services.(*GatewayServices).GatewayRepo.Performance, input)
	})
}

func RecordScalarMetering(scope MeteringScope, metrics contracts.PerformanceMetricsContext, response core.OperationResult, entries []UsageEntry, finishedAt float64) error {
	if err := EmitUsageEntries(scope, entries); err != nil {
		return err
	}
	in := shared.PerformanceInput{Metrics: metrics, Failed: !response.OK(), RequestFinishedAt: finishedAt}
	if in.Failed {
		if core.OperationErrorOf(response).Kind == core.FailureAborted || scope.Context().Err() != nil {
			return nil
		}
	} else {
		in.OutputTokens = sumOutputTokens(entries)
	}
	if dump := pipeline.ServicesOf[*GatewayServices](scope).Dump; dump != nil {
		dump.SetTTFTMS(nil)
	}
	return detachPerformance(scope, in)
}

type StreamUsageCompletionStatus struct{ CompletedNormally, Aborted, Panicked bool }
type StreamUsageAccumulator interface {
	Observe(event any) error
	Finish(StreamUsageCompletionStatus) ([]UsageEntry, error)
}
type StreamMeteringOptions struct {
	Metrics                           contracts.PerformanceMetricsContext
	DialStartedAt                     time.Time
	IsFirstOutputToken, IsInBandError func(any) bool
	Accumulator                       StreamUsageAccumulator
}

// Finishing usage must not prevent performance from being recorded, or
// replace an error already being propagated by a failed producer.
func finishUsage(acc StreamUsageAccumulator, status StreamUsageCompletionStatus) (entries []UsageEntry, err error) {
	if acc == nil {
		return nil, nil
	}
	defer func() {
		if p := recover(); p != nil {
			if e, ok := p.(error); ok {
				err = e
			} else {
				err = &pipeline.Thrown{Value: p}
			}
		}
	}()
	entries, err = acc.Finish(status)
	if err != nil {
		return nil, err
	}
	return entries, nil
}

func WrapMeteredStream[T any](scope *pipeline.StageScope, stream pipeline.Stream[T], options StreamMeteringOptions) (pipeline.Stream[T], error) {
	return pipeline.NewStream(scope, pipeline.StreamOptions{MoveResources: []pipeline.Resource{stream}}, func(ctx context.Context, producer *pipeline.StageScope, yield pipeline.Yield[T]) (err error) {
		reader, err := stream.Open(producer)
		if err != nil {
			return err
		}
		services := pipeline.ServicesOf[*GatewayServices](producer)
		dump := services.Dump
		var first time.Time
		var ttft *float64
		var settled, inBand bool
		settle := func(status StreamUsageCompletionStatus, failed bool) error {
			settled = true
			entries, finishErr := finishUsage(options.Accumulator, status)
			if err := EmitUsageEntries(producer, entries); err != nil {
				return err
			}
			if first.IsZero() && dump != nil {
				dump.SetTTFTMS(nil)
			}
			if status.Panicked {
				return nil
			}
			if !status.Aborted {
				in := shared.PerformanceInput{Metrics: options.Metrics, Failed: failed, TTFTMS: ttft, OutputTokens: sumOutputTokens(entries)}
				// Elapsed time from the first token keeps the subtraction monotonic.
				if !first.IsZero() {
					in.FirstOutputTokenAt = new(float64)
					in.RequestFinishedAt = float64(time.Since(first)) / 1e6
				}
				if err := detachPerformance(producer, in); err != nil {
					return err
				}
			}
			return finishErr
		}
		defer func() {
			p := recover()
			discardErr := reader.Discard()
			if !settled {
				outcome := StreamUsageCompletionStatus{Aborted: ctx.Err() != nil, Panicked: p != nil || err != nil}
				if e := settle(outcome, true); e != nil {
					err = e
				}
			}
			// Token predicates signal malformed events by throwing a JS TypeError.
			// Return it directly so the pipeline does not wrap it as a Go panic.
			if thrown, ok := p.(*jsonx.TypeError); ok {
				err = thrown
			} else if p != nil {
				panic(p)
			}
			if err == nil {
				err = discardErr
			}
		}()
		for item, readErr := range reader.All() {
			if readErr != nil {
				return readErr
			}
			if !item.OK() {
				aborted := IsAbortedOperationStreamError(item.Err) || ctx.Err() != nil
				if err := settle(StreamUsageCompletionStatus{Aborted: aborted}, true); err != nil {
					return err
				}
				yield(item)
				return nil
			}
			if first.IsZero() && options.IsFirstOutputToken != nil && options.IsFirstOutputToken(item.Value) {
				first = time.Now()
				if !options.DialStartedAt.IsZero() {
					ttft = new(shared.RoundTime(float64(first.Sub(options.DialStartedAt)) / 1e6))
				}
				if dump != nil {
					dump.SetTTFTMS(ttft)
				}
			}
			if options.IsInBandError != nil && options.IsInBandError(item.Value) {
				inBand = true
				// Before a disconnect the foreground reports the error itself.
				if dump != nil && services.AttemptRetention != nil && services.AttemptRetention.ForegroundAborted() {
					if err := dump.Failed("Upstream SSE reported an error"); err != nil {
						return err
					}
				}
			}
			if options.Accumulator != nil {
				if err := options.Accumulator.Observe(item.Value); err != nil {
					return err
				}
			}
			yield(item)
		}
		return settle(StreamUsageCompletionStatus{CompletedNormally: true}, inBand)
	})
}
