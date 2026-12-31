// Package scheduled runs periodic gateway maintenance.
package scheduled

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

const (
	maintenanceClaimTimeoutMS    = 300000
	maintenanceHeartbeatInterval = time.Minute
)

type maintenanceLease interface {
	TryClaim(context.Context, string, int64, int64) (bool, error)
	Renew(context.Context, string, int64) error
	Release(context.Context, string) error
}

type Runner struct {
	jobs             *pluginJobs
	db               *repo.Repo
	lease            maintenanceLease
	queue            expirationQueue
	items, snapshots responseStore
	dumps            func() (dump.DumpStore, error)
	spilled          spilledStore
	deleteFiles      func(context.Context, []string) error
	deleteState      func(context.Context, int64, int64) (int64, error)
	sweepImages      func(context.Context, time.Time) error
	list             func(context.Context) ([]*repo.StoredUpstream, error)
	refresh          *catalog.Refresher
	now              func() time.Time
	uuid             func() string

	log func(...any)
}

func New(r *repo.Repo) *Runner {
	return &Runner{
		db: r, lease: r.ScheduledMaintenance, queue: r.ExpirationSweeps,
		items: r.OpenAIResponsesItems, snapshots: r.OpenAIResponsesSnapshots,
		dumps: dump.GetDumpStore, spilled: r.SpilledFiles,
		deleteState: r.UpstreamResponsesState.DeleteExpiredBatch,
		deleteFiles: func(ctx context.Context, keys []string) error { return platform.GetFileStore().DeleteKeys(ctx, keys) },
		sweepImages: func(ctx context.Context, at time.Time) error {
			return platform.GetImageCacheStore().SweepExpired(ctx, at)
		},
		list: r.Upstreams.List, refresh: catalog.NewRefresher(r),
		now: time.Now, uuid: uuid.NewString,
		log: func(args ...any) {
			for i, arg := range args {
				if err, ok := arg.(error); ok {
					args[i] = errorText(err)
				}
			}
			fmt.Fprintln(os.Stderr, args...)
		},
	}
}

func errorText(err error) string {
	name := "Error"
	if named, ok := err.(interface{ ErrorName() string }); ok {
		name = named.ErrorName()
	}
	message := name
	if err.Error() != "" {
		message += ": " + err.Error()
	}
	if aggregate, ok := err.(*catalog.AggregateError); ok {
		for _, item := range aggregate.Errors {
			message += "\n  " + errorText(item)
		}
	} else if cause := errors.Unwrap(err); cause != nil {
		message += " (caused by " + errorText(cause) + ")"
	}
	return message
}

func every(d time.Duration, enqueue func() *renewal) func() {
	timer := time.NewTicker(d)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		defer timer.Stop()
		for {
			select {
			case <-timer.C:
				enqueue()
			case <-stop:
				return
			}
		}
	}()
	return func() { close(stop); <-done }
}

type renewal struct {
	done chan struct{}
	err  error
}

type heartbeat struct {
	mu        sync.Mutex
	tail      *renewal
	renew     func() error
	stopTimer func()
}

func (r *Runner) startMaintenanceHeartbeat(ctx context.Context, token string) *heartbeat {
	h := &heartbeat{renew: func() error { return r.lease.Renew(ctx, token, r.now().UnixMilli()) }}
	h.stopTimer = every(maintenanceHeartbeatInterval, h.enqueue)
	return h
}

// Each renewal waits on its predecessor. The timer can queue another while I/O is pending.
func (h *heartbeat) enqueue() *renewal {
	h.mu.Lock()
	defer h.mu.Unlock()
	prev := h.tail
	current := &renewal{done: make(chan struct{})}
	h.tail = current
	go func() {
		defer close(current.done)
		if prev != nil {
			<-prev.done
			if prev.err != nil {
				current.err = prev.err
				return
			}
		}
		current.err = h.renew()
	}()
	return current
}

func (h *heartbeat) assertOwned() error {
	current := h.enqueue()
	<-current.done
	return current.err
}

func (h *heartbeat) stop() error {
	h.stopTimer()
	if h.tail == nil {
		return nil
	}
	<-h.tail.done
	return h.tail.err
}

func (r *Runner) runSweep(name string, work func() error) bool {
	if err := work(); err != nil {
		r.log("[scheduled] "+name+" failed", err)
		return false
	}
	return true
}

func (r *Runner) storage(ctx context.Context, now int64) error {
	token := r.uuid()
	claimed, err := r.lease.TryClaim(ctx, token, now, now-maintenanceClaimTimeoutMS)
	if err != nil || !claimed {
		return err
	}
	beat := r.startMaintenanceHeartbeat(ctx, token)
	at := time.UnixMilli(now).UTC().Format("2006-01-02T15:04:05.000Z")
	phases := []struct {
		name string
		run  func() error
	}{
		{"expirations.sweep", func() error { return r.SweepExpirations(ctx, now) }},
		{"upstreamResponsesState.sweep", func() error { _, err := r.SweepUpstreamResponsesState(ctx, now); return err }},
		{"spilledFiles.collect", func() error { return r.CollectSpilledFiles(ctx, now) }},
		{"imageCacheStore.sweepExpired", func() error { return r.sweepImages(ctx, time.UnixMilli(now)) }},
		{"sessions.sweep", func() error { _, err := r.db.Sessions.DeleteExpired(ctx, at); return err }},
		{"passkeyChallenges.sweep", func() error { _, err := r.db.PasskeyChallenges.DeleteExpired(ctx, at); return err }},
	}
	for _, phase := range phases {
		r.runSweep(phase.name, phase.run)
		if err = beat.assertOwned(); err != nil {
			break
		}
	}
	if err == nil {
		r.runSweep("pluginStorage.sweepExpired", func() error { return r.SweepPluginStorage(ctx, now) })
	}
	// Stop reports the same first failure as assertOwned.
	renewal := beat.stop()
	release := r.lease.Release(context.WithoutCancel(ctx), token)
	if renewal == nil {
		return release
	}
	if release == nil || renewal == release {
		return renewal
	}
	return &catalog.AggregateError{Message: "Scheduled maintenance failed", Errors: []error{renewal, release}}
}

// RunScheduledMaintenance waits for all branches on success. A lease error
// returns immediately while independent upstream work continues.
func (r *Runner) RunScheduledMaintenance(ctx context.Context, location *string, schedule platform.BackgroundScheduler, with catalog.WithUpstreamKind) error {
	now := r.now().UnixMilli()
	var wg sync.WaitGroup
	wg.Go(func() {
		r.runSweep("upstreams.tasks", func() error { return r.RunUpstreamScheduledTasks(ctx, location, with) })
	})
	wg.Go(func() {
		r.runSweep("models.refresh", func() error { return r.ScheduleModelsCacheRefreshes(ctx, location, schedule, with) })
	})
	if r.jobs != nil {
		wg.Go(func() {
			r.runSweep("plugins.jobs", func() error { return r.RunPluginScheduledJobs(ctx, location) })
		})
	}
	if err := r.storage(ctx, now); err != nil {
		return err
	}
	wg.Wait()
	return nil
}
