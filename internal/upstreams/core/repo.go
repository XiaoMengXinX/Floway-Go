package core

import (
	"context"
	"math"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

// VersionedUpstream is a stored upstream. Version changes with its
// configuration, but not with its state.
type VersionedUpstream struct {
	shared.UpstreamRecord
	Version int64
}

// UpstreamStateRepo stores upstreams.
type UpstreamStateRepo interface {
	// GetByID returns nil if there is no such upstream.
	GetByID(ctx context.Context, id string) (*VersionedUpstream, error)
	// SaveState replaces the state of an upstream by what mutate makes of it.
	// mutate must not modify its argument, returns it if nothing has to be
	// saved, and is called again if the state has changed meanwhile.
	SaveState(ctx context.Context, id string, mutate func(state jsonx.Value, version int64) (jsonx.Value, error)) error
}

// UpstreamMetricsRepo stores time series. A batch may call Record concurrently.
type UpstreamMetricsRepo interface {
	Record(ctx context.Context, upstreamID string, sample shared.MetricSample) error
}

// AsyncMetricRecorder starts a write and calls done once when it settles.
// A batch starts writes in observation order, even when they finish out of order.
type AsyncMetricRecorder interface {
	UpstreamMetricsRepo
	RecordAsync(ctx context.Context, upstreamID string, sample shared.MetricSample, done func(error))
}

// RuntimeRepo is the storage available to upstreams.
type RuntimeRepo struct {
	Upstreams UpstreamStateRepo
	Metrics   UpstreamMetricsRepo
}

func validateMetric(sample shared.MetricSample) error {
	_, integral := jsonx.Float(sample.Timestamp).SafeInteger()
	if math.IsNaN(sample.Value) || math.IsInf(sample.Value, 0) || !integral || sample.Timestamp < 0 {
		return jsonx.TypeErrorf("Invalid upstream metric observation")
	}
	return nil
}

// RecordUpstreamMetric stores a sample whose identity is normalized.
func (r *RuntimeRepo) RecordUpstreamMetric(ctx context.Context, upstreamID string, sample shared.MetricSample) error {
	if err := validateMetric(sample); err != nil {
		return err
	}
	return r.Metrics.Record(ctx, upstreamID, sample)
}

// RecordUpstreamMetrics starts writes in order up to the first invalid identity.
// Failed writes do not stop submission of the remaining observations.
func RecordUpstreamMetrics(ctx context.Context, repo *RuntimeRepo, upstreamID string, metrics []shared.MetricObservation, timestamp float64) error {
	if len(metrics) == 0 {
		return nil
	}
	recorder := repo.Metrics
	async, ok := recorder.(AsyncMetricRecorder)
	completed := make(chan error, len(metrics))
	done := func(err error) { completed <- err }
	var invalid error
	for _, metric := range metrics {
		var labels jsonx.Value
		if metric.Labels != nil {
			labels = metric.Labels
		}
		identity, err := shared.NormalizeMetricIdentity(metric.Name, labels)
		if err != nil {
			return err
		}
		sample := shared.MetricSample{MetricIdentity: identity, Timestamp: timestamp, Value: metric.Value}
		if err := validateMetric(sample); err != nil {
			if invalid == nil {
				invalid = err
			}
			continue
		}
		if ok {
			async.RecordAsync(ctx, upstreamID, sample, done)
			continue
		}
		// A synchronous recorder can block. Start its worker before submitting the next observation.
		started := make(chan struct{})
		go func() {
			close(started)
			done(recorder.Record(ctx, upstreamID, sample))
		}()
		<-started
	}
	// Validation rejects before an asynchronous write can settle.
	if invalid != nil {
		return invalid
	}
	for range metrics {
		if err := <-completed; err != nil {
			return err
		}
	}
	return nil
}

// ScheduledTask holds the services of a scheduled task.
type ScheduledTask struct {
	Fetcher func(ctx context.Context, upstream *shared.UpstreamRecord) (httpx.Fetcher, error)
	Repo    *RuntimeRepo
}

// RunScheduledUsageRefresh calls refresh if the upstream is enabled and the
// interval at which its usage is refreshed has passed since lastObservedAt, a time
// in Unix milliseconds that is nil if there is none.
func RunScheduledUsageRefresh(
	ctx context.Context, upstream *shared.UpstreamRecord, task ScheduledTask, lastObservedAt *float64,
	refresh func(ctx context.Context, fetcher httpx.Fetcher, repo *RuntimeRepo) error,
) error {
	if !upstream.Enabled || upstream.UsageRefreshIntervalMinutes == 0 || math.IsNaN(upstream.UsageRefreshIntervalMinutes) {
		return nil
	}
	if lastObservedAt != nil && float64(time.Now().UnixMilli())-*lastObservedAt < upstream.UsageRefreshIntervalMinutes*60000 {
		return nil
	}
	fetcher, err := task.Fetcher(ctx, upstream)
	if err != nil {
		return err
	}
	return refresh(ctx, fetcher, task.Repo)
}
