package scheduled

import (
	"context"
	"errors"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dial"
	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func (r *Runner) RunUpstreamScheduledTasks(ctx context.Context, location *string, with catalog.WithUpstreamKind) error {
	rows, err := r.list(ctx)
	if err != nil {
		return err
	}
	task := core.ScheduledTask{Repo: r.refresh.Runtime, Fetcher: func(ctx context.Context, fresh *shared.UpstreamRecord) (httpx.Fetcher, error) {
		resolve, err := dial.NewPerRequestFetcher(ctx, location, []*shared.UpstreamSnapshot{shared.ToUpstreamSnapshot(fresh, 0)}, r.refresh.Dial)
		if err != nil {
			return nil, err
		}
		return resolve(fresh.ID)
	}}
	var groups [][]*repo.StoredUpstream
	index := map[string]int{}
	for _, u := range rows {
		if !u.Enabled || u.UsageRefreshIntervalMinutes == 0 {
			continue
		}
		group := ""
		if with != nil {
			group = u.Kind
		}
		pos, ok := index[group]
		if !ok {
			pos = len(groups)
			index[group] = pos
			groups = append(groups, nil)
		}
		groups[pos] = append(groups[pos], u)
	}
	var failures []error
	var mu sync.Mutex
	for _, group := range groups {
		run := func(ctx context.Context) error {
			var wg sync.WaitGroup
			for _, u := range group {
				reg, ok := core.Registry.Find(u.Kind)
				if !ok || reg.RunScheduledTask == nil {
					continue
				}
				wg.Go(func() {
					if err := reg.RunScheduledTask(ctx, &u.UpstreamRecord, task); err != nil {
						mu.Lock()
						failures = append(failures, jsonx.WithCause(errors.New("Scheduled upstream task failed for "+u.ID), err))
						mu.Unlock()
					}
				})
			}
			wg.Wait()
			return nil
		}
		if with == nil {
			run(ctx)
		} else if err := with(ctx, group[0].Kind, run); err != nil {
			return err
		}
	}
	if len(failures) != 0 {
		return &catalog.AggregateError{Message: "Upstream scheduled tasks failed", Errors: failures}
	}
	return nil
}

func (r *Runner) ScheduleModelsCacheRefreshes(ctx context.Context, location *string, schedule platform.BackgroundScheduler, with catalog.WithUpstreamKind) error {
	submit := func(work func(context.Context) error) {
		schedule(func() {
			if err := work(context.WithoutCancel(ctx)); err != nil {
				r.log("[scheduled-maintenance background]", err)
			}
		})
	}
	refresh := *r.refresh
	if r.jobs != nil && r.jobs.manager.LazyActivation() {
		refresh.WithModelPlugins = func(ctx context.Context, requirements plugins.Requirements, work func(context.Context) error) error {
			_, err := r.jobs.manager.WithPluginLease(ctx, requirements, func() (plugins.Repository, plugins.FileStore) { return plugins.FromRepo(r.db), r.jobs.files }, func() (any, error) { return nil, work(ctx) })
			return err
		}
		if with == nil {
			with = func(ctx context.Context, kind string, work func(context.Context) error) error {
				return refresh.WithModelPlugins(ctx, plugins.Requirements{"upstreams": {kind}}, work)
			}
		}
	}
	if with != nil {
		submit(func(ctx context.Context) error { return refresh.RefreshAllUpstreamModels(ctx, location, with, nil) })
		return nil
	}
	return r.scheduleModels(ctx, location, submit)
}

func (r *Runner) scheduleModels(ctx context.Context, location *string, submit func(func(context.Context) error)) error {
	now := r.now().UnixMilli()
	due, err := r.refresh.ListDueModelsRefresh(ctx, &now, nil)
	if err != nil {
		return err
	}
	for _, item := range due {
		submit(func(ctx context.Context) error {
			_, err := r.refresh.RefreshModels(ctx, catalog.RefreshTarget{UpstreamID: item.ID, Version: item.Version}, location)
			return err
		})
	}
	return nil
}
