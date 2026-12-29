package repo

import (
	"context"
	"math"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

// UpstreamMetricsIntervalMS is the time in milliseconds for which a series has
// at most one sample.
const UpstreamMetricsIntervalMS = 60000

const (
	upstreamMetricColumns = "upstream_id, metric_name, metric_labels, timestamp, value"
	upstreamMetricOrder   = " ORDER BY timestamp, upstream_id, metric_name, metric_labels"
)

func encodeMetricIdentity(identity shared.MetricIdentity) (name, labels string, err error) {
	identity, err = shared.NormalizeMetricIdentity(identity.Name, identity.Labels)
	if err != nil {
		return "", "", err
	}
	return identity.Name, encodeJSON(identity.Labels), nil
}

func readUpstreamMetric(scan scanFunc) (contracts.UpstreamMetricRecord, error) {
	var record contracts.UpstreamMetricRecord
	var name, labelsJSON string
	err := scan(&record.UpstreamID, &name, &labelsJSON, &record.Timestamp, &record.Value)
	if err != nil {
		return record, err
	}
	labels, err := zodx.ParseJSON(labelsJSON)
	if err != nil {
		return record, err
	}
	record.MetricIdentity, err = shared.NormalizeMetricIdentity(name, labels)
	return record, err
}

// UpstreamMetricStore stores time series. Lists are in the order of time,
// upstream, name and labels.
type UpstreamMetricStore struct{ *database }

func (s *UpstreamMetricStore) write(ctx context.Context, upstreamID string, sample shared.MetricSample, condition string) error {
	name, labels, err := encodeMetricIdentity(sample.MetricIdentity)
	if err != nil {
		return err
	}
	_, err = s.exec(ctx, `INSERT INTO upstream_metrics (upstream_id, metric_name, metric_labels, bucket, timestamp, value)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (upstream_id, metric_name, metric_labels, bucket)
			DO UPDATE SET timestamp = excluded.timestamp, value = excluded.value`+condition,
		upstreamID, name, labels, math.Floor(sample.Timestamp/UpstreamMetricsIntervalMS), sample.Timestamp, sample.Value)
	return err
}

// Record stores a sample unless there is a later one in the same interval.
func (s *UpstreamMetricStore) Record(ctx context.Context, upstreamID string, sample shared.MetricSample) error {
	return s.write(ctx, upstreamID, sample, " WHERE excluded.timestamp >= timestamp")
}

// Set stores a sample in place of that in the same interval.
func (s *UpstreamMetricStore) Set(ctx context.Context, record contracts.UpstreamMetricRecord) error {
	return s.write(ctx, record.UpstreamID, record.MetricSample, "")
}

// ListAll returns all samples.
func (s *UpstreamMetricStore) ListAll(ctx context.Context) ([]contracts.UpstreamMetricRecord, error) {
	return queryAll(ctx, s.database, readUpstreamMetric, "SELECT "+upstreamMetricColumns+" FROM upstream_metrics"+upstreamMetricOrder)
}

// DeleteAll removes all samples.
func (s *UpstreamMetricStore) DeleteAll(ctx context.Context) error {
	_, err := s.exec(ctx, "DELETE FROM upstream_metrics")
	return err
}

// Query returns the last sample of each series of an upstream in each step
// milliseconds from start, until but without end.
func (s *UpstreamMetricStore) Query(ctx context.Context, upstreamID string, start, end, step float64) ([]contracts.UpstreamMetricRecord, error) {
	return queryAll(ctx, s.database, readUpstreamMetric, `SELECT upstream_id, metric_name, metric_labels, MAX(timestamp) AS timestamp, value
		FROM upstream_metrics WHERE upstream_id = ?1 AND timestamp >= ?2 AND timestamp < ?3
		GROUP BY metric_name, metric_labels, CAST((upstream_metrics.timestamp - ?2) / ?4 AS INTEGER)`+upstreamMetricOrder,
		upstreamID, start, end, step)
}
