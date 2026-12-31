package repo

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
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

var (
	ErrPluginKVNotNumeric = errors.New("KV entry is not finite numeric JSON")
	ErrPluginKVOverflow   = errors.New("KV increment overflow")
)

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
	*database
	id string
}

func (s *PluginStorageStore) ForPlugin(pluginID string) *ScopedPluginStorage {
	return &ScopedPluginStorage{s.database, pluginID}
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

func (s *PluginStorageStore) FileGet(ctx context.Context, id, key string, now int64) (*StoredPluginFile, error) {
	return first(queryAll(ctx, s.database, readPluginFile, "SELECT "+fileColumns+" FROM plugin_files WHERE plugin_id=? AND key=?"+isLive, id, key, now))
}

func (s *ScopedPluginStorage) KVGet(ctx context.Context, key string, now int64) (*StoredPluginKV, error) {
	return first(queryAll(ctx, s.database, readKV, "SELECT "+kvColumns+" FROM plugin_kv WHERE plugin_id=? AND key=?"+isLive, s.id, key, now))
}

func (s *ScopedPluginStorage) FileGet(ctx context.Context, key string, now int64) (*StoredPluginFile, error) {
	return (&PluginStorageStore{s.database}).FileGet(ctx, s.id, key, now)
}

const kvInsert = "INSERT INTO plugin_kv(plugin_id,key,value_json,version,expires_at,updated_at) VALUES(?,?,?,1,?,?)"
const kvReplace = " ON CONFLICT(plugin_id,key) DO UPDATE SET value_json=excluded.value_json,version=CASE WHEN plugin_kv.expires_at<=excluded.updated_at THEN 1 ELSE plugin_kv.version+1 END,expires_at=excluded.expires_at,updated_at=excluded.updated_at"

func (s *ScopedPluginStorage) KVSet(ctx context.Context, key, value string, expires *int64, now int64) (int64, error) {
	return first(queryAll(ctx, s.database, readColumn[int64], kvInsert+kvReplace+" RETURNING version", s.id, key, value, expires, now))
}

func (s *ScopedPluginStorage) KVSetIfAbsent(ctx context.Context, key, value string, expires *int64, now int64) (PluginKVWrite, error) {
	v, e := first(queryAllOn(ctx, s.db, readColumn[int64], kvInsert+kvReplace+" WHERE plugin_kv.expires_at<=excluded.updated_at RETURNING version", s.id, key, value, expires, now))
	return PluginKVWrite{v > 0, v}, e
}

func (s *ScopedPluginStorage) KVCompareAndSet(ctx context.Context, key string, version int64, value string, expires Optional[*int64], now int64) (PluginKVWrite, error) {
	sql := "UPDATE plugin_kv SET value_json=?,version=version+1,updated_at=?"
	a := []any{value, now}
	if expires.Set {
		sql += ",expires_at=?"
		a = append(a, expires.Value)
	}
	sql += " WHERE plugin_id=? AND key=? AND version=?" + isLive + " RETURNING version"
	a = append(a, s.id, key, version, now)
	v, e := first(queryAllOn(ctx, s.db, readColumn[int64], sql, a...))
	return PluginKVWrite{v > 0, v}, e
}

func (s *ScopedPluginStorage) KVIncrement(ctx context.Context, key string, delta float64, ttl *PluginKVIncrementTTL, now int64) (float64, error) {
	if math.IsInf(delta, 0) || math.IsNaN(delta) {
		return 0, ErrPluginKVOverflow
	}
	// Repo number bindings use REAL. Pass JSON text to preserve SQLite integer addition.
	amount := strconv.FormatFloat(delta, 'f', -1, 64)
	if delta == 0 {
		amount = "0"
	}
	var expires *int64
	reset := ttl != nil && ttl.Mode != "create-only"
	if ttl != nil {
		expires = ttl.ExpiresAt
	}
	// SQLite accepts JSON5 in json_type. Force its malformed JSON error for non-JSON input.
	const incrementSQL = `INSERT INTO plugin_kv(plugin_id,key,value_json,version,expires_at,updated_at)
 VALUES(?1,?2,json_quote(json_extract(?3,'$')),1,?4,?5)
 ON CONFLICT(plugin_id,key) DO UPDATE SET
 value_json=CASE WHEN expires_at<=?5 THEN excluded.value_json ELSE json_quote(json_extract(value_json,'$')+json_extract(?3,'$')) END,
 version=CASE WHEN expires_at<=?5 THEN 1 ELSE version+1 END,
 expires_at=CASE WHEN expires_at<=?5 OR ?6 THEN ?4 ELSE expires_at END,
 updated_at=?5
 WHERE CASE WHEN expires_at<=?5 THEN 1
 WHEN NOT json_valid(value_json) THEN json_type('')
 ELSE json_type(value_json) IN ('integer','real')
 AND json_extract(value_json,'$')+json_extract(?3,'$') BETWEEN -1.7976931348623157e308 AND 1.7976931348623157e308 END
 RETURNING CAST(json_extract(value_json,'$') AS REAL)`
	results, err := queryAllOn(ctx, s.db, readColumn[float64], incrementSQL, s.id, key, amount, expires, now, reset)
	if err != nil {
		return 0, err
	}
	if len(results) == 0 {
		return 0, ErrPluginKVNotNumeric
	}
	return results[0], nil
}

func (s *ScopedPluginStorage) KVDelete(ctx context.Context, key string, now int64) (bool, error) {
	live, err := first(queryAllOn(ctx, s.db, readColumn[int64], "DELETE FROM plugin_kv WHERE plugin_id=? AND key=? RETURNING expires_at IS NULL OR expires_at>?", s.id, key, now))
	return live == 1, err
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
	return listStorage(ctx, s.db, s.id, o, now, "plugin_kv", kvColumns, readKV, func(v *StoredPluginKV) string { return v.Key })
}

func (s *ScopedPluginStorage) FileList(ctx context.Context, o PluginStorageListQuery, now int64) (PluginStoragePage[*StoredPluginFile], error) {
	return listStorage(ctx, s.db, s.id, o, now, "plugin_files", fileColumns, readPluginFile, func(v *StoredPluginFile) string { return v.Key })
}

func (s *ScopedPluginStorage) FilePut(ctx context.Context, v StoredPluginFile) error {
	_, err := s.exec(ctx, `INSERT INTO plugin_files(plugin_id,key,storage_key,content_type,size_bytes,expires_at,updated_at)
 VALUES(?,?,?,?,?,?,?) ON CONFLICT(plugin_id,key) DO UPDATE SET
 storage_key=excluded.storage_key,content_type=excluded.content_type,size_bytes=excluded.size_bytes,
 expires_at=excluded.expires_at,updated_at=excluded.updated_at`, s.id, v.Key, v.StorageKey, v.ContentType, v.SizeBytes, v.ExpiresAt, v.UpdatedAt)
	return err
}

func (s *ScopedPluginStorage) FileDelete(ctx context.Context, key string, now int64) (PluginFileDeletion, error) {
	v, e := first(queryAllOn(ctx, s.db, readPluginFile, "DELETE FROM plugin_files WHERE plugin_id=? AND key=? RETURNING "+fileColumns, s.id, key))
	if e != nil || v == nil {
		return PluginFileDeletion{}, e
	}
	return PluginFileDeletion{v.ExpiresAt == nil || *v.ExpiresAt > now, &v.StorageKey}, nil
}

func (s *PluginStorageStore) KVDeleteExpired(ctx context.Context, now int64, limit int) (int64, error) {
	return executeCount(ctx, s.db, statement("DELETE FROM plugin_kv WHERE rowid IN(SELECT rowid FROM plugin_kv WHERE expires_at<=? ORDER BY expires_at,plugin_id,key LIMIT ?)", now, limit))
}

// FileDeleteExpired returns the blob keys for immediate deletion by the caller.
func (s *PluginStorageStore) FileDeleteExpired(ctx context.Context, now int64, limit int) ([]string, error) {
	return queryAllOn(ctx, s.db, readColumn[string], "DELETE FROM plugin_files WHERE rowid IN(SELECT rowid FROM plugin_files WHERE expires_at<=? ORDER BY expires_at,plugin_id,key LIMIT ?) RETURNING storage_key", now, limit)
}
