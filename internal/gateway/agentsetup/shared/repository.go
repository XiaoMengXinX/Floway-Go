package shared

import "context"

// AgentSetupTokenCollisionError reports that a new token exists already.
type AgentSetupTokenCollisionError struct{}

func (e *AgentSetupTokenCollisionError) Error() string {
	return "Agent Setup token collided with an existing lease"
}

// ErrorName returns "AgentSetupTokenCollisionError".
func (e *AgentSetupTokenCollisionError) ErrorName() string { return "AgentSetupTokenCollisionError" }

// AgentSetupRecord is a configuration that agents can fetch with a token until it
// expires. A user can have several. Times are Unix milliseconds.
type AgentSetupRecord struct {
	Token                 string // unique among all users
	UserID                int64
	ConfigurationJSON     string
	ConfigurationRevision int64
	ExpiresAt             int64
	CreatedAt             int64
	UpdatedAt             int64
}

// AgentSetupStatus is the outcome of a write.
type AgentSetupStatus string

const (
	AgentSetupOK               AgentSetupStatus = "ok"
	AgentSetupMissing          AgentSetupStatus = "missing"
	AgentSetupRevisionConflict AgentSetupStatus = "revision-conflict"
)

// AgentSetupMutation is the outcome of an update.
type AgentSetupMutation struct {
	Status AgentSetupStatus
	Record *AgentSetupRecord // the current record; nil if missing
}

// AgentSetupInsertion describes a new record.
type AgentSetupInsertion struct {
	UserID            int64
	Token             string
	ConfigurationJSON string
	Now               int64
	ExpiresAt         int64
}

// AgentSetupUpdate describes a change of a record that must still have the
// expected revision.
type AgentSetupUpdate struct {
	UserID            int64
	Token             string
	ExpectedRevision  int64
	ConfigurationJSON string
	Now               int64
	ExpiresAt         int64
}

// AgentSetupRepository stores records.
type AgentSetupRepository interface {
	// FindByToken returns a record or nil.
	FindByToken(ctx context.Context, token string) (*AgentSetupRecord, error)
	// LatestByUserID returns the last record by UpdatedAt, CreatedAt and Token,
	// even if it is expired, or nil.
	LatestByUserID(ctx context.Context, userID int64) (*AgentSetupRecord, error)
	// InsertForUser adds a record with revision 1. It may remove expired records
	// of the same user. The error for a token that exists is an
	// [*AgentSetupTokenCollisionError].
	InsertForUser(ctx context.Context, insertion AgentSetupInsertion) (*AgentSetupRecord, error)
	// UpdateConfiguration changes a record of the given user, which may be
	// expired, and increments its revision.
	UpdateConfiguration(ctx context.Context, update AgentSetupUpdate) (AgentSetupMutation, error)
	// RenewLease changes nothing but ExpiresAt of a record of the given user,
	// which may be expired. The result is AgentSetupOK or AgentSetupMissing.
	RenewLease(ctx context.Context, userID int64, token string, expiresAt int64) (AgentSetupStatus, error)
}
