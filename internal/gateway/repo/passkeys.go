package repo

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type Passkey struct {
	ID         string
	UserID     int64
	Name       string
	PublicKey  string
	Counter    int64
	DeviceType string
	BackedUp   bool
	Transports []string
	AAGUID     string
	CreatedAt  string
	LastUsedAt *string
}

type PasskeyStore struct{ *database }

const passkeyColumns = `id, user_id, name, public_key, counter, device_type, backed_up, transports_json, aaguid, created_at, last_used_at`

func readPasskey(scan scanFunc) (*Passkey, error) {
	var key Passkey
	var backedUp int64
	var raw string
	if err := scan(&key.ID, &key.UserID, &key.Name, &key.PublicKey, &key.Counter, &key.DeviceType, &backedUp, &raw, &key.AAGUID, &key.CreatedAt, &key.LastUsedAt); err != nil {
		return nil, err
	}
	key.BackedUp = backedUp == 1
	value, err := parseStoredJSON(raw, "passkeys.transports_json is malformed for "+key.ID)
	if err != nil {
		return nil, err
	}
	invalid := errorText("passkeys.transports_json must be a JSON array of strings for " + key.ID)
	array, ok := value.(*jsonx.Array)
	if !ok {
		return nil, invalid
	}
	key.Transports = make([]string, array.Len())
	for i, item := range array.All() {
		if key.Transports[i], ok = item.(string); !ok {
			return nil, invalid
		}
	}
	return &key, nil
}

func (s *PasskeyStore) ListAll(ctx context.Context) ([]*Passkey, error) {
	return queryAll(ctx, s.database, readPasskey, "SELECT "+passkeyColumns+" FROM passkeys ORDER BY user_id, created_at, id")
}

func (s *PasskeyStore) ListByUserID(ctx context.Context, userID int64) ([]*Passkey, error) {
	return queryAll(ctx, s.database, readPasskey, "SELECT "+passkeyColumns+" FROM passkeys WHERE user_id=? ORDER BY created_at, id", userID)
}

func (s *PasskeyStore) CountByUserIDs(ctx context.Context, userIDs []int64) (map[int64]int64, error) {
	counts := make(map[int64]int64, len(userIDs))
	if len(userIDs) == 0 {
		return counts, nil
	}
	ids := make([]int64, 0, len(userIDs))
	for _, id := range userIDs {
		if _, ok := counts[id]; !ok {
			counts[id] = 0
			ids = append(ids, id)
		}
	}
	type userCount struct{ id, count int64 }
	rows, err := queryAll(ctx, s.database, func(scan scanFunc) (userCount, error) {
		var row userCount
		err := scan(&row.id, &row.count)
		return row, err
	}, `SELECT user_id,count(*) FROM passkeys
		WHERE user_id IN (SELECT value FROM json_each(?)) GROUP BY user_id`, jsonArray(ids))
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		counts[row.id] = row.count
	}
	return counts, nil
}

func (s *PasskeyStore) GetByID(ctx context.Context, id string) (*Passkey, error) {
	return first(queryAll(ctx, s.database, readPasskey, "SELECT "+passkeyColumns+" FROM passkeys WHERE id=?", id))
}

func passkeyInsert(key *Passkey, userID any) Statement {
	return statement("INSERT INTO passkeys ("+passkeyColumns+") VALUES (?,?,?,?,?,?,?,?,?,?,?)",
		key.ID, userID, key.Name, key.PublicKey, key.Counter, key.DeviceType, key.BackedUp, jsonArray(key.Transports), key.AAGUID, key.CreatedAt, key.LastUsedAt)
}

func (s *PasskeyStore) Insert(ctx context.Context, key *Passkey) error {
	_, err := execute(ctx, s.db, passkeyInsert(key, key.UserID))
	return err
}

func (s *PasskeyStore) Rename(ctx context.Context, id string, userID int64, name string) (*Passkey, error) {
	return first(queryAll(ctx, s.database, readPasskey, "UPDATE passkeys SET name=? WHERE id=? AND user_id=? RETURNING "+passkeyColumns, name, id, userID))
}

func (s *PasskeyStore) RecordUse(ctx context.Context, id string, counter int64, backedUp bool, lastUsedAt string) error {
	_, err := s.exec(ctx, "UPDATE passkeys SET counter=?, backed_up=?, last_used_at=? WHERE id=?", counter, backedUp, lastUsedAt, id)
	return err
}

func (d *database) deleteCount(ctx context.Context, label, query string, args ...any) (int64, error) {
	if err := d.before(ctx, label); err != nil {
		return 0, err
	}
	result, err := d.db.ExecContext(ctx, query, bindArgs(args)...)
	if err != nil {
		return 0, sqldb.AsError(err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return 0, errorText("SQLite driver omitted meta.changes for " + label)
	}
	return n, nil
}

func (s *PasskeyStore) DeleteByIDForUser(ctx context.Context, id string, userID int64) (bool, error) {
	n, err := s.deleteCount(ctx, "passkeys.deleteByIdForUser", "DELETE FROM passkeys WHERE id=? AND user_id=?", id, userID)
	return n > 0, err
}

func (s *PasskeyStore) DeleteByUserID(ctx context.Context, userID int64) (int64, error) {
	return s.deleteCount(ctx, "passkeys.deleteByUserId", "DELETE FROM passkeys WHERE user_id=?", userID)
}

type PasskeyChallenge struct {
	ID        string
	Kind      string
	UserID    *int64
	Challenge string
	RPID      string
	Origin    string
	ExpiresAt string
	CreatedAt string
}

type PasskeyChallengeStore struct{ *database }

const challengeColumns = "id, kind, user_id, challenge, rp_id, origin, expires_at, created_at"

func (s *PasskeyChallengeStore) Create(ctx context.Context, c *PasskeyChallenge) error {
	_, err := s.exec(ctx, "INSERT INTO passkey_challenges ("+challengeColumns+") VALUES (?,?,?,?,?,?,?,?)",
		c.ID, c.Kind, c.UserID, c.Challenge, c.RPID, c.Origin, c.ExpiresAt, c.CreatedAt)
	return err
}

func (s *PasskeyChallengeStore) Take(ctx context.Context, id, kind, now string) (*PasskeyChallenge, error) {
	return first(queryAll(ctx, s.database, func(scan scanFunc) (*PasskeyChallenge, error) {
		var c PasskeyChallenge
		if err := scan(&c.ID, &c.Kind, &c.UserID, &c.Challenge, &c.RPID, &c.Origin, &c.ExpiresAt, &c.CreatedAt); err != nil {
			return nil, err
		}
		if jsonx.Compare(c.ExpiresAt, now) <= 0 {
			return nil, nil
		}
		return &c, nil
	}, "DELETE FROM passkey_challenges WHERE id=? AND kind=? RETURNING "+challengeColumns, id, kind))
}

func (s *PasskeyChallengeStore) DeleteByUserID(ctx context.Context, userID int64) (int64, error) {
	return s.deleteCount(ctx, "passkeyChallenges.deleteByUserId", "DELETE FROM passkey_challenges WHERE user_id=?", userID)
}

func (s *PasskeyChallengeStore) DeleteExpired(ctx context.Context, now string) (int64, error) {
	return s.deleteCount(ctx, "passkeyChallenges.deleteExpired", "DELETE FROM passkey_challenges WHERE expires_at<=?", now)
}
