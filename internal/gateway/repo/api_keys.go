package repo

import (
	"context"
	"fmt"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

// APIKey is a key with which clients call the gateway. Times are ISO 8601.
type APIKey struct {
	ID                   string
	UserID               int64
	Name                 string
	Key                  string
	ServerSecret         string
	CreatedAt            string
	LastUsedAt           *string  // nil if never used
	UpstreamIDs          []string // nil for all upstreams, unlike an empty list
	Enabled              bool
	DeletedAt            *string
	DumpRetentionSeconds *int64 // nil if nothing is dumped
}

// APIKeyUpdate changes the fields that are set.
type APIKeyUpdate struct {
	Name                 Optional[string]
	Key                  Optional[string]
	Enabled              Optional[bool]
	UpstreamIDs          Optional[[]string]
	DumpRetentionSeconds Optional[*int64]
}

const apiKeyColumns = "id, user_id, name, key, server_secret, created_at, last_used_at, enabled, upstream_ids, deleted_at, dump_retention_seconds"

func serializeUpstreamIDs(ids []string) *string {
	if ids == nil {
		return nil
	}
	text := jsonArray(ids)
	return &text
}

func parseUpstreamIDs(raw *string, label string) ([]string, error) {
	if raw == nil {
		return nil, nil
	}
	value, err := zodx.ParseJSON(*raw)
	if err != nil {
		return nil, fmt.Errorf("upstream_ids JSON is malformed for %s: %s", label, err)
	}
	array, ok := value.(*jsonx.Array)
	if !ok {
		return nil, fmt.Errorf("upstream_ids is not an array for %s", label)
	}
	ids := make([]string, 0, array.Len())
	for _, item := range array.All() {
		id, ok := item.(string)
		if !ok {
			return nil, fmt.Errorf("upstream_ids contains non-string entries for %s", label)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func readAPIKey(scan scanFunc) (*APIKey, error) {
	var key APIKey
	var enabled int64
	var upstreamIDs *string
	err := scan(&key.ID, &key.UserID, &key.Name, &key.Key, &key.ServerSecret, &key.CreatedAt, &key.LastUsedAt,
		&enabled, &upstreamIDs, &key.DeletedAt, &key.DumpRetentionSeconds)
	if err != nil {
		return nil, err
	}
	key.Enabled = enabled == 1
	if _, err := ParseServerSecret(key.ServerSecret, "api_keys.server_secret for id="+key.ID); err != nil {
		return nil, err
	}
	if key.UpstreamIDs, err = parseUpstreamIDs(upstreamIDs, "api_keys.id="+key.ID); err != nil {
		return nil, err
	}
	return &key, nil
}

// APIKeyStore stores API keys. Lists are in the order of
// [contracts.CompareAPIKeysByName].
type APIKeyStore struct{ *database }

func (s *APIKeyStore) query(ctx context.Context, condition string, args ...any) ([]*APIKey, error) {
	keys, err := queryAll(ctx, s.database, readAPIKey, "SELECT "+apiKeyColumns+" FROM api_keys "+condition, args...)
	if err != nil {
		return nil, err
	}
	return contracts.SortAPIKeysByName(keys, func(key *APIKey) contracts.NamedAPIKey {
		return contracts.NamedAPIKey{ID: key.ID, Name: key.Name}
	}), nil
}

func (s *APIKeyStore) first(ctx context.Context, condition string, args ...any) (*APIKey, error) {
	return first(queryAll(ctx, s.database, readAPIKey, "SELECT "+apiKeyColumns+" FROM api_keys "+condition, args...))
}

// List returns the keys that are not deleted.
func (s *APIKeyStore) List(ctx context.Context) ([]*APIKey, error) {
	return s.query(ctx, "WHERE deleted_at IS NULL")
}

// ListIncludingDeleted returns all keys.
func (s *APIKeyStore) ListIncludingDeleted(ctx context.Context) ([]*APIKey, error) {
	return s.query(ctx, "")
}

// ListByUserID returns the keys of a user that are not deleted.
func (s *APIKeyStore) ListByUserID(ctx context.Context, userID int64) ([]*APIKey, error) {
	if err := s.before(ctx, "apiKeys.listByUserId"); err != nil {
		return nil, err
	}
	return s.query(ctx, "WHERE user_id = ? AND deleted_at IS NULL", userID)
}

// ListByUserIDIncludingDeleted returns all keys of a user.
func (s *APIKeyStore) ListByUserIDIncludingDeleted(ctx context.Context, userID int64) ([]*APIKey, error) {
	return s.query(ctx, "WHERE user_id = ?", userID)
}

// FindByRawKey returns the key with the given secret text, which may be
// disabled, or nil.
func (s *APIKeyStore) FindByRawKey(ctx context.Context, rawKey string) (*APIKey, error) {
	return s.findByRawKey(ctx, s.db, rawKey)
}

func (s *APIKeyStore) findByRawKey(ctx context.Context, q queryer, rawKey string) (*APIKey, error) {
	if err := s.before(ctx, "apiKeys.findByRawKey"); err != nil {
		return nil, err
	}
	return first(queryAllOn(ctx, q, readAPIKey, "SELECT "+apiKeyColumns+" FROM api_keys WHERE key = ? AND deleted_at IS NULL", rawKey))
}

// GetByID returns a key that is not deleted, or nil.
func (s *APIKeyStore) GetByID(ctx context.Context, id string) (*APIKey, error) {
	return s.first(ctx, "WHERE id = ? AND deleted_at IS NULL", id)
}

// Save inserts a key or replaces everything but CreatedAt. It can delete or
// restore the key.
func (s *APIKeyStore) Save(ctx context.Context, key *APIKey) error {
	if err := s.before(ctx, "apiKeys.save"); err != nil {
		return err
	}
	_, err := s.exec(ctx, "INSERT INTO api_keys ("+apiKeyColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET user_id = excluded.user_id, name = excluded.name, key = excluded.key,
			server_secret = excluded.server_secret, last_used_at = excluded.last_used_at, enabled = excluded.enabled,
			upstream_ids = excluded.upstream_ids, deleted_at = excluded.deleted_at,
			dump_retention_seconds = excluded.dump_retention_seconds`,
		key.ID, key.UserID, key.Name, key.Key, key.ServerSecret, key.CreatedAt, key.LastUsedAt, key.Enabled,
		serializeUpstreamIDs(key.UpstreamIDs), key.DeletedAt, key.DumpRetentionSeconds)
	return err
}

// Update changes a key that is not deleted and returns it, or nil if there is
// none.
func (s *APIKeyStore) Update(ctx context.Context, id string, update APIKeyUpdate) (*APIKey, error) {
	if err := s.before(ctx, "apiKeys.update"); err != nil {
		return nil, err
	}
	var assignments []string
	var args []any
	assign := func(column string, value any) {
		assignments = append(assignments, column+" = ?")
		args = append(args, value)
	}
	if update.Name.Set {
		assign("name", update.Name.Value)
	}
	if update.Key.Set {
		assign("key", update.Key.Value)
	}
	if update.Enabled.Set {
		assign("enabled", update.Enabled.Value)
	}
	if update.UpstreamIDs.Set {
		assign("upstream_ids", serializeUpstreamIDs(update.UpstreamIDs.Value))
	}
	if update.DumpRetentionSeconds.Set {
		assign("dump_retention_seconds", update.DumpRetentionSeconds.Value)
	}
	if len(assignments) == 0 {
		return s.GetByID(ctx, id)
	}
	return first(queryAll(ctx, s.database, readAPIKey,
		"UPDATE api_keys SET "+strings.Join(assignments, ", ")+" WHERE id = ? AND deleted_at IS NULL RETURNING "+apiKeyColumns,
		append(args, id)...))
}

// SetLastUsedAt has no effect on a deleted key.
func (s *APIKeyStore) SetLastUsedAt(ctx context.Context, id, lastUsedAt string) error {
	return s.recordOne(ctx, statement("UPDATE api_keys SET last_used_at = ? WHERE id = ? AND deleted_at IS NULL", lastUsedAt, id))
}

// SoftDelete marks a key as deleted and reports whether it was not before.
func (s *APIKeyStore) SoftDelete(ctx context.Context, id string) (bool, error) {
	return s.execHit(ctx, "UPDATE api_keys SET deleted_at = ? WHERE id = ? AND deleted_at IS NULL", s.isoNow(), id)
}

// SoftDeleteByUserID marks the keys of a user as deleted and returns their
// number.
func (s *APIKeyStore) SoftDeleteByUserID(ctx context.Context, userID int64) (int64, error) {
	return s.exec(ctx, "UPDATE api_keys SET deleted_at = ? WHERE user_id = ? AND deleted_at IS NULL", s.isoNow(), userID)
}

// DeleteAll removes all rows.
func (s *APIKeyStore) DeleteAll(ctx context.Context) error {
	_, err := s.exec(ctx, "DELETE FROM api_keys")
	return err
}
