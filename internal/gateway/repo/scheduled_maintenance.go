package repo

import (
	"context"
	"errors"
	"fmt"
)

// singleRowChanged interprets the change count of a statement on the only row.
func singleRowChanged(changes int64, action string) (bool, error) {
	if changes != 0 && changes != 1 {
		return false, fmt.Errorf("%s reported an invalid change count: %d", action, changes)
	}
	return changes == 1, nil
}

// ScheduledMaintenanceStore stores the lease that lets one process at a time run
// scheduled maintenance. Times are Unix milliseconds.
type ScheduledMaintenanceStore struct{ *database }

func (s *ScheduledMaintenanceStore) change(ctx context.Context, action, query string, args ...any) (bool, error) {
	changes, err := s.execCount(ctx, query, args...)
	if err == ErrMissingChanges {
		return false, fmt.Errorf("%s reported an invalid change count: undefined", action)
	}
	if err != nil {
		return false, err
	}
	return singleRowChanged(changes, action)
}

// TryClaim takes the lease if it is free or was last renewed before
// staleClaimedBefore, and reports whether it did.
func (s *ScheduledMaintenanceStore) TryClaim(ctx context.Context, token string, now, staleClaimedBefore int64) (bool, error) {
	return s.change(ctx, "Scheduled maintenance claim", `UPDATE scheduled_maintenance SET claim_token = ?, claimed_at = ?
		WHERE singleton = 1 AND (claim_token IS NULL OR claimed_at < ?)`, token, now, staleClaimedBefore)
}

// Renew fails if token does not hold the lease anymore.
func (s *ScheduledMaintenanceStore) Renew(ctx context.Context, token string, now int64) error {
	held, err := s.change(ctx, "Scheduled maintenance renewal",
		"UPDATE scheduled_maintenance SET claimed_at = ? WHERE singleton = 1 AND claim_token = ?", now, token)
	if err == nil && !held {
		err = errors.New("Scheduled maintenance lease was lost before renewal")
	}
	return err
}

// Release gives the lease back if token holds it.
func (s *ScheduledMaintenanceStore) Release(ctx context.Context, token string) error {
	_, err := s.change(ctx, "Scheduled maintenance release",
		"UPDATE scheduled_maintenance SET claim_token = NULL, claimed_at = NULL WHERE singleton = 1 AND claim_token = ?", token)
	return err
}
