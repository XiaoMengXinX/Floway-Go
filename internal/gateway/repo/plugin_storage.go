package repo

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
)

type StoredPluginKV struct {
	Key, ValueJSON string
	Version        int64
	ExpiresAt      *int64
	UpdatedAt      int64
}
type StoredPluginFile struct {
	Key, StorageKey, ContentType string
	SizeBytes                    int64
	ExpiresAt                    *int64
	UpdatedAt                    int64
}
type PluginKVWrite struct {
	OK      bool
	Version int64
}
type PluginKVIncrementTTL struct {
	ExpiresAt *int64
	Mode      string
}
type PluginStorageListQuery struct {
	Prefix, Cursor *string
	Limit          int
}
type PluginStoragePage[T any] struct {
	Items      []T
	NextCursor *string
}
type PluginFileDeletion struct {
	Deleted    bool
	StorageKey *string
}
type PluginStorageStore struct{ *database }
type ScopedPluginStorage struct {
	store *PluginStorageStore
	scope PluginStorageScope
}

func (s *PluginStorageStore) Scoped(scope PluginStorageScope) *ScopedPluginStorage {
	return &ScopedPluginStorage{s, scope}
}
func scopedTransaction[T any](ctx context.Context, s *ScopedPluginStorage, f func(*PluginStorageStore, queryerExecutor, string) (T, error)) (T, error) {
	var zero T
	if s.scope.PluginID == "" || s.scope.Generation == "" {
		return zero, fmt.Errorf("inactive plugin scope")
	}
	tx, e := s.store.db.BeginTx(ctx, nil)
	if e != nil {
		return zero, sqldb.AsError(e)
	}
	defer tx.Rollback()
	n, e := executeCount(ctx, tx, statement("UPDATE plugin_storage_scopes SET generation=generation WHERE "+currentPluginStorageScope, s.scope.PluginID, s.scope.Generation))
	if e != nil {
		return zero, e
	}
	if n != 1 {
		return zero, fmt.Errorf("inactive plugin scope")
	}
	v, e := f(s.store, tx, s.scope.PluginID)
	if e != nil {
		return zero, e
	}
	if e = tx.Commit(); e != nil {
		return zero, sqldb.AsError(e)
	}
	return v, nil
}

type queryerExecutor interface {
	queryer
	execer
}

func readKV(scan scanFunc) (*StoredPluginKV, error) {
	var v StoredPluginKV
	e := scan(&v.Key, &v.ValueJSON, &v.Version, &v.ExpiresAt, &v.UpdatedAt)
	return &v, e
}
func readPluginFile(scan scanFunc) (*StoredPluginFile, error) {
	var v StoredPluginFile
	e := scan(&v.Key, &v.StorageKey, &v.ContentType, &v.SizeBytes, &v.ExpiresAt, &v.UpdatedAt)
	return &v, e
}

const kvColumns = "key,value_json,version,expires_at,updated_at"
const fileColumns = "key,storage_key,content_type,size_bytes,expires_at,updated_at"
const isLive = " AND (expires_at IS NULL OR expires_at>?)"

func kvGet(ctx context.Context, q queryer, id, key string, now int64) (*StoredPluginKV, error) {
	return first(queryAllOn(ctx, q, readKV, "SELECT "+kvColumns+" FROM plugin_kv WHERE plugin_id=? AND key=?"+isLive, id, key, now))
}
func fileGet(ctx context.Context, q queryer, id, key string, now int64) (*StoredPluginFile, error) {
	return first(queryAllOn(ctx, q, readPluginFile, "SELECT "+fileColumns+" FROM plugin_files WHERE plugin_id=? AND key=?"+isLive, id, key, now))
}
func (s *PluginStorageStore) FileGet(ctx context.Context, id, key string, now int64) (*StoredPluginFile, error) {
	return fileGet(ctx, s.db, id, key, now)
}
func (s *ScopedPluginStorage) KVGet(ctx context.Context, key string, now int64) (*StoredPluginKV, error) {
	return scopedTransaction(ctx, s, func(_ *PluginStorageStore, q queryerExecutor, id string) (*StoredPluginKV, error) {
		return kvGet(ctx, q, id, key, now)
	})
}
func (s *ScopedPluginStorage) FileGet(ctx context.Context, key string, now int64) (*StoredPluginFile, error) {
	return scopedTransaction(ctx, s, func(_ *PluginStorageStore, q queryerExecutor, id string) (*StoredPluginFile, error) {
		return fileGet(ctx, q, id, key, now)
	})
}

const kvInsert = "INSERT INTO plugin_kv(plugin_id,key,value_json,version,expires_at,updated_at) VALUES(?,?,?,1,?,?)"
const kvReplace = " ON CONFLICT(plugin_id,key) DO UPDATE SET value_json=excluded.value_json,version=CASE WHEN plugin_kv.expires_at<=excluded.updated_at THEN 1 ELSE plugin_kv.version+1 END,expires_at=excluded.expires_at,updated_at=excluded.updated_at"

func setKV(ctx context.Context, q queryer, id, key, value string, expires *int64, now int64) (int64, error) {
	return first(queryAllOn(ctx, q, readColumn[int64], kvInsert+kvReplace+" RETURNING version", id, key, value, expires, now))
}
func (s *ScopedPluginStorage) KVSet(ctx context.Context, key, value string, expires *int64, now int64) (int64, error) {
	return scopedTransaction(ctx, s, func(_ *PluginStorageStore, q queryerExecutor, id string) (int64, error) {
		return setKV(ctx, q, id, key, value, expires, now)
	})
}
func (s *ScopedPluginStorage) KVSetIfAbsent(ctx context.Context, key, value string, expires *int64, now int64) (PluginKVWrite, error) {
	return scopedTransaction(ctx, s, func(_ *PluginStorageStore, q queryerExecutor, id string) (PluginKVWrite, error) {
		v, e := first(queryAllOn(ctx, q, readColumn[int64], kvInsert+kvReplace+" WHERE plugin_kv.expires_at<=excluded.updated_at RETURNING version", id, key, value, expires, now))
		return PluginKVWrite{v > 0, v}, e
	})
}
func (s *ScopedPluginStorage) KVCompareAndSet(ctx context.Context, key string, version int64, value string, expires Optional[*int64], now int64) (PluginKVWrite, error) {
	return scopedTransaction(ctx, s, func(_ *PluginStorageStore, q queryerExecutor, id string) (PluginKVWrite, error) {
		sql := "UPDATE plugin_kv SET value_json=?,version=version+1,updated_at=?"
		a := []any{value, now}
		if expires.Set {
			sql += ",expires_at=?"
			a = append(a, expires.Value)
		}
		sql += " WHERE plugin_id=? AND key=? AND version=?" + isLive + " RETURNING version"
		a = append(a, id, key, version, now)
		v, e := first(queryAllOn(ctx, q, readColumn[int64], sql, a...))
		return PluginKVWrite{v > 0, v}, e
	})
}
func (s *ScopedPluginStorage) KVIncrement(ctx context.Context, key string, delta float64, ttl *PluginKVIncrementTTL, now int64) (float64, error) {
	return scopedTransaction(ctx, s, func(_ *PluginStorageStore, q queryerExecutor, id string) (float64, error) {
		current, e := kvGet(ctx, q, id, key, now)
		if e != nil {
			return 0, e
		}
		v := delta
		var expiry *int64
		if ttl != nil {
			expiry = ttl.ExpiresAt
		}
		if current != nil {
			n, e := strconv.ParseFloat(current.ValueJSON, 64)
			if e != nil || math.IsNaN(n) || math.IsInf(n, 0) {
				return 0, fmt.Errorf("KV entry %q is not finite numeric JSON", key)
			}
			v += n
			if ttl == nil || ttl.Mode == "create-only" {
				expiry = current.ExpiresAt
			}
		}
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, fmt.Errorf("KV increment overflow")
		}
		_, e = setKV(ctx, q, id, key, strconv.FormatFloat(v, 'g', -1, 64), expiry, now)
		return v, e
	})
}
func (s *ScopedPluginStorage) KVDelete(ctx context.Context, key string, now int64) (bool, error) {
	return scopedTransaction(ctx, s, func(_ *PluginStorageStore, q queryerExecutor, id string) (bool, error) {
		old, e := kvGet(ctx, q, id, key, now)
		if e != nil {
			return false, e
		}
		_, e = execute(ctx, q, statement("DELETE FROM plugin_kv WHERE plugin_id=? AND key=?", id, key))
		return old != nil, e
	})
}
func listStorage[T any](ctx context.Context, q queryer, id string, o PluginStorageListQuery, now int64, table, cols string, read func(scanFunc) (T, error), key func(T) string) (PluginStoragePage[T], error) {
	var page PluginStoragePage[T]
	if o.Limit <= 0 || o.Limit == math.MaxInt {
		return page, fmt.Errorf("invalid list limit")
	}
	sql := "SELECT " + cols + " FROM " + table + " WHERE plugin_id=?" + isLive
	args := []any{id, now}
	if o.Cursor != nil {
		sql += " AND key>?"
		args = append(args, *o.Cursor)
	}
	if o.Prefix != nil && *o.Prefix != "" {
		prefix := strings.ToValidUTF8(*o.Prefix, "�")
		sql += " AND key>=?"
		args = append(args, prefix)
		r := []rune(prefix)
		for i := len(r) - 1; i >= 0; i-- {
			if r[i] < utf8.MaxRune {
				r[i]++
				if r[i] == 0xD800 {
					r[i] = 0xE000
				}
				sql += " AND key<?"
				args = append(args, string(r[:i+1]))
				break
			}
		}
	}
	rows, e := queryAllOn(ctx, q, read, sql+" ORDER BY key LIMIT ?", append(args, o.Limit+1)...)
	if e != nil {
		return page, e
	}
	if len(rows) > o.Limit {
		k := key(rows[o.Limit-1])
		page.NextCursor = &k
		rows = rows[:o.Limit]
	}
	page.Items = rows
	return page, nil
}
func (s *ScopedPluginStorage) KVList(ctx context.Context, o PluginStorageListQuery, now int64) (PluginStoragePage[*StoredPluginKV], error) {
	return scopedTransaction(ctx, s, func(_ *PluginStorageStore, q queryerExecutor, id string) (PluginStoragePage[*StoredPluginKV], error) {
		return listStorage(ctx, q, id, o, now, "plugin_kv", kvColumns, readKV, func(v *StoredPluginKV) string { return v.Key })
	})
}
func (s *ScopedPluginStorage) FileList(ctx context.Context, o PluginStorageListQuery, now int64) (PluginStoragePage[*StoredPluginFile], error) {
	return scopedTransaction(ctx, s, func(_ *PluginStorageStore, q queryerExecutor, id string) (PluginStoragePage[*StoredPluginFile], error) {
		return listStorage(ctx, q, id, o, now, "plugin_files", fileColumns, readPluginFile, func(v *StoredPluginFile) string { return v.Key })
	})
}
func (s *ScopedPluginStorage) FileStage(ctx context.Context, key, storage string, collectAfter int64) error {
	_, e := scopedTransaction(ctx, s, func(_ *PluginStorageStore, q queryerExecutor, id string) (bool, error) {
		// Never make an adopted blob collectible again. Include even expired
		// metadata: only the retirement trigger can relinquish its ownership.
		n, e := executeCount(ctx, q, statement("INSERT INTO spilled_files(file_key,owner_kind,owner_key,state,collect_after) SELECT ?,'plugin-file',json_array(?,?,?),'staged',? WHERE NOT EXISTS (SELECT 1 FROM plugin_files WHERE storage_key=?)", storage, id, key, s.scope.Generation, collectAfter, storage))
		if e != nil {
			return false, e
		}
		if n != 1 {
			return false, fmt.Errorf("plugin file storage key is already referenced")
		}
		return true, nil
	})
	return e
}
func (s *ScopedPluginStorage) FileCommitStaged(ctx context.Context, v StoredPluginFile) error {
	_, e := scopedTransaction(ctx, s, func(_ *PluginStorageStore, q queryerExecutor, id string) (bool, error) {
		n, e := executeCount(ctx, q, statement("DELETE FROM spilled_files WHERE file_key=? AND owner_kind='plugin-file' AND owner_key=json_array(?,?,?) AND state='staged' AND claim_token IS NULL", v.StorageKey, id, v.Key, s.scope.Generation))
		if e != nil {
			return false, e
		}
		if n != 1 {
			return false, fmt.Errorf("staged plugin file unavailable")
		}
		_, e = execute(ctx, q, statement("INSERT INTO plugin_files(plugin_id,key,storage_key,content_type,size_bytes,expires_at,updated_at) VALUES(?,?,?,?,?,?,?) ON CONFLICT(plugin_id,key) DO UPDATE SET storage_key=excluded.storage_key,content_type=excluded.content_type,size_bytes=excluded.size_bytes,expires_at=excluded.expires_at,updated_at=excluded.updated_at", id, v.Key, v.StorageKey, v.ContentType, v.SizeBytes, v.ExpiresAt, v.UpdatedAt))
		return e == nil, e
	})
	return e
}

// FileDelete returns metadata of the removed entry, not authorization to
// delete its blob. Only the spilled-files retirement collector may delete a
// physical key after all references have gone.
func (s *ScopedPluginStorage) FileDelete(ctx context.Context, key string, now int64) (PluginFileDeletion, error) {
	return scopedTransaction(ctx, s, func(_ *PluginStorageStore, q queryerExecutor, id string) (PluginFileDeletion, error) {
		v, e := first(queryAllOn(ctx, q, readPluginFile, "DELETE FROM plugin_files WHERE plugin_id=? AND key=? RETURNING "+fileColumns, id, key))
		if e != nil || v == nil {
			return PluginFileDeletion{}, e
		}
		return PluginFileDeletion{v.ExpiresAt == nil || *v.ExpiresAt > now, &v.StorageKey}, nil
	})
}
func (s *PluginStorageStore) KVDeleteExpired(ctx context.Context, now int64, limit int) (int64, error) {
	return executeCount(ctx, s.db, statement("DELETE FROM plugin_kv WHERE rowid IN(SELECT rowid FROM plugin_kv WHERE expires_at<=? ORDER BY expires_at,plugin_id,key LIMIT ?)", now, limit))
}

// FileDeleteExpired returns removed metadata keys for batch accounting.
// These are not physical deletion candidates; the retirement trigger and
// spilled-files collector decide that independently.
func (s *PluginStorageStore) FileDeleteExpired(ctx context.Context, now int64, limit int) ([]string, error) {
	return queryAllOn(ctx, s.db, readColumn[string], "DELETE FROM plugin_files WHERE rowid IN(SELECT rowid FROM plugin_files WHERE expires_at<=? ORDER BY expires_at,plugin_id,key LIMIT ?) RETURNING storage_key", now, limit)
}
