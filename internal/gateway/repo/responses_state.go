package repo

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

const OpenAIResponsesRefreshGranularityMS = 86400000

func QuantizeOpenAIResponsesRefreshedAt(t float64) (int64, error) {
	n, ok := jsonx.Float(t).SafeInteger()
	if !ok || n < 0 {
		return 0, jsonx.RangeErrorf("OpenAI Responses refresh timestamp must be a non-negative safe integer")
	}
	return n - n%OpenAIResponsesRefreshGranularityMS, nil
}

func OpenAIResponsesStateCutoff(evaluatedAt, retentionSeconds float64) (float64, error) {
	if retentionSeconds == 0 || !contracts.IsOpenAIResponsesRetentionSeconds(jsonx.Float(retentionSeconds)) {
		return 0, jsonx.RangeErrorf("OpenAI Responses retention must be a whole-day integer from 86400 to 315360000 seconds")
	}
	return evaluatedAt - retentionSeconds*1000 - OpenAIResponsesRefreshGranularityMS, nil
}

const effectiveResponsesRetentionSQL = `SELECT CAST(coalesce(
 (SELECT json_extract(settings_json,'$.openaiResponsesRetentionSeconds') FROM client_settings WHERE scope='key' AND scope_id=k.id),
 (SELECT json_extract(settings_json,'$.openaiResponsesRetentionSeconds') FROM client_settings WHERE scope='user' AND scope_id=cast(k.user_id AS TEXT)),
 (SELECT json_extract(settings_json,'$.openaiResponsesRetentionSeconds') FROM client_settings WHERE scope='global' AND scope_id='global'),0) AS INTEGER)
 FROM api_keys k WHERE id=? AND deleted_at IS NULL`

type responsesTable struct {
	*database
	table string
}

func (s responsesTable) DeleteExpiredBatch(ctx context.Context, apiKeyID string, now, limit int64) (int64, error) {
	prefix := `WITH policy(seconds) AS (` + effectiveResponsesRetentionSQL + `) DELETE FROM ` + s.table + ` WHERE rowid IN (
 SELECT rowid FROM ` + s.table + ` WHERE api_key_id=? AND `
	const suffix = " ORDER BY refreshed_at,rowid LIMIT ?)"
	n, err := s.exec(ctx, prefix+`EXISTS(SELECT 1 FROM policy WHERE seconds>0 AND refreshed_at<?-seconds*1000)`+suffix, apiKeyID, apiKeyID, now-OpenAIResponsesRefreshGranularityMS, limit)
	if err != nil || n >= limit {
		return n, err
	}
	rest, err := s.exec(ctx, prefix+"NOT EXISTS(SELECT 1 FROM policy WHERE seconds>0)"+suffix, apiKeyID, apiKeyID, limit-n)
	return n + rest, err
}

func (s responsesTable) FindOldestRefreshedAt(ctx context.Context, apiKeyID string) (*int64, error) {
	return first(queryAll(ctx, s.database, readColumn[*int64], "SELECT min(refreshed_at) FROM "+s.table+" WHERE api_key_id=?", apiKeyID))
}

func (s responsesTable) DeleteAll(ctx context.Context) error {
	_, err := s.exec(ctx, "DELETE FROM "+s.table)
	return err
}

type StoredOpenAIResponsesSnapshot struct {
	ID, APIKeyID string
	ItemIDs      jsonx.Value
	RefreshedAt  float64
}

func (s StoredOpenAIResponsesSnapshot) Clone() StoredOpenAIResponsesSnapshot {
	switch ids := s.ItemIDs.(type) {
	case *jsonx.Array:
		s.ItemIDs = ids.ShallowCopy()
	case string:
		a := jsonx.NewArray()
		for ids != "" {
			head, rest := jsonx.CutUTF16(ids, 1)
			a.Append(head)
			ids = rest
		}
		s.ItemIDs = a
	default:
		panic(jsonx.TypeErrorf("snapshot.itemIds is not iterable"))
	}
	return s
}

// ItemIDStrings returns the string elements of ItemIDs in order.
func (s StoredOpenAIResponsesSnapshot) ItemIDStrings() []string {
	a, ok := s.ItemIDs.(*jsonx.Array)
	if !ok {
		return nil
	}
	ids := make([]string, 0, a.Len())
	for _, v := range a.All() {
		if id, ok := v.(string); ok {
			ids = append(ids, id)
		}
	}
	return ids
}

type OpenAIResponsesSnapshotStore struct{ responsesTable }

func decodeSnapshotItemIDs(raw, id, key string) (jsonx.Value, error) {
	return parseStoredJSON(raw, "responses_snapshots.item_ids_json is malformed for id="+id+", api_key_id="+key)
}

func readSnapshot(scan scanFunc) (*StoredOpenAIResponsesSnapshot, error) {
	var s StoredOpenAIResponsesSnapshot
	var raw string
	if err := scan(&s.ID, &s.APIKeyID, &raw, &s.RefreshedAt); err != nil {
		return nil, err
	}
	ids, err := decodeSnapshotItemIDs(raw, s.ID, s.APIKeyID)
	if err != nil {
		return nil, err
	}
	s.ItemIDs = ids
	return &s, nil
}

func (s *OpenAIResponsesSnapshotStore) Lookup(ctx context.Context, key, id string, cutoff int64) (*StoredOpenAIResponsesSnapshot, error) {
	return first(queryAll(ctx, s.database, readSnapshot, "SELECT id,api_key_id,item_ids_json,refreshed_at FROM responses_snapshots WHERE api_key_id=? AND id=? AND refreshed_at>=?", key, id, cutoff))
}

func (s *OpenAIResponsesSnapshotStore) Insert(ctx context.Context, snapshot StoredOpenAIResponsesSnapshot) error {
	t, err := QuantizeOpenAIResponsesRefreshedAt(snapshot.RefreshedAt)
	if err != nil {
		return err
	}
	_, err = s.exec(ctx, `INSERT INTO responses_snapshots(id,api_key_id,item_ids_json,refreshed_at) VALUES(?,?,?,?)
 ON CONFLICT(id,api_key_id) DO UPDATE SET item_ids_json=excluded.item_ids_json,refreshed_at=excluded.refreshed_at
 WHERE refreshed_at<excluded.refreshed_at`, snapshot.ID, snapshot.APIKeyID, encodeJSON(snapshot.ItemIDs), t)
	return err
}

type StoredUpstreamResponsesState struct {
	UpstreamID, APIKeyID, PrefixHash, ResponseID string
	ParentPrefixHash                             *string
	ExpiresAt                                    int64
}

type UpstreamResponsesStateMatch struct {
	PrefixHash, ResponseID string
	ExpiresAt              int64
}

type UpstreamResponsesStateBackend interface {
	LookupLongestPrefix(context.Context, string, string, []string, int64) (*UpstreamResponsesStateMatch, error)
	Upsert(context.Context, StoredUpstreamResponsesState) error
	DeleteAncestors(context.Context, string, string, string) (int64, error)
}

type UpstreamResponsesStateStore struct{ *database }

func (s *UpstreamResponsesStateStore) LookupLongestPrefix(ctx context.Context, upstream, key string, candidates []string, now int64) (*UpstreamResponsesStateMatch, error) {
	if len(candidates) == 0 {
		return nil, nil
	}
	return first(queryAll(ctx, s.database, func(scan scanFunc) (*UpstreamResponsesStateMatch, error) {
		var m UpstreamResponsesStateMatch
		return &m, scan(&m.PrefixHash, &m.ResponseID, &m.ExpiresAt)
	}, `SELECT prefix_hash,response_id,expires_at FROM json_each(?) c JOIN upstream_responses_state ON prefix_hash=c.value
 WHERE upstream_id=? AND api_key_id=? AND expires_at>? ORDER BY c.key LIMIT 1`, jsonArray(candidates), upstream, key, now))
}

func (s *UpstreamResponsesStateStore) Upsert(ctx context.Context, r StoredUpstreamResponsesState) error {
	_, err := s.exec(ctx, `INSERT INTO upstream_responses_state(upstream_id,api_key_id,prefix_hash,response_id,parent_prefix_hash,expires_at)
 VALUES(?,?,?,?,?,?) ON CONFLICT(upstream_id,api_key_id,prefix_hash) DO UPDATE SET response_id=excluded.response_id,
 parent_prefix_hash=excluded.parent_prefix_hash,expires_at=excluded.expires_at WHERE excluded.expires_at>=expires_at`, r.UpstreamID, r.APIKeyID, r.PrefixHash, r.ResponseID, r.ParentPrefixHash, r.ExpiresAt)
	return err
}

const maxAncestorDeleteDepth = 1000

func (s *UpstreamResponsesStateStore) DeleteAncestors(ctx context.Context, upstream, key, prefix string) (int64, error) {
	return s.exec(ctx, `WITH RECURSIVE chain(hash,depth) AS (
 VALUES(?3,0) UNION ALL SELECT parent_prefix_hash,depth+1 FROM chain JOIN upstream_responses_state
 ON upstream_id=?1 AND api_key_id=?2 AND prefix_hash=hash WHERE depth<?4 AND parent_prefix_hash IS NOT NULL)
 DELETE FROM upstream_responses_state WHERE upstream_id=?1 AND api_key_id=?2 AND prefix_hash IN (SELECT hash FROM chain)`, upstream, key, prefix, maxAncestorDeleteDepth)
}

func (s *UpstreamResponsesStateStore) DeleteExpiredBatch(ctx context.Context, now, limit int64) (int64, error) {
	return s.exec(ctx, `DELETE FROM upstream_responses_state WHERE (upstream_id,api_key_id,prefix_hash) IN
 (SELECT upstream_id,api_key_id,prefix_hash FROM upstream_responses_state WHERE expires_at<=? ORDER BY expires_at LIMIT ?)`, now, limit)
}
