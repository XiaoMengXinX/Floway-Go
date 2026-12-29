package repo

import (
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

const (
	itemColumns     = "id,api_key_id,payload_json,item_hash,payload_hash,payload_file_key,refreshed_at"
	itemVersion     = "json_extract(payload_json,'$.version')"
	itemQuerySize   = 80
	itemInsertSize  = 14
	blobInsertSize  = 15
	itemRefreshSize = 45
)

type OpenAIResponsesItemStore struct {
	responsesTable
	files platform.FileStore
	mu    sync.Mutex
	cache []cachedHasher
}

type cachedHasher struct {
	secret string
	h      *responsesHasher
}

func (s *OpenAIResponsesItemStore) cachedHasher(secret string) (*responsesHasher, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, entry := range s.cache {
		if entry.secret == secret {
			copy(s.cache[i:], s.cache[i+1:])
			s.cache[len(s.cache)-1] = entry
			return entry.h, nil
		}
	}
	h, err := newResponsesHasher(secret)
	if err != nil {
		return nil, err
	}
	if len(s.cache) == 64 {
		s.cache = slices.Delete(s.cache, 0, 1)
	}
	s.cache = append(s.cache, cachedHasher{secret, h})
	return h, nil
}

func (s *OpenAIResponsesItemStore) fileStore() platform.FileStore {
	if s.files != nil {
		return s.files
	}
	return platform.GetFileStore()
}

type itemRow struct {
	StoredOpenAIResponsesItem
	raw, hash string
	key       *string
}

func readItemRow(scan scanFunc) (*itemRow, error) {
	var r itemRow
	return &r, scan(&r.ID, &r.APIKeyID, &r.raw, &r.ItemHash, &r.hash, &r.key, &r.RefreshedAt)
}

const visibleItems = "SELECT " + itemColumns + " FROM responses_items WHERE api_key_id=? AND refreshed_at>=? AND " + itemVersion + "=3 AND "

// The file can be retired after the SELECT. Retry only if a different payload replaced it.
func (s *OpenAIResponsesItemStore) hydrateCurrentItem(ctx context.Context, r *itemRow, cutoff int64) (*StoredOpenAIResponsesItem, error) {
	for {
		payload, err := parseStoredPayload(ctx, r.ID, r.raw, r.key, s.fileStore())
		if err == nil {
			if payload == nil {
				return nil, nil
			}
			r.Payload = payload
			return &r.StoredOpenAIResponsesItem, nil
		}
		current, readErr := first(queryAll(ctx, s.database, readItemRow, visibleItems+"id=?", r.APIKeyID, cutoff, r.ID))
		if readErr != nil || current == nil {
			return nil, readErr
		}
		if current.raw == r.raw && equalText(current.key, r.key) {
			return nil, err
		}
		r = current
	}
}

func (s *OpenAIResponsesItemStore) LookupMany(ctx context.Context, key string, ids []string, cutoff int64) ([]StoredOpenAIResponsesItem, error) {
	return s.lookupByColumn(ctx, key, "id", ids, cutoff)
}

func (s *OpenAIResponsesItemStore) LookupManyByItemHash(ctx context.Context, key string, hashes []string, cutoff int64) ([]StoredOpenAIResponsesItem, error) {
	return s.lookupByColumn(ctx, key, "item_hash", hashes, cutoff)
}

func (s *OpenAIResponsesItemStore) lookupByColumn(ctx context.Context, key, column string, values []string, cutoff int64) ([]StoredOpenAIResponsesItem, error) {
	out := []StoredOpenAIResponsesItem{}
	order := "refreshed_at DESC,id"
	if column == "id" {
		order = "(SELECT key FROM json_each(?3) WHERE value=responses_items.id)"
	}
	var matches []*itemRow
	for chunk := range slices.Chunk(uniqueValues(values), itemQuerySize) {
		rows, err := queryAll(ctx, s.database, readItemRow, visibleItems+column+" IN (SELECT value FROM json_each(?)) ORDER BY "+order, key, cutoff, jsonArray(chunk))
		if err != nil {
			return nil, err
		}
		matches = append(matches, rows...)
	}
	for _, row := range matches {
		item, err := s.hydrateCurrentItem(ctx, row, cutoff)
		if err != nil {
			return nil, err
		}
		if item != nil && (column == "id" || item.ItemHash == row.ItemHash || slices.Contains(values, item.ItemHash)) {
			out = append(out, *item)
		}
	}
	return out, nil
}

type keyHashers map[string]*responsesHasher

func (s *OpenAIResponsesItemStore) loadHashers(ctx context.Context, items []StoredOpenAIResponsesItem) (keyHashers, error) {
	ids := make([]string, len(items))
	for i, item := range items {
		ids[i] = item.APIKeyID
	}
	hashers := keyHashers{}
	for chunk := range slices.Chunk(uniqueValues(ids), itemQuerySize) {
		_, err := queryAll(ctx, s.database, func(scan scanFunc) (struct{}, error) {
			var id, secret string
			if err := scan(&id, &secret); err != nil {
				return struct{}{}, err
			}
			parsed, err := ParseServerSecret(secret, "api_keys.server_secret for id="+id)
			if err != nil {
				return struct{}{}, err
			}
			h, err := s.cachedHasher(parsed)
			hashers[id] = h
			return struct{}{}, err
		}, "SELECT id,server_secret FROM api_keys WHERE id IN (SELECT value FROM json_each(?))", jsonArray(chunk))
		if err != nil {
			return nil, err
		}
	}
	return hashers, nil
}

type hashedItem struct {
	StoredOpenAIResponsesItem
	payloadHash string
}
type storedItems map[string]hashedItem

func (item hashedItem) check(other hashedItem) error {
	if item.ID != other.ID || item.APIKeyID != other.APIKeyID || item.ItemHash != other.ItemHash || item.payloadHash != other.payloadHash {
		return errorText("OpenAI Responses item id collision: " + item.ID)
	}
	return nil
}

func (s *OpenAIResponsesItemStore) lookupExisting(ctx context.Context, items []StoredOpenAIResponsesItem, cutoff int64) (storedItems, error) {
	ids := map[string][]string{}
	var keys []string
	for _, item := range items {
		k := item.APIKeyID
		if ids[k] == nil {
			keys = append(keys, k)
		}
		ids[k] = append(ids[k], item.ID)
	}
	out := storedItems{}
	var mu sync.Mutex
	err := parallel(keys, func(k string) error {
		for chunk := range slices.Chunk(uniqueValues(ids[k]), itemQuerySize) {
			rows, err := queryAll(ctx, s.database, func(scan scanFunc) (hashedItem, error) {
				var r hashedItem
				return r, scan(&r.ID, &r.APIKeyID, &r.ItemHash, &r.payloadHash, &r.RefreshedAt)
			}, "SELECT id,api_key_id,item_hash,payload_hash,refreshed_at FROM responses_items WHERE api_key_id=? AND refreshed_at>=? AND "+itemVersion+"=3 AND id IN (SELECT value FROM json_each(?))", k, cutoff, jsonArray(chunk))
			if err != nil {
				return err
			}
			mu.Lock()
			for _, row := range rows {
				out[row.scopedKey()] = row
			}
			mu.Unlock()
		}
		return nil
	})
	return out, err
}

const (
	afterInsert   = "OpenAI Responses item disappeared after insert: "
	beforeRefresh = "OpenAI Responses item disappeared before retention refresh: "
)

func (h keyHashers) require(item StoredOpenAIResponsesItem, message string) (*responsesHasher, error) {
	hasher := h[item.APIKeyID]
	if hasher == nil {
		return nil, errorText(message + item.ID)
	}
	return hasher, nil
}

func uniqueItems(items []StoredOpenAIResponsesItem, hashers keyHashers, missing string) ([]hashedItem, error) {
	seen := map[string]int{}
	out := make([]hashedItem, 0, len(items))
	for _, item := range items {
		h, err := hashers.require(item, missing)
		if err != nil {
			return nil, err
		}
		day, err := QuantizeOpenAIResponsesRefreshedAt(item.RefreshedAt)
		if err != nil {
			return nil, err
		}
		item.RefreshedAt = float64(day)
		k := item.scopedKey()
		i, duplicate := seen[k]
		if duplicate {
			prev := &out[i]
			if prev.ItemHash != item.ItemHash {
				return nil, errorText("OpenAI Responses item id collision: " + item.ID)
			}
			prev.RefreshedAt = max(prev.RefreshedAt, item.RefreshedAt)
			if prev.Payload == item.Payload {
				continue
			}
		}
		digest, err := h.HashValue(item.Payload)
		if err != nil {
			return nil, err
		}
		row := hashedItem{item, digest}
		if duplicate {
			if err := out[i].check(row); err != nil {
				return nil, err
			}
			continue
		}
		seen[k] = len(out)
		out = append(out, row)
	}
	return out, nil
}

type itemWrite struct {
	item        StoredOpenAIResponsesItem
	payloadHash string
	preparedPayload
}

func (s *OpenAIResponsesItemStore) InsertMany(ctx context.Context, items []StoredOpenAIResponsesItem, cutoff int64, source ...platform.FileStore) error {
	if len(items) == 0 {
		return nil
	}
	var hashers keyHashers
	var existing storedItems
	err := parallel([]func() error{
		func() error { var err error; hashers, err = s.loadHashers(ctx, items); return err },
		func() error { var err error; existing, err = s.lookupExisting(ctx, items, cutoff); return err },
	}, func(f func() error) error { return f() })
	if err != nil {
		return err
	}
	unique, err := uniqueItems(items, hashers, afterInsert)
	if err != nil {
		return err
	}
	var pending []hashedItem
	for _, item := range unique {
		if prev, ok := existing[item.scopedKey()]; ok {
			if err := item.check(prev); err != nil {
				return err
			}
		} else {
			pending = append(pending, item)
		}
	}
	if len(pending) > 0 {
		if err := s.insertPending(ctx, pending, hashers, cutoff, existing, source...); err != nil {
			return err
		}
	}
	refresh := map[float64][]hashedItem{}
	var times []float64
	for _, item := range unique {
		current := existing[item.scopedKey()]
		if t := item.RefreshedAt; current.RefreshedAt < t {
			if refresh[t] == nil {
				times = append(times, t)
			}
			refresh[t] = append(refresh[t], item)
		}
	}
	for _, t := range times {
		if err := s.refreshHashed(ctx, refresh[t], int64(t), cutoff); err != nil {
			return err
		}
	}
	return nil
}

func (s *OpenAIResponsesItemStore) insertPending(ctx context.Context, pending []hashedItem, hashers keyHashers, cutoff int64, existing storedItems, source ...platform.FileStore) error {
	files := s.fileStore()
	input := payloadSource(files, source)
	writes := make([]itemWrite, 0, len(pending))
	rows := make([]StoredOpenAIResponsesItem, 0, len(pending))
	for _, row := range pending {
		item := row.StoredOpenAIResponsesItem
		p, err := s.preparePayload(ctx, item, hashers[item.APIKeyID], input)
		if err != nil {
			return err
		}
		writes = append(writes, itemWrite{item, row.payloadHash, p})
		rows = append(rows, item)
	}
	if err := s.stageFiles(ctx, writes); err != nil {
		return err
	}
	for _, w := range writes {
		if err := w.write(ctx, files, input); err != nil {
			return err
		}
	}
	if _, err := s.batch(ctx, itemStatements(writes, cutoff)...); err != nil {
		return err
	}
	stored, err := s.lookupExisting(ctx, rows, cutoff)
	if err != nil {
		return err
	}
	for _, item := range pending {
		current, ok := stored[item.scopedKey()]
		if !ok {
			return errorText(afterInsert + item.ID)
		}
		if err := item.check(current); err != nil {
			return err
		}
		existing[item.scopedKey()] = current
	}
	return nil
}

func (s *OpenAIResponsesItemStore) stageFiles(ctx context.Context, writes []itemWrite) error {
	var batch []Statement
	const stage = `INSERT INTO spilled_files(file_key,owner_kind,owner_key,state,collect_after) VALUES(?,?,?,'staged',?)`
	var due int64
	for _, w := range writes {
		if w.file == nil && len(w.blobs) == 0 {
			continue
		}
		if len(batch) == 0 {
			due = s.now().UnixMilli() + SpilledFileStageGraceMS
		}
		owner := jsonx.NewArray(w.item.APIKeyID, w.item.ID)
		if w.file != nil {
			batch = append(batch, statement(stage, w.file.Key, "responses-item", encodeJSON(owner), due))
		}
		owner.Append(nil)
		for _, b := range w.blobs {
			owner.Set(2, jsonx.Int(int64(b.BlobIndex)))
			batch = append(batch, statement(stage, b.FileKey, "responses-item-blob", encodeJSON(owner), due))
		}
	}
	_, err := s.batch(ctx, batch...)
	return err
}

func valueRows(n int, row string) string { return strings.TrimSuffix(strings.Repeat(row+",", n), ",") }
func itemStatements(writes []itemWrite, cutoff int64) []Statement {
	var batch []Statement
	var blobs [][]any
	for chunk := range slices.Chunk(writes, itemInsertSize) {
		var args []any
		for _, w := range chunk {
			i := w.item
			args = append(args, i.ID, i.APIKeyID, w.payloadJSON, i.ItemHash, w.payloadHash, w.fileKey(), i.RefreshedAt)
			for _, b := range w.blobs {
				blobs = append(blobs, []any{i.APIKeyID, i.ID, b.BlobIndex, b.FileKey, w.sha256, w.fileKey()})
			}
		}
		batch = append(batch, statement(`WITH incoming(`+itemColumns+`) AS (VALUES `+valueRows(len(chunk), "(?,?,?,?,?,?,?)")+`)
 INSERT INTO responses_items(`+itemColumns+`) SELECT * FROM incoming WHERE EXISTS(SELECT 1 FROM api_keys WHERE id=incoming.api_key_id)
 ON CONFLICT(id,api_key_id) DO UPDATE SET payload_json=excluded.payload_json,item_hash=excluded.item_hash,
 payload_hash=excluded.payload_hash,payload_file_key=excluded.payload_file_key,refreshed_at=excluded.refreshed_at
 WHERE refreshed_at<? OR `+itemVersion+" IS NOT 3", append(args, cutoff)...))
	}
	for chunk := range slices.Chunk(blobs, blobInsertSize) {
		batch = append(batch, statement(`WITH blobs(k,i,n,f,sha,object) AS (VALUES `+valueRows(len(chunk), "(?,?,?,?,?,?)")+`)
 INSERT INTO responses_item_blobs(api_key_id,item_id,blob_index,file_key)
 SELECT k,i,n,f FROM blobs JOIN responses_items ON api_key_id=k AND id=i
 WHERE json_extract(payload_json,'$.version')=3 AND json_extract(payload_json,'$.sha256')=sha AND payload_file_key IS object`, slices.Concat(chunk...)...))
	}
	return batch
}

func (s *OpenAIResponsesItemStore) RefreshMany(ctx context.Context, items []StoredOpenAIResponsesItem, refreshedAt float64, cutoff int64) error {
	if len(items) == 0 {
		return nil
	}
	hashers, err := s.loadHashers(ctx, items)
	if err != nil {
		return err
	}
	unique, err := uniqueItems(items, hashers, beforeRefresh)
	if err != nil {
		return err
	}
	t, err := QuantizeOpenAIResponsesRefreshedAt(refreshedAt)
	if err != nil {
		return err
	}
	return s.refreshHashed(ctx, unique, t, cutoff)
}

func (s *OpenAIResponsesItemStore) refreshHashed(ctx context.Context, items []hashedItem, t, cutoff int64) error {
	var keys []string
	groups := map[string][]hashedItem{}
	rows := make([]StoredOpenAIResponsesItem, 0, len(items))
	for _, item := range items {
		k := item.APIKeyID
		if groups[k] == nil {
			keys = append(keys, k)
		}
		groups[k] = append(groups[k], item)
		rows = append(rows, item.StoredOpenAIResponsesItem)
	}
	var batch []Statement
	for _, key := range keys {
		for chunk := range slices.Chunk(groups[key], itemRefreshSize) {
			args := []any{t, key, cutoff, t}
			for _, item := range chunk {
				args = append(args, item.ID, item.payloadHash)
			}
			batch = append(batch, statement("UPDATE responses_items SET refreshed_at=? WHERE api_key_id=? AND refreshed_at>=? AND refreshed_at<? AND "+itemVersion+"=3 AND (id,payload_hash) IN (VALUES "+valueRows(len(chunk), "(?,?)")+")", args...))
		}
	}
	if _, err := s.batch(ctx, batch...); err != nil {
		return err
	}
	stored, err := s.lookupExisting(ctx, rows, cutoff)
	if err != nil {
		return err
	}
	for _, item := range items {
		if _, ok := stored[item.scopedKey()]; !ok {
			return errorText(beforeRefresh + item.ID)
		}
	}
	for _, item := range items {
		if err := item.check(stored[item.scopedKey()]); err != nil {
			return err
		}
	}
	return nil
}
