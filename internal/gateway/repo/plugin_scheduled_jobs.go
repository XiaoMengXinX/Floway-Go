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
func (s *PluginScheduledJobsStore) TryClaimForCurrentArchive(ctx context.Context, p *Plugin, job, token string, now, until, interval int64) (bool, error) {
	if p == nil || p.storageGeneration == "" || !p.Enabled {
		return false, nil
	}
	n, e := executeCount(ctx, s.db, statement(`INSERT INTO plugin_scheduled_jobs(plugin_id,job_id,locked_until,lock_token)
 SELECT ?,?,?,? WHERE EXISTS(SELECT 1 FROM plugins JOIN plugin_storage_scopes ON plugin_id=plugins.id
 WHERE plugins.id=? AND sha256=? AND generation=? AND enabled=1 AND archive_incompatible=0 AND manifest_json=?
 AND CASE WHEN json_valid(manifest_json) THEN json_extract(manifest_json,'$.schemaVersion')=2 AND EXISTS(
 SELECT 1 FROM json_each(manifest_json,'$.contributions.scheduledJobs') WHERE json_extract(value,'$.id')=? AND json_extract(value,'$.intervalMs')=?) ELSE 0 END)`+claimJobConflict, p.ID, job, until, token, p.ID, p.SHA256, p.storageGeneration, p.ManifestJSON, job, interval, now-interval, now))
	return n == 1, e
}
func (s *PluginScheduledJobsStore) MarkFinished(ctx context.Context, id, job, token string, finished int64, lastError *string) error {
	_, e := execute(ctx, s.db, statement("UPDATE plugin_scheduled_jobs SET last_run_at=?,locked_until=NULL,lock_token=NULL,last_error=? WHERE plugin_id=? AND job_id=? AND lock_token=?", finished, lastError, id, job, token))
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
	_, e := execute(ctx, s.db, statement(deleteStalePluginJobsSQL, id, jsonArray(ids)))
	return e
}
func (s *PluginScheduledJobsStore) DeleteAllForPlugin(ctx context.Context, id string) error {
	_, e := execute(ctx, s.db, statement("DELETE FROM plugin_scheduled_jobs WHERE plugin_id=?", id))
	return e
}
