package repo

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/collation"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pricing"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

type UsageStore struct{ *database }
type UsageQuery struct {
	KeyIDs     []string
	Start, End string
}

const (
	usageDimensions = "key_id,model,upstream,hour,pricing_selector"
	usageWhere      = "key_id=? AND model=? AND coalesce(upstream,'')=coalesce(?,'') AND hour=? AND pricing_selector=?"
	insertMetric    = "INSERT INTO usage(" + usageDimensions + ",metric,quantity,unit_price) VALUES(?,?,?,?,?,?,?,?)"
	insertRequests  = "INSERT INTO usage_requests(" + usageDimensions + ",requests) VALUES(?,?,?,?,?,?) ON CONFLICT DO UPDATE SET requests="
	// Keep decimal quantities as text. Only the exact integer case can use SQLite arithmetic.
	addMetric = insertMetric + ` ON CONFLICT DO UPDATE SET quantity=CAST(quantity AS INTEGER)+CAST(excluded.quantity AS INTEGER)
 WHERE CAST(CAST(quantity AS INTEGER) AS TEXT)=quantity
 AND CAST(CAST(excluded.quantity AS INTEGER) AS TEXT)=excluded.quantity
 AND CAST(quantity AS INTEGER)<=9223372036854775807-CAST(excluded.quantity AS INTEGER)`
)

func usageBinds(r contracts.UsageRecord) ([]any, error) {
	selector, err := pricing.CanonicalSelectorKey(r.PricingSelector)
	if err != nil {
		return nil, err
	}
	return []any{r.KeyID, r.Model, r.Upstream, r.Hour, selector}, nil
}

func (s *UsageStore) Record(ctx context.Context, r contracts.UsageRecord) error {
	args, err := usageBinds(r)
	if err != nil {
		return err
	}
	requests := statement(insertRequests+"requests+excluded.requests", append(args, r.Requests)...)
	metrics, err := r.MetricRows()
	if err != nil {
		if writeErr := s.recordOne(ctx, requests); writeErr != nil {
			return writeErr
		}
		return err
	}
	batch := []Statement{requests}
	for _, m := range metrics {
		batch = append(batch, statement(addMetric, append(args, m.Metric, m.Quantity, m.UnitPrice)...))
	}
	var changes []int64
	if _, custom := s.db.Driver().(batchDriver); custom {
		changes, err = s.runBatch(ctx, batch, func(i int, v jsonx.Value) error {
			if i == 0 {
				return nil
			}
			text, err := zodx.ToString(v)
			if err != nil {
				return err
			}
			return fmt.Errorf("Invalid usage metric %s change count: %s", metrics[i-1].Metric, text)
		})
	} else {
		changes, err = s.record(ctx, batch...)
	}
	if err != nil {
		return err
	}
	var remaining []contracts.UsageMetricRecord
	for i, n := range changes[1:] {
		switch n {
		case 0:
			remaining = append(remaining, metrics[i])
		case 1:
		default:
			return fmt.Errorf("Invalid usage metric %s change count: %d", metrics[i].Metric, n)
		}
	}
	return parallel(remaining, func(m contracts.UsageMetricRecord) error { return s.addMetricWithCompareAndSwap(ctx, args, m) })
}

func (s *UsageStore) addMetricWithCompareAndSwap(ctx context.Context, identity []any, m contracts.UsageMetricRecord) error {
	const where = usageWhere + " AND metric=?"
	args := append(identity, m.Metric)
	for range 100 {
		old, err := first(queryAll(ctx, s.database, readColumn[*string], "SELECT quantity FROM usage WHERE "+where, args...))
		if err != nil {
			return err
		}
		var changed int64
		if old == nil {
			changed, err = s.execCount(ctx, insertMetric+" ON CONFLICT DO NOTHING", append(args, m.Quantity, m.UnitPrice)...)
		} else {
			sum, errAdd := pricing.AddDecimalStrings(*old, m.Quantity)
			if errAdd != nil {
				return errAdd
			}
			changed, err = s.execCount(ctx, "UPDATE usage SET quantity=? WHERE "+where+" AND quantity=?", append(append([]any{sum}, args...), *old)...)
		}
		if err == ErrMissingChanges {
			if old == nil {
				return errorText("SQL runtime did not report inserted usage row count")
			}
			return errorText("SQL runtime did not report updated usage row count")
		}
		if err != nil || changed > 0 {
			return err
		}
	}
	return fmt.Errorf("Failed to aggregate usage metric %s after 100 concurrent updates", m.Metric)
}

func (s *UsageStore) Set(ctx context.Context, r contracts.UsageRecord) error {
	args, err := usageBinds(r)
	if err != nil {
		return err
	}
	metrics, err := r.MetricRows()
	if err != nil {
		return err
	}
	batch := []Statement{statement("DELETE FROM usage WHERE "+usageWhere, args...)}
	for _, m := range metrics {
		batch = append(batch, statement(insertMetric, append(args, m.Metric, m.Quantity, m.UnitPrice)...))
	}
	batch = append(batch, statement(insertRequests+"excluded.requests", append(args, r.Requests)...))
	_, err = s.batch(ctx, batch...)
	return err
}

func (s *UsageStore) DeleteAll(ctx context.Context) error {
	_, err := s.batch(ctx, statement("DELETE FROM usage"), statement("DELETE FROM usage_requests"))
	return err
}

func (s *UsageStore) Query(ctx context.Context, q UsageQuery) ([]contracts.UsageRecord, error) {
	where := " WHERE hour>=? AND hour<?"
	args := []any{q.Start, q.End}
	if q.KeyIDs != nil {
		where += " AND key_id IN (SELECT value FROM json_each(?))"
		args = append(args, jsonArray(q.KeyIDs))
	}
	return s.rows(ctx, where, args...)
}

func (s *UsageStore) ListAll(ctx context.Context) ([]contracts.UsageRecord, error) {
	return s.rows(ctx, "")
}

type usageRow struct {
	keyID, model   string
	upstream       *string
	hour, selector string
	metric         contracts.UsageMetricRecord
	requests       int64
}

func (r usageRow) bucketKey() string {
	var upstream string
	if r.upstream != nil {
		upstream = *r.upstream
	}
	return strings.Join([]string{r.keyID, r.model, upstream, r.hour, r.selector}, "\x00")
}

func (s *UsageStore) rows(ctx context.Context, where string, args ...any) ([]contracts.UsageRecord, error) {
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

	readMetric := func(scan scanFunc) (usageRow, error) {
		var r usageRow
		err := scan(&r.keyID, &r.model, &r.upstream, &r.hour, &r.selector, &r.metric.Metric, &r.metric.Quantity, &r.metric.UnitPrice)
		return r, err
	}
	readRequests := func(scan scanFunc) (usageRow, error) {
		var r usageRow
		err := scan(&r.keyID, &r.model, &r.upstream, &r.hour, &r.selector, &r.requests)
		return r, err
	}
	const prefix = "SELECT " + usageDimensions + ","
	metrics, requests, err := queryPair(ctx, q,
		prefix+"metric,quantity,unit_price FROM usage"+where+" ORDER BY rowid", readMetric,
		prefix+"requests FROM usage_requests"+where, readRequests, args...)
	if err != nil {
		return nil, err
	}
	if tx != nil {
		if err := tx.Commit(); err != nil {
			return nil, sqldb.AsError(err)
		}
	}
	return assembleUsageRecords([2][]usageRow{metrics, requests})
}

func parseStoredMetric(m contracts.UsageMetricRecord) error {
	if _, err := pricing.ParseBillingMetric(m.Metric, "usage.metric"); err != nil {
		return err
	}
	label := "usage metric " + m.Metric
	quantity, err := pricing.ParseNonNegativeDecimalString(m.Quantity, label+" quantity")
	if err != nil {
		return err
	}
	var price string
	if m.UnitPrice != nil {
		price, err = pricing.ParseNonNegativeDecimalString(*m.UnitPrice, label+" unit price")
		if err != nil {
			return err
		}
	}
	if quantity != m.Quantity {
		return jsonx.TypeErrorf("Stored %s quantity must be canonical: %s", label, jsonx.Quote(m.Quantity.(string)))
	}
	if m.UnitPrice != nil && price != *m.UnitPrice {
		return jsonx.TypeErrorf("Stored %s unit price must be canonical: %s", label, jsonx.Quote(*m.UnitPrice))
	}
	return nil
}

func assembleUsageRecords(parts [2][]usageRow) ([]contracts.UsageRecord, error) {
	records := []contracts.UsageRecord{}
	positions := map[string]int{}
	for part, rows := range parts {
		for _, row := range rows {
			key := row.bucketKey()
			i, ok := positions[key]
			if !ok {
				selector, err := pricing.ParseSelectorKey(row.selector)
				if err != nil {
					return nil, err
				}
				i = len(records)
				positions[key] = i
				records = append(records, contracts.UsageRecord{KeyID: row.keyID, Model: row.model, Upstream: row.upstream, Hour: row.hour, PricingSelector: selector, Metrics: []contracts.UsageMetricRecord{}})
			}
			record := &records[i]
			if part == 1 {
				record.Requests = row.requests
				continue
			}
			m := row.metric
			if err := parseStoredMetric(m); err != nil {
				return nil, err
			}
			for _, prev := range record.Metrics {
				if prev.Metric == m.Metric {
					return nil, fmt.Errorf("Duplicate stored usage metric: %s", m.Metric)
				}
			}
			record.Metrics = append(record.Metrics, m)
		}
	}
	slices.SortStableFunc(records, func(a, b contracts.UsageRecord) int { return collation.Compare(a.Hour, b.Hour) })
	return records, nil
}
