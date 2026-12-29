package shared

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type PerformanceRecorder interface {
	RecordSample(context.Context, contracts.PerformanceSample) error
	RecordNeutral(context.Context, contracts.PerformanceDimensions) error
	RecordZeroOutputError(context.Context, contracts.PerformanceDimensions) error
}

type PerformanceInput struct {
	Metrics                         contracts.PerformanceMetricsContext
	Failed                          bool
	TTFTMS, FirstOutputTokenAt      *float64
	OutputTokens, RequestFinishedAt float64
}

// RoundTime follows Math.round, including negative ties and negative zero.
func RoundTime(n float64) float64 {
	whole, frac := math.Modf(n)
	if frac >= 0.5 {
		return whole + 1
	}
	if frac < -0.5 {
		return whole - 1
	}
	return whole
}

func PersistPerformanceSample(ctx context.Context, recorder PerformanceRecorder, input PerformanceInput) error {
	if input.OutputTokens < 0 {
		return errors.New("recordPerformance: negative outputTokens=" + jsonx.FormatFloat(input.OutputTokens))
	}
	dims := contracts.PerformanceDimensions{PerformanceMetricsContext: input.Metrics, Hour: contracts.HourOf(time.Now())}
	if input.Metrics.Operation != "chat" || input.TTFTMS == nil || input.FirstOutputTokenAt == nil || input.Failed && input.OutputTokens == 0 {
		if input.Failed {
			return recorder.RecordZeroOutputError(ctx, dims)
		}
		return recorder.RecordNeutral(ctx, dims)
	}
	sample := contracts.PerformanceSample{PerformanceDimensions: dims, TTFTMS: *input.TTFTMS, Success: !input.Failed}
	if !(input.OutputTokens < 2) {
		us := RoundTime((input.RequestFinishedAt - *input.FirstOutputTokenAt) * 1000 / (input.OutputTokens - 1))
		sample.TPOTUS = &us
	}
	return recorder.RecordSample(ctx, sample)
}
