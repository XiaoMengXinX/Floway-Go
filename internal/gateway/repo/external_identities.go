package repo

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type ExternalIdentity struct {
	Issuer, Subject  string
	UserID           int64
	ProviderUsername string
	IDTokenClaims    *jsonx.Object
	CreatedAt        string
}

type RemovedExternalUser struct {
	ID                          int64
	Username                    string
	Email                       *string
	ProviderUsername, DeletedAt string
}

type ExternalUserProvision struct {
	Issuer, Subject, ProviderUsername string
	IDTokenClaims                     *jsonx.Object
	Username                          string
	Email                             *string
	DefaultKey                        ExternalUserKey
	GroupIDs                          []int64
	CreatedAt                         string
}

type ExternalUserKey struct{ ID, Name, Key, ServerSecret string }

type ExternalIdentityStore struct{ *database }

const identityColumns = "issuer, subject, user_id, provider_username, id_token_claims_json, created_at"

func readExternalIdentity(scan scanFunc) (*ExternalIdentity, error) {
	var v ExternalIdentity
	var raw string
	if err := scan(&v.Issuer, &v.Subject, &v.UserID, &v.ProviderUsername, &raw, &v.CreatedAt); err != nil {
		return nil, err
	}
	label := fmt.Sprintf(" for (%s, %s)", v.Issuer, v.Subject)
	value, err := parseStoredJSON(raw, "id_token_claims_json is malformed"+label)
	if err != nil {
		return nil, err
	}
	var ok bool
	v.IDTokenClaims, ok = value.(*jsonx.Object)
	if !ok {
		return nil, errorText("id_token_claims_json must be a JSON object" + label)
	}
	return &v, nil
}

func (s *ExternalIdentityStore) query(ctx context.Context, condition string, args ...any) ([]*ExternalIdentity, error) {
	return queryAll(ctx, s.database, readExternalIdentity, "SELECT "+identityColumns+" FROM external_identities "+condition, args...)
}

func (s *ExternalIdentityStore) ListAll(ctx context.Context) ([]*ExternalIdentity, error) {
	return s.query(ctx, "ORDER BY user_id")
}

func (s *ExternalIdentityStore) Find(ctx context.Context, issuer, subject string) (*ExternalIdentity, error) {
	return first(s.query(ctx, "WHERE issuer=? AND subject=?", issuer, subject))
}

func (s *ExternalIdentityStore) GetByUserID(ctx context.Context, id int64) (*ExternalIdentity, error) {
	return first(s.query(ctx, "WHERE user_id=?", id))
}

func (s *ExternalIdentityStore) ListRemovedUsers(ctx context.Context) ([]*RemovedExternalUser, error) {
	return queryAll(ctx, s.database, func(scan scanFunc) (*RemovedExternalUser, error) {
		var v RemovedExternalUser
		err := scan(&v.ID, &v.Username, &v.Email, &v.ProviderUsername, &v.DeletedAt)
		return &v, err
	}, `SELECT u.id, u.username, u.email, e.provider_username, u.deleted_at
		FROM users u JOIN external_identities e ON e.user_id=u.id WHERE u.deleted_at IS NOT NULL ORDER BY u.id`)
}

func (s *ExternalIdentityStore) UpdateSnapshot(ctx context.Context, issuer, subject, providerUsername string, claims *jsonx.Object) error {
	_, err := s.exec(ctx, `UPDATE external_identities SET provider_username=?, id_token_claims_json=? WHERE issuer=? AND subject=?`,
		providerUsername, encodeJSON(claims), issuer, subject)
	return err
}

func (s *ExternalIdentityStore) ReleaseRemoved(ctx context.Context, userID int64) (bool, error) {
	return s.requireHit(ctx, "externalIdentities.releaseRemoved", `DELETE FROM external_identities WHERE user_id=? AND NOT EXISTS
		(SELECT 1 FROM users WHERE id=external_identities.user_id AND deleted_at IS NULL)`, userID)
}

var (
	constraintFailed = regexp.MustCompile(`\bconstraint failed\b`)
	identityConflict = regexp.MustCompile(`external_identities\.issuer,\s*external_identities\.subject`)
	userConflict     = regexp.MustCompile(`idx_users_(username|email)_active|users\.(username|email)`)
)

// ProvisionUser creates the account, binding, key and memberships atomically.
func (s *ExternalIdentityStore) ProvisionUser(ctx context.Context, v ExternalUserProvision) (string, error) {
	const owner = "(SELECT user_id FROM external_identities WHERE issuer=? AND subject=?)"
	k := v.DefaultKey
	statements := []Statement{
		statement("INSERT INTO users ("+userColumns+`) SELECT COALESCE(MAX(id),0)+1, ?, ?, NULL, 0, ?, NULL FROM users`, v.Username, v.Email, v.CreatedAt),
		statement("INSERT INTO external_identities ("+identityColumns+`) VALUES (?, ?,
		(SELECT id FROM users WHERE username=? AND deleted_at IS NULL), ?, ?, ?)`,
			v.Issuer, v.Subject, v.Username, v.ProviderUsername, encodeJSON(v.IDTokenClaims), v.CreatedAt),
		statement("INSERT INTO api_keys ("+apiKeyColumns+`) VALUES (?, `+owner+`, ?, ?, ?, ?, NULL, 1, NULL, NULL, NULL)`,
			k.ID, v.Issuer, v.Subject, k.Name, k.Key, k.ServerSecret, v.CreatedAt),
	}
	for _, id := range v.GroupIDs {
		statements = append(statements, statement(`INSERT INTO group_members (group_id,user_id,created_at)
		VALUES ((SELECT id FROM groups WHERE id=? AND deleted_at IS NULL), `+owner+", ?)", id, v.Issuer, v.Subject, v.CreatedAt))
	}
	_, err := s.batch(ctx, statements...)
	if err == nil {
		return "created", nil
	}
	msg := strings.ToLower(err.Error())
	if !constraintFailed.MatchString(msg) {
		return "", err
	}
	switch {
	case identityConflict.MatchString(msg):
		return "identity-exists", nil
	case strings.Contains(msg, "group_members.group_id"):
		return "group-missing", nil
	case userConflict.MatchString(msg):
		// The user insert can fail before checking the binding and groups.
		existing, readErr := s.Find(ctx, v.Issuer, v.Subject)
		if readErr != nil {
			return "", readErr
		}
		if existing != nil {
			return "identity-exists", nil
		}
		groups := GroupStore{s.database}
		for _, id := range v.GroupIDs {
			group, readErr := groups.GetByID(ctx, id)
			if readErr != nil {
				return "", readErr
			}
			if group == nil {
				return "group-missing", nil
			}
		}
		if strings.Contains(msg, "email") {
			return "email-taken", nil
		}
		return "username-taken", nil
	}
	return "", err
}

type UsersRestoreInput struct {
	Mode               string
	Users              []*User
	ExternalIdentities []*ExternalIdentity
	Passkeys           []*Passkey
}

// RestoreUsers replaces or merges accounts, bindings and passkeys in one transaction.
func (r *Repo) RestoreUsers(ctx context.Context, input UsersRestoreInput) error {
	if r.database == nil || r.db == nil {
		return errorText("restoreUsers requires atomic SQL batch support")
	}
	var statements []Statement
	if input.Mode == "replace" {
		statements = append(statements, statement("DELETE FROM passkey_challenges"), statement("DELETE FROM passkeys"),
			statement("DELETE FROM sessions"), statement("DELETE FROM external_identities"), statement("DELETE FROM users"))
	}
	for _, user := range input.Users {
		statements = append(statements, saveUserStatement(user, restoreID(user.ID)))
	}
	for _, v := range input.ExternalIdentities {
		// A change of owner must fail the batch via the NOT NULL constraint.
		statements = append(statements, statement("INSERT INTO external_identities ("+identityColumns+`) VALUES (?,?,?,?,?,?)
		ON CONFLICT(issuer,subject) DO UPDATE SET
		user_id=CASE WHEN external_identities.user_id = excluded.user_id THEN excluded.user_id END,
		provider_username=excluded.provider_username, id_token_claims_json=excluded.id_token_claims_json`,
			v.Issuer, v.Subject, restoreID(v.UserID), v.ProviderUsername, encodeJSON(v.IDTokenClaims), v.CreatedAt))
	}
	for _, key := range input.Passkeys {
		stmt := passkeyInsert(key, restoreID(key.UserID))
		stmt.SQL += ` ON CONFLICT(id) DO UPDATE SET
		user_id=CASE WHEN passkeys.user_id=excluded.user_id THEN excluded.user_id END,
		name=excluded.name, public_key=excluded.public_key, counter=excluded.counter,
		device_type=excluded.device_type, backed_up=excluded.backed_up, transports_json=excluded.transports_json,
		aaguid=excluded.aaguid, created_at=excluded.created_at, last_used_at=excluded.last_used_at`
		statements = append(statements, stmt)
	}
	if len(statements) == 0 {
		if adapter, ok := r.db.Driver().(batchDriver); ok {
			_, err := adapter.Batch(ctx, nil)
			return err
		}
	}
	_, err := r.batch(ctx, statements...)
	return err
}
