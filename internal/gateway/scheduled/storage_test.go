package scheduled

import (
	"context"
	"errors"
	"testing/synctest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func (s *scenario) before(name string, args ...any) error {
	s.record(name, args...)
	for i, v := range arr(s.raw, "hooks").All() {
		hook := v.(*jsonx.Object)
		if str(hook, "on") != name || s.fired[i] {
			continue
		}
		s.fired[i] = true
		if n := num(hook.Field("advanceMs")); n != 0 {
			s.record("advance", n)
			time.Sleep(time.Duration(n) * time.Millisecond)
			synctest.Wait()
		}
		if hook.Field("overlap") == true {
			s.record("overlap.start")
			err := s.runner.RunScheduledMaintenance(s.ctx, s.location, s.schedule, nil)
			if err != nil {
				return err
			}
			s.record("overlap.end")
		}
		if q, ok := hook.String("sql"); ok {
			if _, err := s.db.Exec(q); err != nil {
				return err
			}
		}
	}
	return s.fault(name)
}

func (s *scenario) fault(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := obj(s.raw, "faults").Field(name)
	if seq, ok := v.(*jsonx.Array); ok {
		i := s.calls[name]
		s.calls[name]++
		if i >= seq.Len() {
			return nil
		}
		v = seq.At(i)
	}
	if msg, ok := v.(string); ok {
		return errors.New(msg)
	}
	return nil
}

func observe[T any](s *scenario, name string, fn func() (T, error), args ...any) (T, error) {
	var zero T
	if err := s.before(name, args...); err != nil {
		return zero, err
	}
	result, err := fn()
	if err == nil {
		var v any = result
		if claim, ok := v.(*repo.ExpirationSweepClaim); ok {
			v = nil
			if claim != nil {
				v = object("domain", claim.Domain, "keyId", claim.KeyID, "revision", claim.Revision)
			}
		}
		s.record(name+" =>", v)
	}
	return result, err
}

func (s *scenario) TryClaim(ctx context.Context, token string, now, stale int64) (bool, error) {
	return observe(s, "scheduledMaintenance.tryClaim", func() (bool, error) { return s.stores.ScheduledMaintenance.TryClaim(ctx, token, now, stale) }, token, now, stale)
}
func (s *scenario) Renew(ctx context.Context, token string, now int64) error {
	if err := s.before("scheduledMaintenance.renew", token, now); err != nil {
		return err
	}
	return s.stores.ScheduledMaintenance.Renew(ctx, token, now)
}
func (s *scenario) Release(ctx context.Context, token string) error {
	if err := s.before("scheduledMaintenance.release", token); err != nil {
		return err
	}
	return s.stores.ScheduledMaintenance.Release(ctx, token)
}
func (s *scenario) BackfillCleanupTracking(ctx context.Context, n float64) error {
	if err := s.before("expirationSweeps.backfillCleanupTracking", n); err != nil {
		return err
	}
	return s.stores.ExpirationSweeps.BackfillCleanupTracking(ctx, n)
}
func (s *scenario) Claim(ctx context.Context, token string, now, stale int64) (*repo.ExpirationSweepClaim, error) {
	return observe(s, "expirationSweeps.claim", func() (*repo.ExpirationSweepClaim, error) {
		return s.stores.ExpirationSweeps.Claim(ctx, token, now, stale)
	}, token, now, stale)
}
func (s *scenario) Complete(ctx context.Context, token string, revision int64, result completion) error {
	value := object("kind", result.Kind)
	if result.Kind == "partial" {
		value.Set("retryAt", result.RetryAt)
	} else {
		value.Set("nextDueAt", result.NextDueAt)
	}
	if err := s.before("expirationSweeps.complete", token, revision, value); err != nil {
		return err
	}
	return s.stores.ExpirationSweeps.Complete(ctx, token, revision, result)
}
func (s *scenario) ClaimCollectible(ctx context.Context, token string, now, stale, limit int64) ([]string, error) {
	return observe(s, "spilledFiles.claimCollectible", func() ([]string, error) { return s.stores.SpilledFiles.ClaimCollectible(ctx, token, now, stale, limit) }, token, now, stale, limit)
}
func (s *scenario) Acknowledge(ctx context.Context, token string) (int64, error) {
	return observe(s, "spilledFiles.acknowledge", func() (int64, error) { return s.stores.SpilledFiles.Acknowledge(ctx, token) }, token)
}
func (s *scenario) deleteFiles(_ context.Context, keys []string) error {
	if err := s.before("files.deleteKeys", keys); err != nil {
		return err
	}
	for _, key := range keys {
		s.files.Delete(key)
	}
	return nil
}
func (s *scenario) deleteState(ctx context.Context, now, limit int64) (int64, error) {
	return observe(s, "upstreamResponsesState.deleteExpiredBatch", func() (int64, error) { return s.stores.UpstreamResponsesState.DeleteExpiredBatch(ctx, now, limit) }, now, limit)
}

type tracedDumps struct {
	dump.DumpStore
	scenario *scenario
}

func (d tracedDumps) DeleteExpiredBatch(ctx context.Context, id string, now int64, limit int) (int, error) {
	return observe(d.scenario, "dumpStore.deleteExpiredBatch", func() (int, error) { return d.DumpStore.DeleteExpiredBatch(ctx, id, now, limit) }, id, now, limit)
}

type tracedResponses struct {
	responseStore
	name     string
	scenario *scenario
}

func (r tracedResponses) DeleteExpiredBatch(ctx context.Context, id string, now, limit int64) (int64, error) {
	return observe(r.scenario, r.name+".deleteExpiredBatch", func() (int64, error) { return r.responseStore.DeleteExpiredBatch(ctx, id, now, limit) }, id, now, limit)
}
