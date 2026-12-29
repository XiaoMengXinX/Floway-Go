package repo

import "context"

// Session is a login. Its id is the token that the browser keeps.
type Session struct {
	ID         string
	UserID     int64
	CreatedAt  string
	LastSeenAt string
}

const sessionColumns = "id, user_id, created_at, last_seen_at"

func readSession(scan scanFunc) (*Session, error) {
	var session Session
	err := scan(&session.ID, &session.UserID, &session.CreatedAt, &session.LastSeenAt)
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
	session, err := first(queryAll(ctx, s.database, readSession, "SELECT "+sessionColumns+" FROM sessions WHERE id = ?", id))
	if err != nil || session == nil {
		return nil, err
	}
	session.LastSeenAt = s.isoNow()
	if _, err := s.exec(ctx, "UPDATE sessions SET last_seen_at = ? WHERE id = ?", session.LastSeenAt, id); err != nil {
		return nil, err
	}
	return session, nil
}

// Create starts a session.
func (s *SessionStore) Create(ctx context.Context, userID int64) (*Session, error) {
	id, err := randomHex(s.random, sessionTokenBytes)
	if err != nil {
		return nil, err
	}
	now := s.isoNow()
	session := &Session{id, userID, now, now}
	if _, err := s.exec(ctx, "INSERT INTO sessions ("+sessionColumns+") VALUES (?, ?, ?, ?)", id, userID, now, now); err != nil {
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

// DeleteAll removes all sessions.
func (s *SessionStore) DeleteAll(ctx context.Context) error {
	_, err := s.exec(ctx, "DELETE FROM sessions")
	return err
}
