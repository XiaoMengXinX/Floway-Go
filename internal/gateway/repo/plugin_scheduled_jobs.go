package repo

import "context"

type StoredPluginScheduledJob struct {
	PluginID, JobID        string
	LastRunAt, LockedUntil *int64
	LastError              *string
}

type PluginScheduledJobsStore struct{ *database }

const deleteStalePluginJobsSQL = "DELETE FROM plugin_scheduled_jobs WHERE plugin_id=? AND job_id NOT IN (SELECT CAST(value AS TEXT) FROM json_each(?))"
const claimJobConflict = ` ON CONFLICT(plugin_id,job_id) DO UPDATE SET locked_until=excluded.locked_until,lock_token=excluded.lock_token
 WHERE (plugin_scheduled_jobs.last_run_at IS NULL OR plugin_scheduled_jobs.last_run_at<=?)
 AND (plugin_scheduled_jobs.locked_until IS NULL OR plugin_scheduled_jobs.locked_until<=?)`

func (s *PluginScheduledJobsStore) TryClaim(ctx context.Context, id, job, token string, now, until, interval int64) (bool, error) {
	n, e := executeCount(ctx, s.db, statement("INSERT INTO plugin_scheduled_jobs(plugin_id,job_id,locked_until,lock_token) VALUES(?,?,?,?)"+claimJobConflict, id, job, until, token, now-interval, now))
	return n == 1, e
}

func (s *PluginScheduledJobsStore) MarkFinished(ctx context.Context, id, job, token string, finished int64, lastError *string) error {
	_, e := s.exec(ctx, "UPDATE plugin_scheduled_jobs SET last_run_at=?,locked_until=NULL,lock_token=NULL,last_error=? WHERE plugin_id=? AND job_id=? AND lock_token=?", finished, lastError, id, job, token)
	return e
}

func (s *PluginScheduledJobsStore) ListAll(ctx context.Context) ([]*StoredPluginScheduledJob, error) {
	return queryAll(ctx, s.database, func(scan scanFunc) (*StoredPluginScheduledJob, error) {
		var j StoredPluginScheduledJob
		e := scan(&j.PluginID, &j.JobID, &j.LastRunAt, &j.LockedUntil, &j.LastError)
		return &j, e
	}, "SELECT plugin_id,job_id,last_run_at,locked_until,last_error FROM plugin_scheduled_jobs ORDER BY plugin_id,job_id")
}

func (s *PluginScheduledJobsStore) DeleteStaleJobs(ctx context.Context, id string, ids []string) error {
	_, e := s.exec(ctx, deleteStalePluginJobsSQL, id, jsonArray(ids))
	return e
}

func (s *PluginScheduledJobsStore) DeleteAllForPlugin(ctx context.Context, id string) error {
	_, e := s.exec(ctx, "DELETE FROM plugin_scheduled_jobs WHERE plugin_id=?", id)
	return e
}
