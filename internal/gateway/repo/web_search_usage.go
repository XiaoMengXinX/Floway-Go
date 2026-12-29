package repo

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type WebSearchUsageStore struct{ *database }
type WebSearchUsageQuery struct {
	Backend, KeyID, Action, Start, End string
}

func (s *WebSearchUsageStore) write(ctx context.Context, r contracts.WebSearchUsageRecord, value string) error {
	if _, err := contracts.AssertWebSearchBackendName(string(r.Backend)); err != nil {
		return err
	}
	_, err := s.exec(ctx, `INSERT INTO search_usage(backend,key_id,action,hour,requests) VALUES(?,?,?,?,?)
 ON CONFLICT(backend,key_id,action,hour) DO UPDATE SET requests=`+value, string(r.Backend), r.KeyID, r.Action, r.Hour, r.Requests)
	return err
}

func (s *WebSearchUsageStore) Record(ctx context.Context, r contracts.WebSearchUsageRecord) error {
	return s.write(ctx, r, "requests+excluded.requests")
}

func (s *WebSearchUsageStore) Set(ctx context.Context, r contracts.WebSearchUsageRecord) error {
	return s.write(ctx, r, "excluded.requests")
}

func readWebSearchUsage(scan scanFunc) (contracts.WebSearchUsageRecord, error) {
	var r contracts.WebSearchUsageRecord
	var backend string
	if err := scan(&backend, &r.KeyID, &r.Action, &r.Hour, &r.Requests); err != nil {
		return r, err
	}
	if r.Action != "search" && r.Action != "fetch_page" {
		return r, jsonx.TypeErrorf("Invalid search usage action: %s", r.Action)
	}
	name, err := contracts.AssertWebSearchBackendName(backend)
	r.Backend = name
	return r, err
}

const searchUsageSQL = "SELECT backend,key_id,action,hour,requests FROM search_usage"

func (s *WebSearchUsageStore) ListAll(ctx context.Context) ([]contracts.WebSearchUsageRecord, error) {
	return queryAll(ctx, s.database, readWebSearchUsage, searchUsageSQL+" ORDER BY hour")
}

func (s *WebSearchUsageStore) Query(ctx context.Context, q WebSearchUsageQuery) ([]contracts.WebSearchUsageRecord, error) {
	if q.Backend != "" {
		if _, err := contracts.AssertWebSearchBackendName(q.Backend); err != nil {
			return nil, err
		}
	}
	return queryAll(ctx, s.database, readWebSearchUsage, searchUsageSQL+` WHERE hour>=?1 AND hour<?2 AND (?3='' OR backend=?3)
 AND (?4='' OR key_id=?4) AND (?5='' OR action=?5) ORDER BY hour`, q.Start, q.End, q.Backend, q.KeyID, q.Action)
}

func (s *WebSearchUsageStore) DeleteAll(ctx context.Context) error {
	_, err := s.exec(ctx, "DELETE FROM search_usage")
	return err
}
