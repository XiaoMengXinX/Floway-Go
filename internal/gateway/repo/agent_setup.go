package repo

import (
	"context"
	"errors"
	"regexp"

	setup "github.com/XiaoMengXinX/Floway-Go/internal/gateway/agentsetup/shared"
)

const (
	agentSetupColumns     = "token, user_id, configuration_json, configuration_revision, expires_at, created_at, updated_at"
	agentSetupLatestOrder = "updated_at DESC, created_at DESC, token DESC"
)

var tokenCollisionMessage = regexp.MustCompile(`(?i)UNIQUE constraint failed: agent_setup\.token`)

func readAgentSetup(scan scanFunc) (*setup.AgentSetupRecord, error) {
	var record setup.AgentSetupRecord
	err := scan(&record.Token, &record.UserID, &record.ConfigurationJSON, &record.ConfigurationRevision,
		&record.ExpiresAt, &record.CreatedAt, &record.UpdatedAt)
	return &record, err
}

// AgentSetupStore implements [setup.AgentSetupRepository].
type AgentSetupStore struct{ *database }

var _ setup.AgentSetupRepository = (*AgentSetupStore)(nil)

func (s *AgentSetupStore) first(ctx context.Context, query string, args ...any) (*setup.AgentSetupRecord, error) {
	return first(queryAll(ctx, s.database, readAgentSetup, query, args...))
}

func (s *AgentSetupStore) FindByToken(ctx context.Context, token string) (*setup.AgentSetupRecord, error) {
	if err := s.before(ctx, "agentSetup.findByToken"); err != nil {
		return nil, err
	}
	return s.first(ctx, "SELECT "+agentSetupColumns+" FROM agent_setup WHERE token = ?", token)
}

func (s *AgentSetupStore) LatestByUserID(ctx context.Context, userID int64) (*setup.AgentSetupRecord, error) {
	return s.first(ctx, "SELECT "+agentSetupColumns+" FROM agent_setup WHERE user_id = ? ORDER BY "+agentSetupLatestOrder+" LIMIT 1", userID)
}

func (s *AgentSetupStore) InsertForUser(ctx context.Context, insertion setup.AgentSetupInsertion) (*setup.AgentSetupRecord, error) {
	record, err := s.first(ctx, "INSERT INTO agent_setup ("+agentSetupColumns+") VALUES (?, ?, ?, 1, ?, ?, ?) RETURNING "+agentSetupColumns,
		insertion.Token, insertion.UserID, insertion.ConfigurationJSON, insertion.ExpiresAt, insertion.Now, insertion.Now)
	if err != nil {
		if tokenCollisionMessage.MatchString(err.Error()) {
			return nil, &setup.AgentSetupTokenCollisionError{}
		}
		return nil, err
	}
	if record == nil {
		return nil, errors.New("insertForUser: insert returned no rows")
	}
	return record, nil
}

func (s *AgentSetupStore) UpdateConfiguration(ctx context.Context, update setup.AgentSetupUpdate) (setup.AgentSetupMutation, error) {
	record, err := s.first(ctx, `UPDATE agent_setup SET configuration_json = ?, configuration_revision = configuration_revision + 1,
			expires_at = ?, updated_at = ?
		WHERE user_id = ? AND token = ? AND configuration_revision = ? RETURNING `+agentSetupColumns,
		update.ConfigurationJSON, update.ExpiresAt, update.Now, update.UserID, update.Token, update.ExpectedRevision)
	if err != nil {
		return setup.AgentSetupMutation{}, err
	}
	if record != nil {
		return setup.AgentSetupMutation{Status: setup.AgentSetupOK, Record: record}, nil
	}
	current, err := s.FindByToken(ctx, update.Token)
	if err != nil {
		return setup.AgentSetupMutation{}, err
	}
	if current == nil || current.UserID != update.UserID {
		return setup.AgentSetupMutation{Status: setup.AgentSetupMissing}, nil
	}
	return setup.AgentSetupMutation{Status: setup.AgentSetupRevisionConflict, Record: current}, nil
}

func (s *AgentSetupStore) RenewLease(ctx context.Context, userID int64, token string, expiresAt int64) (setup.AgentSetupStatus, error) {
	result, err := s.RenewLeaseRecord(ctx, userID, token, expiresAt)
	return result.Status, err
}

// RenewLeaseRecord returns the record at the instant the lease was renewed.
func (s *AgentSetupStore) RenewLeaseRecord(ctx context.Context, userID int64, token string, expiresAt int64) (setup.AgentSetupMutation, error) {
	record, err := s.first(ctx, "UPDATE agent_setup SET expires_at=? WHERE user_id=? AND token=? RETURNING "+agentSetupColumns, expiresAt, userID, token)
	if err != nil {
		return setup.AgentSetupMutation{}, err
	}
	if record == nil {
		return setup.AgentSetupMutation{Status: setup.AgentSetupMissing}, nil
	}
	return setup.AgentSetupMutation{Status: setup.AgentSetupOK, Record: record}, nil
}
