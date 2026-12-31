package catalog

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dial"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/logcapture"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

const (
	ModelCatalogRevision       = 50
	AutomaticRefreshIntervalMS = 600000
	MaxStoredModelErrorLength  = 16384
)

var modelsRefreshBackoffDelaysMS = [...]int64{60000, 300000, 1800000, 7200000}

func IsModelsCacheDue(cache repo.UpstreamModelsCacheState, now int64, requiresNetwork bool) bool {
	return cache.Revision == nil || *cache.Revision != ModelCatalogRevision || cache.FetchedAt == nil || requiresNetwork && now-*cache.FetchedAt >= AutomaticRefreshIntervalMS
}

func StoredModelErrorMessage(message string) string {
	if jsonx.UTF16Len(message) <= MaxStoredModelErrorLength {
		return message
	}
	return jsonx.Slice(message, 0, MaxStoredModelErrorLength-1) + "…"
}

func modelsRefreshRetryAt(last *repo.UpstreamModelsCacheError) int64 {
	return last.At + modelsRefreshBackoffDelaysMS[min(last.FailureCount, int64(len(modelsRefreshBackoffDelaysMS)))-1]
}

func UpstreamRequiresNetworkForModels(u *shared.UpstreamRecord) (bool, error) {
	return core.RequiresNetworkForModels(u)
}

func isRowDueForModelsRefresh(row *repo.EnabledUpstreamModelsCache, now int64) (bool, error) {
	if last := row.ModelsCache.LastError; last != nil && now < modelsRefreshRetryAt(last) {
		return false, nil
	}
	reg, ok := core.Registry.Find(row.Kind)
	if !ok {
		return false, nil
	}
	network, err := reg.ModelsNeedNetwork(&shared.UpstreamRecord{ID: row.ID, Kind: row.Kind, Config: row.Config})
	return err == nil && IsModelsCacheDue(row.ModelsCache, now, network), err
}

type RefreshTarget struct {
	UpstreamID string
	Version    int64
}

type DueRefresh struct {
	ID, Kind string
	Version  int64
}

type RefreshResult struct {
	Kind        string
	Entries     []repo.UpstreamModelEntry
	Publication string
	Version     *int64
}

type WithUpstreamKind func(context.Context, string, func(context.Context) error) error

type Refresher struct {
	WithModelPlugins WithModelPlugins
	Upstreams        interface {
		GetByID(context.Context, string) (*repo.StoredUpstream, error)
		ListEnabledModelsCacheRows(context.Context) ([]*repo.EnabledUpstreamModelsCache, error)
		RecordModelsRefreshFailure(context.Context, repo.UpstreamModelsRefreshFailure) (bool, error)
		PublishModelsRefresh(context.Context, repo.UpstreamModelsRefresh) (*int64, error)
	}
	Models interface {
		ListManualModels(context.Context, string) (repo.ManualModelValues, error)
	}
	Dial    *dial.Stores
	Runtime *core.RuntimeRepo
	Now     func() time.Time
	Log     func(string, error)
}

type stateStore struct{ *repo.UpstreamStore }

func (s stateStore) GetByID(ctx context.Context, id string) (*core.VersionedUpstream, error) {
	u, err := s.UpstreamStore.GetByID(ctx, id)
	if err != nil || u == nil {
		return nil, err
	}
	return &core.VersionedUpstream{UpstreamRecord: u.UpstreamRecord, Version: u.Version}, nil
}

func NewRefresher(r *repo.Repo) *Refresher {
	return &Refresher{
		Upstreams: r.Upstreams, Models: r.UpstreamModels,
		Dial:    &dial.Stores{Proxies: r.Proxies, Backoffs: r.ProxyBackoffs},
		Runtime: &core.RuntimeRepo{Upstreams: stateStore{r.Upstreams}, Metrics: r.UpstreamMetrics},
		Now:     time.Now, Log: func(message string, err error) {
			if !logcapture.Record("warn", message, err) {
				log.Println(message, err)
			}
		},
	}
}

type cacheRow = repo.EnabledUpstreamModelsCache

func groupRowsByKind(rows []*cacheRow) [][]*cacheRow {
	positions := map[string]int{}
	var groups [][]*cacheRow
	for _, row := range rows {
		i, ok := positions[row.Kind]
		if !ok {
			i = len(groups)
			positions[row.Kind] = i
			groups = append(groups, nil)
		}
		groups[i] = append(groups[i], row)
	}
	return groups
}

func (r *Refresher) forDue(ctx context.Context, now *int64, with WithUpstreamKind, run func(context.Context, []*cacheRow)) error {
	var at int64
	if now == nil {
		at = r.Now().UnixMilli()
	} else {
		at = *now
	}
	rows, err := r.Upstreams.ListEnabledModelsCacheRows(ctx)
	if err != nil {
		return err
	}
	visit := func(ctx context.Context, group []*cacheRow) error {
		var due []*cacheRow
		for _, row := range group {
			ready, err := isRowDueForModelsRefresh(row, at)
			if err != nil {
				return err
			}
			if ready {
				due = append(due, row)
			}
		}
		run(ctx, due)
		return nil
	}
	if with == nil {
		return visit(ctx, rows)
	}
	for _, group := range groupRowsByKind(rows) {
		if err := with(ctx, group[0].Kind, func(ctx context.Context) error { return visit(ctx, group) }); err != nil {
			return err
		}
	}
	return nil
}

func (r *Refresher) ListDueModelsRefresh(ctx context.Context, now *int64, with WithUpstreamKind) ([]DueRefresh, error) {
	var due []DueRefresh
	err := r.forDue(ctx, now, with, func(_ context.Context, group []*cacheRow) {
		for _, row := range group {
			due = append(due, DueRefresh{row.ID, row.Kind, row.Version})
		}
	})
	return due, err
}

func errorMessage(value any) (string, error) {
	if err, ok := value.(error); ok {
		return err.Error(), nil
	}
	return common.ToString(value)
}

func ModelsRefreshErrorMessage(value any) (string, error) {
	if masked, ok := value.(*redactedError); ok {
		if underlying, ok := masked.original.(*core.ModelsUnavailableError); ok && (underlying.DisplayResponse != nil || underlying.Cause != nil) {
			value = underlying
		}
	}
	if e, ok := value.(*core.ModelsUnavailableError); ok {
		if response := e.DisplayResponse; response != nil {
			var b strings.Builder
			fmt.Fprintf(&b, "HTTP %d", response.Status)
			if body := jsonx.Trim(response.Body); body != "" {
				b.WriteString(": ")
				b.WriteString(body)
			}
			if len(response.Headers) > 0 {
				b.WriteByte('\n')
			}
			for _, h := range response.Headers {
				fmt.Fprintf(&b, "\n%s: %s", h.Name, h.Reveal())
			}
			return b.String(), nil
		}
		if e.Cause != nil {
			return errorMessage(e.Cause)
		}
	}
	return errorMessage(value)
}

func IsModelsRefreshConfigurationError(err error) bool {
	_, ok := err.(*dial.InvalidProxyConfigurationError)
	return ok
}

type AggregateError struct {
	Message string
	Errors  []error
}

func (e *AggregateError) Error() string     { return e.Message }
func (e *AggregateError) ErrorName() string { return "AggregateError" }
func (e *AggregateError) Unwrap() []error   { return e.Errors }

func tagModelEntries(mode shared.UpstreamCatalogMode, manual []shared.ModelConfig, models []shared.Model) ([]repo.UpstreamModelEntry, error) {
	ids := make(map[string]bool)
	if mode == shared.HybridCatalog {
		for _, m := range manual {
			ids[field(m, "upstreamModelId")] = true
		}
	}
	entries := make([]repo.UpstreamModelEntry, len(models))
	for i, m := range models {
		source := repo.AutoModel
		switch mode {
		case shared.LocalManualCatalog:
			source = repo.ManualModel
		case shared.HybridCatalog:
			if m == nil {
				return nil, jsonx.TypeErrorf("Cannot read properties of null (reading 'upstreamModelId')")
			}
			if ids[field(m, "upstreamModelId")] {
				source = repo.ManualModel
			}
		}
		entries[i] = repo.UpstreamModelEntry{Source: source, Model: m}
	}
	return entries, nil
}

func localOnlyModelsFetcher(_ context.Context, _ string, init httpx.FetchInit) (*httpx.Response, error) {
	if init.Stream != nil {
		init.Stream.Close()
	}
	return nil, errors.New("Unexpected network fetch while refreshing a local-only upstream catalog")
}

func (r *Refresher) discover(ctx context.Context, u *repo.StoredUpstream, registration *core.Registration, manual []shared.ModelConfig, location *string, network, explicit bool) ([]shared.Model, error) {
	fetch := httpx.Fetcher(localOnlyModelsFetcher)
	if network {
		makeFetcher := dial.NewPerRequestFetcher
		if explicit {
			makeFetcher = dial.NewValidatedPerRequestFetcher
		}
		resolver, err := makeFetcher(ctx, location, []*shared.UpstreamSnapshot{shared.ToUpstreamSnapshot(&u.UpstreamRecord, u.Version)}, r.Dial)
		if err != nil {
			return nil, err
		}
		fetch, err = resolver(u.ID)
		if err != nil {
			return nil, err
		}
	}
	return withRedactedCredentialEcho(fetch, func(fetch httpx.Fetcher) ([]shared.Model, error) {
		return registration.GetModels(ctx, &u.UpstreamRecord, core.ModelsRequest{Fetcher: fetch, Repo: r.Runtime, ManualModels: manual})
	})
}

func (r *Refresher) runSavedRefresh(ctx context.Context, target RefreshTarget, location *string, explicit bool) (RefreshResult, error) {
	u, err := r.Upstreams.GetByID(ctx, target.UpstreamID)
	if err != nil {
		return RefreshResult{}, err
	}
	if u == nil || u.Version != target.Version {
		return RefreshResult{Kind: "superseded"}, nil
	}
	registration, err := core.Registry.Get(u.Kind)
	if err != nil {
		if explicit {
			return RefreshResult{}, err
		}
		return RefreshResult{Kind: "not-due"}, nil
	}
	network, err := registration.ModelsNeedNetwork(&u.UpstreamRecord)
	if err != nil {
		return RefreshResult{}, err
	}
	if !explicit {
		now := r.Now().UnixMilli()
		if !IsModelsCacheDue(u.ModelsCache, now, network) {
			return RefreshResult{Kind: "not-due"}, nil
		}
		if last := u.ModelsCache.LastError; last != nil && modelsRefreshRetryAt(last) > now {
			return RefreshResult{Kind: "backoff"}, nil
		}
	}
	manual := []shared.ModelConfig{}
	if registration.CatalogMode != shared.RemoteCatalog {
		values, err := r.Models.ListManualModels(ctx, u.ID)
		if err != nil {
			return RefreshResult{}, err
		}
		manual = values.Configs()
	}
	models, err := r.discover(ctx, u, registration, manual, location, network, explicit)
	if err != nil {
		if explicit && IsModelsRefreshConfigurationError(err) {
			return RefreshResult{}, err
		}
		message, messageErr := ModelsRefreshErrorMessage(err)
		if messageErr != nil {
			return RefreshResult{}, messageErr
		}
		_, recordErr := r.Upstreams.RecordModelsRefreshFailure(ctx, repo.UpstreamModelsRefreshFailure{
			ID: u.ID, Version: u.Version,
			Error: repo.UpstreamModelsRefreshError{
				Message: jsonx.ToWellFormed(StoredModelErrorMessage(message)),
				At:      r.Now().UnixMilli(),
			},
		})
		if recordErr != nil {
			return RefreshResult{}, &AggregateError{message, []error{err, recordErr}}
		}
		return RefreshResult{}, err
	}
	entries, err := tagModelEntries(registration.CatalogMode, manual, models)
	if err != nil {
		return RefreshResult{}, err
	}
	version, err := r.Upstreams.PublishModelsRefresh(ctx, repo.UpstreamModelsRefresh{
		ID: u.ID, Version: u.Version, Revision: ModelCatalogRevision,
		FetchedAt: r.Now().UnixMilli(), Models: entries,
	})
	if err != nil {
		return RefreshResult{}, err
	}
	result := RefreshResult{Kind: "discovered", Entries: entries, Publication: "lost-race", Version: version}
	if version != nil {
		result.Publication = "published"
	}
	return result, nil
}

func (r *Refresher) RefreshModels(ctx context.Context, target RefreshTarget, location *string) (RefreshResult, error) {
	return r.runSavedRefresh(ctx, target, location, false)
}

func (r *Refresher) RefreshModelsExplicit(ctx context.Context, target RefreshTarget, location *string) (RefreshResult, error) {
	return r.runSavedRefresh(ctx, target, location, true)
}

func (r *Refresher) RefreshAllUpstreamModels(ctx context.Context, location *string, with WithUpstreamKind, now *int64) error {
	return r.forDue(ctx, now, with, func(ctx context.Context, due []*cacheRow) {
		var wg sync.WaitGroup
		for _, item := range due {
			wg.Go(func() {
				u := &shared.UpstreamRecord{ID: item.ID, Kind: item.Kind, Config: item.Config}
				err := r.WithModelPlugins.withDependencies(ctx, u, func(ctx context.Context) error {
					_, err := r.RefreshModels(ctx, RefreshTarget{item.ID, item.Version}, location)
					return err
				})
				if err != nil {
					r.Log("[models-refresh] scheduled refresh failed for "+item.ID, err)
				}
			})
		}
		wg.Wait()
	})
}

// ScheduleUpstreamModelsRefresh starts the task immediately. The scheduler
// receives a wait function whose result is nil when a failure was logged.
func (r *Refresher) ScheduleUpstreamModelsRefresh(ctx context.Context, u *repo.StoredUpstream, location *string, schedule func(wait func() *RefreshResult), with WithUpstreamKind) error {
	if !u.Enabled {
		return nil
	}
	reg, ok := core.Registry.Find(u.Kind)
	if !ok {
		return nil
	}
	network, err := reg.ModelsNeedNetwork(&u.UpstreamRecord)
	if err != nil || !network {
		return err
	}
	target := RefreshTarget{u.ID, u.Version}
	done := make(chan struct{})
	var settled *RefreshResult
	go func() {
		defer close(done)
		run := func(ctx context.Context) error {
			result, err := r.RefreshModels(ctx, target, location)
			if err == nil {
				settled = &result
			}
			return err
		}
		err := r.WithModelPlugins.Refresh(ctx, &u.UpstreamRecord, with, run)
		if err != nil {
			settled = nil
			r.Log("[models-refresh] background refresh failed for "+target.UpstreamID, err)
		}
	}()
	schedule(func() *RefreshResult { <-done; return settled })
	return nil
}
