package repo

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

var ttftUpperEdgesMS = []float64{100, 200, 300, 500, 700, 1000, 1400, 2000, 2800, 4000, 5500, 8000, 12000, 16000, 24000, 36000, 60000, 120000, 300000}
var tpotUpperEdgesUS = []float64{500, 1000, 2000, 3333, 5000, 6667, 8333, 10000, 12500, 14286, 16667, 20000, 25000, 33333, 40000, 50000, 66667, 100000, 150000, 250000, 500000, 1000000, 2500000, 10000000}

type BucketBounds struct {
	Lower float64
	Upper *float64
}

func bucketForValue(edges []float64, value float64) (BucketBounds, error) {
	var b BucketBounds
	if value < 0 || math.IsNaN(value) || math.IsInf(value, 0) {
		return b, fmt.Errorf("bucketForValue: expected finite non-negative number, got %s", jsonx.FormatFloat(value))
	}
	i, _ := slices.BinarySearch(edges, math.Ceil(value))
	if i > 0 {
		b.Lower = edges[i-1]
	}
	if i < len(edges) {
		b.Upper = new(edges[i])
	}
	return b, nil
}

func BucketForTTFTMS(value float64) (BucketBounds, error) {
	return bucketForValue(ttftUpperEdgesMS, value)
}

func BucketForTPOTUS(value float64) (BucketBounds, error) {
	return bucketForValue(tpotUpperEdgesUS, value)
}

type PerformanceStore struct{ *database }

const performanceDimensions = "hour,key_id,model,upstream,operation,runtime_location"
const performanceCountColumns = "requests,ttft_samples_ok,errors_with_output,errors_no_output,neutral,tpot_samples,ttft_ms_sum,tpot_us_sum"
const insertBucket = "INSERT INTO performance_buckets(" + performanceDimensions + ",metric,lower,upper,count) VALUES(?,?,?,?,?,?,?,?,?,?)"

func buildSummarySQL(add bool) string {
	var assignments []string
	for col := range strings.SplitSeq(performanceCountColumns, ",") {
		value := "excluded." + col
		if add {
			value = col + "+" + value
		}
		assignments = append(assignments, col+"="+value)
	}
	return "INSERT INTO performance_summary(" + performanceDimensions + "," + performanceCountColumns + ") VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(" + performanceDimensions + ") DO UPDATE SET " + strings.Join(assignments, ",")
}

var summaryAddSQL = buildSummarySQL(true)
var summarySetSQL = buildSummarySQL(false)

func dimensionBinds(d contracts.PerformanceDimensions) []any {
	return []any{d.Hour, d.KeyID, d.Model, d.Upstream, string(d.Operation), d.RuntimeLocation}
}

func performanceKey(d contracts.PerformanceDimensions) string {
	return strings.Join([]string{d.Hour, d.KeyID, d.Model, d.Upstream, string(d.Operation), d.RuntimeLocation}, "\x00")
}

func upsertSummary(sql string, r contracts.PerformanceMetricsRecord) Statement {
	return statement(sql, append(dimensionBinds(r.PerformanceDimensions), r.Requests, r.TTFTSamplesOK, r.ErrorsWithOutput, r.ErrorsNoOutput, r.Neutral, r.TPOTSamples, r.TTFTMSSum, r.TPOTUSSum)...)
}

func bucketStatement(d contracts.PerformanceDimensions, metric string, b BucketBounds) Statement {
	return statement(insertBucket+" ON CONFLICT DO UPDATE SET count=count+1", append(dimensionBinds(d), metric, b.Lower, b.Upper, 1)...)
}

func (s *PerformanceStore) RecordSample(ctx context.Context, sample contracts.PerformanceSample) error {
	d := sample.PerformanceDimensions
	r := contracts.PerformanceMetricsRecord{PerformanceDimensions: d, Requests: 1, TTFTMSSum: sample.TTFTMS}
	if sample.Success {
		r.TTFTSamplesOK = 1
	} else {
		r.ErrorsWithOutput = 1
	}
	ttft, err := BucketForTTFTMS(sample.TTFTMS)
	if err != nil {
		return err
	}
	batch := []Statement{{}, bucketStatement(d, contracts.TTFTMetric, ttft)}
	if sample.TPOTUS != nil {
		tpot, err := BucketForTPOTUS(*sample.TPOTUS)
		if err != nil {
			return err
		}
		r.TPOTSamples = 1
		r.TPOTUSSum = *sample.TPOTUS
		batch = append(batch, bucketStatement(d, contracts.TPOTMetric, tpot))
	}
	batch[0] = upsertSummary(summaryAddSQL, r)
	_, err = s.record(ctx, batch...)
	return err
}

func (s *PerformanceStore) RecordZeroOutputError(ctx context.Context, d contracts.PerformanceDimensions) error {
	return s.recordOne(ctx, upsertSummary(summaryAddSQL, contracts.PerformanceMetricsRecord{PerformanceDimensions: d, Requests: 1, ErrorsNoOutput: 1}))
}

func (s *PerformanceStore) RecordNeutral(ctx context.Context, d contracts.PerformanceDimensions) error {
	return s.recordOne(ctx, upsertSummary(summaryAddSQL, contracts.PerformanceMetricsRecord{PerformanceDimensions: d, Requests: 1, Neutral: 1}))
}

func (s *PerformanceStore) Set(ctx context.Context, r contracts.PerformanceMetricsRecord) error {
	args := dimensionBinds(r.PerformanceDimensions)
	batch := []Statement{upsertSummary(summarySetSQL, r), statement("DELETE FROM performance_buckets WHERE ("+performanceDimensions+")=(?,?,?,?,?,?)", args...)}
	for _, b := range r.Buckets {
		batch = append(batch, statement(insertBucket, append(args, b.Metric, b.Lower, b.Upper, b.Count)...))
	}
	_, err := s.batch(ctx, batch...)
	return err
}

func (s *PerformanceStore) DeleteAll(ctx context.Context) error {
	if _, custom := s.db.Driver().(batchDriver); !custom {
		// A sample recorded between the two deletions would lose its summary.
		_, err := s.batch(ctx, statement("DELETE FROM performance_buckets"), statement("DELETE FROM performance_summary"))
		return err
	}
	// Plugin adapters receive two independent statements.
	if _, err := s.exec(ctx, "DELETE FROM performance_buckets"); err != nil {
		return err
	}
	_, err := s.exec(ctx, "DELETE FROM performance_summary")
	return err
}

func scanPerformance(scan scanFunc, d *contracts.PerformanceDimensions, values ...any) error {
	var op string
	dest := []any{&d.Hour, &d.KeyID, &d.Model, &d.Upstream, &op, &d.RuntimeLocation}
	if err := scan(append(dest, values...)...); err != nil {
		return err
	}
	operation, err := contracts.ParsePerformanceOperation(op)
	d.Operation = operation
	return err
}

func (s *PerformanceStore) ListAll(ctx context.Context) ([]*contracts.PerformanceMetricsRecord, error) {
	index := map[string]*contracts.PerformanceMetricsRecord{}
	rows := []*contracts.PerformanceMetricsRecord{}
	var q queryer = s.db
	var tx *sql.Tx
	if _, custom := s.db.Driver().(pairDriver); !custom {
		// Keep both reads on the same SQLite snapshot across concurrent record batches.
		var err error
		tx, err = s.db.BeginTx(ctx, nil)
		if err != nil {
			return nil, sqldb.AsError(err)
		}
		defer tx.Rollback()
		q = tx
	}
	_, err := queryAllOn(ctx, q, func(scan scanFunc) (struct{}, error) {
		r := &contracts.PerformanceMetricsRecord{Buckets: []contracts.PerformanceBucketRow{}}
		err := scanPerformance(scan, &r.PerformanceDimensions, &r.Requests, &r.TTFTSamplesOK, &r.ErrorsWithOutput, &r.ErrorsNoOutput, &r.Neutral, &r.TPOTSamples, &r.TTFTMSSum, &r.TPOTUSSum)
		key := performanceKey(r.PerformanceDimensions)
		if prev := index[key]; prev != nil {
			*prev = *r
		} else {
			index[key] = r
			rows = append(rows, r)
		}
		return struct{}{}, err
	}, "SELECT "+performanceDimensions+","+performanceCountColumns+" FROM performance_summary ORDER BY hour")
	if err != nil {
		return nil, err
	}
	_, err = queryAllOn(ctx, q, func(scan scanFunc) (struct{}, error) {
		var d contracts.PerformanceDimensions
		var b contracts.PerformanceBucketRow
		if err := scanPerformance(scan, &d, &b.Metric, &b.Lower, &b.Upper, &b.Count); err != nil {
			return struct{}{}, err
		}
		key := performanceKey(d)
		r := index[key]
		if r == nil {
			return struct{}{}, fmt.Errorf("performance_buckets row has no matching summary for key %s", key)
		}
		r.Buckets = append(r.Buckets, b)
		return struct{}{}, nil
	}, "SELECT "+performanceDimensions+",metric,lower,upper,count FROM performance_buckets ORDER BY hour,metric,lower")
	if err != nil {
		return nil, err
	}
	if tx != nil {
		if err := tx.Commit(); err != nil {
			return nil, sqldb.AsError(err)
		}
	}
	return rows, nil
}
