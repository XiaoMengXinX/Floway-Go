package repo

import (
	"context"
	"errors"
)

// User is an account of the dashboard.
type User struct {
	ID           int64
	Username     string
	Email        *string
	PasswordHash *string // nil if a password cannot be used
	IsAdmin      bool
	CreatedAt    string
	DeletedAt    *string
}

const userColumns = "id, username, email, password_hash, is_admin, created_at, deleted_at"

func readUser(scan scanFunc) (*User, error) {
	var user User
	var isAdmin int64
	err := scan(&user.ID, &user.Username, &user.Email, &user.PasswordHash, &isAdmin, &user.CreatedAt, &user.DeletedAt)
	user.IsAdmin = isAdmin == 1
	return &user, err
}

// UserStore stores users. Lists are in the order of the ids.
type UserStore struct{ *database }

func (s *UserStore) query(ctx context.Context, condition string, args ...any) ([]*User, error) {
	return queryAll(ctx, s.database, readUser, "SELECT "+userColumns+" FROM users "+condition, args...)
}

// List returns the users that are not deleted.
func (s *UserStore) List(ctx context.Context) ([]*User, error) {
	return s.query(ctx, "WHERE deleted_at IS NULL ORDER BY id")
}

// ListIncludingDeleted returns all users.
func (s *UserStore) ListIncludingDeleted(ctx context.Context) ([]*User, error) {
	return s.query(ctx, "ORDER BY id")
}

// GetByID returns a user that is not deleted, or nil.
func (s *UserStore) GetByID(ctx context.Context, id int64) (*User, error) {
	return s.getByID(ctx, s.db, id)
}

func (s *UserStore) getByID(ctx context.Context, q queryer, id int64) (*User, error) {
	if err := s.before(ctx, "users.getById"); err != nil {
		return nil, err
	}
	return first(queryAllOn(ctx, q, readUser, "SELECT "+userColumns+" FROM users WHERE id = ? AND deleted_at IS NULL", id))
}

// FindByUsername returns a user that is not deleted, or nil. The case of ASCII
// letters is ignored.
func (s *UserStore) FindByUsername(ctx context.Context, username string) (*User, error) {
	return first(s.query(ctx, "WHERE username = ? AND deleted_at IS NULL", username))
}

// FindByEmail returns the active owner using SQLite NOCASE comparison.
func (s *UserStore) FindByEmail(ctx context.Context, email string) (*User, error) {
	return first(s.query(ctx, "WHERE email = ? AND deleted_at IS NULL", email))
}

// CreateNewUser inserts template with an id above all others and returns it.
func (s *UserStore) CreateNewUser(ctx context.Context, template User) (*User, error) {
	if err := s.before(ctx, "users.createNewUser"); err != nil {
		return nil, err
	}
	id, err := queryAll(ctx, s.database, readColumn[int64], "INSERT INTO users ("+userColumns+`)
		SELECT COALESCE(MAX(id), 0) + 1, ?, ?, ?, ?, ?, ? FROM users RETURNING id`,
		template.Username, template.Email, template.PasswordHash, template.IsAdmin, template.CreatedAt, template.DeletedAt)
	if err != nil {
		return nil, err
	}
	if len(id) == 0 {
		return nil, errors.New("createNewUser: insert returned no rows")
	}
	template.ID = id[0]
	return &template, nil
}

// Save inserts a user or replaces everything but CreatedAt.
func (s *UserStore) Save(ctx context.Context, user *User) error {
	_, err := s.batch(ctx, saveUserStatement(user, float64(user.ID)))
	return err
}

// SaveWithGroups is Save and makes the user a member of exactly the given
// groups, or does neither.
func (s *UserStore) SaveWithGroups(ctx context.Context, user *User, groupIDs []int64) error {
	_, err := s.batch(ctx, append([]Statement{saveUserStatement(user, float64(user.ID))}, userGroupStatements(user.ID, groupIDs, s.isoNow())...)...)
	return err
}

func saveUserStatement(user *User, id float64) Statement {
	return statement("INSERT INTO users ("+userColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET username = excluded.username, email = excluded.email, password_hash = excluded.password_hash,
			is_admin = excluded.is_admin, deleted_at = excluded.deleted_at`,
		id, user.Username, user.Email, user.PasswordHash, user.IsAdmin, user.CreatedAt, user.DeletedAt)
}

// SoftDelete marks a user as deleted and reports whether it was not before.
// Memberships, sessions and API keys stay.
func (s *UserStore) SoftDelete(ctx context.Context, id int64) (bool, error) {
	if err := s.before(ctx, "users.softDelete"); err != nil {
		return false, err
	}
	return s.execHit(ctx, "UPDATE users SET deleted_at = ? WHERE id = ? AND deleted_at IS NULL", s.isoNow(), id)
}
