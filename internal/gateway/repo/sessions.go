package repo

import "context"

// Session is a login. Its id is the token that the browser keeps.
type Session struct {
	ID         string
	UserID     int64
	CreatedAt  string
	LastSeenAt string
	ExpiresAt  *string
}

const sessionColumns = "id, user_id, created_at, last_seen_at, expires_at"

func readSession(scan scanFunc) (*Session, error) {
	var session Session
	err := scan(&session.ID, &session.UserID, &session.CreatedAt, &session.LastSeenAt, &session.ExpiresAt)
	return &session, err
}

// SessionStore stores sessions.
type SessionStore struct{ *database }

// GetByIDAndTouch returns a session with LastSeenAt set to now, which is stored,
// or nil.
func (s *SessionStore) GetByIDAndTouch(ctx context.Context, id string) (*Session, error) {
	if err := s.before(ctx, "sessions.getByIdAndTouch"); err != nil {
		return nil, err
	}
	now := s.isoNow()
	session, err := first(queryAll(ctx, s.database, readSession, "SELECT "+sessionColumns+" FROM sessions WHERE id = ? AND (expires_at IS NULL OR expires_at > ?)", id, now))
	if err != nil || session == nil {
		return nil, err
	}
	session.LastSeenAt = now
	if _, err := s.exec(ctx, "UPDATE sessions SET last_seen_at = ? WHERE id = ?", session.LastSeenAt, id); err != nil {
		return nil, err
	}
	return session, nil
}

// Create starts a session.
func (s *SessionStore) Create(ctx context.Context, userID int64, expiresAt *string) (*Session, error) {
	id, err := randomHex(s.random, sessionTokenBytes)
	if err != nil {
		return nil, err
	}
	now := s.isoNow()
	session := &Session{ID: id, UserID: userID, CreatedAt: now, LastSeenAt: now, ExpiresAt: expiresAt}
	if _, err := s.exec(ctx, "INSERT INTO sessions ("+sessionColumns+") VALUES (?, ?, ?, ?, ?)", id, userID, now, now, session.ExpiresAt); err != nil {
		return nil, err
	}
	return session, nil
}

// DeleteByID reports whether the session existed.
func (s *SessionStore) DeleteByID(ctx context.Context, id string) (bool, error) {
	return s.execHit(ctx, "DELETE FROM sessions WHERE id = ?", id)
}

// DeleteByUserID returns the number of deleted sessions.
func (s *SessionStore) DeleteByUserID(ctx context.Context, userID int64) (int64, error) {
	if err := s.before(ctx, "sessions.deleteByUserId"); err != nil {
		return 0, err
	}
	return s.exec(ctx, "DELETE FROM sessions WHERE user_id = ?", userID)
}

// DeleteByUserIDExcept keeps one session of the user and returns the number of
// deleted ones.
func (s *SessionStore) DeleteByUserIDExcept(ctx context.Context, userID int64, exceptID string) (int64, error) {
	if err := s.before(ctx, "sessions.deleteByUserIdExcept"); err != nil {
		return 0, err
	}
	return s.exec(ctx, "DELETE FROM sessions WHERE user_id = ? AND id <> ?", userID, exceptID)
}

// DeleteExpired removes sessions whose fixed expiration has been reached.
func (s *SessionStore) DeleteExpired(ctx context.Context, now string) (int64, error) {
	if err := s.before(ctx, "sessions.deleteExpired"); err != nil {
		return 0, err
	}
	return s.exec(ctx, "DELETE FROM sessions WHERE expires_at IS NOT NULL AND expires_at <= ?", now)
}
