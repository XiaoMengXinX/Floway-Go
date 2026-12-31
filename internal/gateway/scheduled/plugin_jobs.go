package scheduled

import (
	"context"
	"fmt"
	"time"

	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

const jobLockMS = 300000

type JobDriver interface {
	RunJob(context.Context, string, string, *string, plugins.Repository, plugins.FileStore) error
}

type pluginJobs struct {
	manager *plugins.PluginManager
	driver  JobDriver
	files   plugins.FileStore
}

func (r *Runner) SetPluginJobs(manager *plugins.PluginManager, driver JobDriver, files plugins.FileStore) {
	r.jobs = &pluginJobs{manager, driver, files}
}

type jobCandidate struct {
	id, sha string
	jobs    *jsonx.Array
}

func (r *Runner) RunPluginScheduledJobs(ctx context.Context, location *string) error {
	records, err := r.db.Plugins.List(ctx)
	if err != nil {
		return err
	}
	var candidates []jobCandidate
	for _, record := range records {
		if !record.Enabled || record.ArchiveIncompatible {
			continue
		}
		manifest, _, err := plugins.ParseStoredManifest(record.ManifestJSON)
		if err != nil {
			return err
		}
		contributions, _ := manifest.Object("contributions")
		jobs, _ := contributions.Array("scheduledJobs")
		if jobs.Len() > 0 {
			candidates = append(candidates, jobCandidate{record.ID, record.SHA256, jobs})
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	store := r.db.PluginScheduledJobs
	rows, err := store.ListAll(ctx)
	if err != nil {
		return err
	}
	history := make(map[[2]string]*repo.StoredPluginScheduledJob, len(rows))
	for _, row := range rows {
		history[[2]string{row.PluginID, row.JobID}] = row
	}
	ran := false
	for _, plugin := range candidates {
		recheck := ran
		for _, v := range plugin.jobs.All() {
			declaration := v.(*jsonx.Object)
			id, _ := declaration.String("id")
			interval, _ := jsonx.ReadSafeInteger(declaration.Field("intervalMs"))
			now := r.now().UnixMilli()
			prev := history[[2]string{plugin.id, id}]
			if prev != nil && (prev.LastRunAt != nil && *prev.LastRunAt > now-interval || prev.LockedUntil != nil && *prev.LockedUntil > now) {
				continue
			}
			if recheck {
				current, err := r.db.Plugins.GetByID(ctx, plugin.id)
				if err != nil {
					return err
				}
				if current == nil || !current.Enabled || current.ArchiveIncompatible || current.SHA256 != plugin.sha {
					break
				}
				recheck = false
			}
			token := r.uuid()
			claimAt := r.now().UnixMilli()
			claimed, err := store.TryClaim(ctx, plugin.id, id, token, claimAt, claimAt+jobLockMS, interval)
			if err != nil {
				return err
			}
			if !claimed {
				continue
			}
			ran, recheck = true, true
			var lastError *string
			if err := r.executeJob(ctx, plugin.id, id, location); err != nil {
				r.log(fmt.Sprintf(`[scheduled] plugin job "%s" (%s) failed`, id, plugin.id), err)
				message := err.Error()
				if named, ok := err.(interface{ ErrorName() string }); ok && message == "" {
					message = named.ErrorName()
				}
				lastError = &message
			}
			if err = store.MarkFinished(ctx, plugin.id, id, token, r.now().UnixMilli(), lastError); err != nil {
				return err
			}
		}
	}
	return nil
}

// A completed job may retain its signal. Only the lock timeout can abort it.
func jobSignal(ctx context.Context, id string) (context.Context, func() error) {
	signal, abort := context.WithCancelCause(ctx)
	return signal, func() error {
		err := fmt.Errorf(`Scheduled job "%s" exceeded lock timeout of %dms`, id, jobLockMS)
		abort(err)
		return err
	}
}

func (r *Runner) executeJob(ctx context.Context, plugin, id string, location *string) error {
	ctx = context.WithoutCancel(ctx)
	signal, expire := jobSignal(ctx, id)
	timer := time.NewTimer(jobLockMS * time.Millisecond)
	defer timer.Stop()
	done := make(chan error)
	go func() {
		db := plugins.FromRepo(r.db)
		_, err := r.jobs.manager.WithPluginLease(ctx, plugins.Requirements{"scheduledJobs": {id}}, func() (plugins.Repository, plugins.FileStore) {
			return db, r.jobs.files
		}, func() (any, error) {
			return nil, r.jobs.driver.RunJob(signal, plugin, id, location, db, r.jobs.files)
		})
		select {
		case done <- err:
		case <-signal.Done():
			if err != nil && err != context.Cause(signal) {
				r.log(fmt.Sprintf(`[scheduled] plugin job "%s" (%s) rejected after lock timeout`, id, plugin), err)
			}
		}
	}()
	select {
	case err := <-done:
		return err
	case <-timer.C:
		return expire()
	}
}
