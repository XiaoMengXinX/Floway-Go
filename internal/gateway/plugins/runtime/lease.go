package runtime

import (
	"context"
	"math"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

var emptyPluginIDSet = []string{}

func (m *PluginManager) AcquireActiveLease(ids []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, id := range ids {
		m.leases[id]++
		if sha, ok := m.active.String(id); ok {
			m.touchActiveServerPlugin(id, sha)
		}
	}
}

func (m *PluginManager) ReleaseActiveLease(ids []string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	zero := false
	for _, id := range ids {
		m.leases[id]--
		if m.leases[id] <= 0 {
			delete(m.leases, id)
			zero = true
		}
	}
	return zero
}

func (m *PluginManager) nextEviction(protected []string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if float64(m.active.Len()) <= m.limit {
		return "", false
	}
	for id := range m.active.All() {
		if m.leases[id] == 0 && !slices.Contains(protected, id) {
			return id, true
		}
	}
	return "", false
}

func (m *PluginManager) evictUnleasedServerPluginsIfNeeded(protected []string) (driverSet, error) {
	if math.IsInf(m.limit, 0) || math.IsNaN(m.limit) {
		return nil, nil
	}
	var dirty driverSet
	for {
		id, ok := m.nextEviction(protected)
		if !ok {
			return dirty, nil
		}
		if err := m.deactivatePluginAcrossDrivers(id, &dirty); err != nil {
			return nil, err
		}
		m.mu.Lock()
		if cached := obj(m.reports, id); cached.Field("enabled") == true && cached.Field("serverStatus") == "active" {
			meta := reportMetadata(cached)
			m.reports.Set(id, toStandbyReport(meta, cached, nil))
		}
		m.mu.Unlock()
	}
}

func (m *PluginManager) evictAndCommit(protected []string) error {
	dirty, err := m.evictUnleasedServerPluginsIfNeeded(protected)
	if err != nil {
		return err
	}
	return commitDrivers(dirty)
}

func (m *PluginManager) prepareLease(ctx context.Context, requirements Requirements, resolve func() (Repository, FileStore)) ([]string, error) {
	defer m.enqueueSync()()
	ctx = context.WithoutCancel(ctx)
	db, files := resolve()
	records, err := db.Plugins.List(ctx)
	if err != nil {
		return nil, err
	}
	dirty, err := m.reconcileRuntimeAgainstRecords(records)
	if err != nil {
		return nil, err
	}
	var entries []ManifestEntry
	byID := map[string]*repo.Plugin{}
	for _, r := range records {
		if !r.Enabled {
			continue
		}
		manifest, _, err := m.storedManifest(r)
		if err != nil {
			return nil, err
		}
		if manifest.Has("server") {
			entries = append(entries, ManifestEntry{r.ID, manifest})
			byID[r.ID] = r
		}
	}
	gates := pendingGates{}
	matched := jsonx.NewInsertionOrderedObject()
	for _, d := range m.drivers {
		ids, err := d.ResolveMatchingPluginIDs(ctx, entries, db, requirements)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			matched.Set(id, true)
		}
	}
	for id := range matched.All() {
		r := byID[id]
		if r == nil {
			continue
		}
		m.mu.Lock()
		active := m.active.Field(id) == r.SHA256
		if active {
			m.touchActiveServerPlugin(id, r.SHA256)
		}
		m.mu.Unlock()
		if active {
			continue
		}
		result, err := m.activateStoredRecord(ctx, r, jsonx.NewArray(), db, files, true, false)
		if err != nil {
			return nil, err
		}
		dirty.add(result.dirty...)
		gates[id] = result.gate
		m.cacheReport(id, result.report)
	}
	var ids []string
	m.mu.Lock()
	for id := range matched.All() {
		if m.active.Has(id) {
			ids = append(ids, id)
		}
	}
	m.mu.Unlock()
	evicted, err := m.evictUnleasedServerPluginsIfNeeded(ids)
	if err != nil {
		return nil, err
	}
	dirty.add(evicted...)
	if err = commitDrivers(dirty); err != nil {
		return nil, err
	}
	gates.open(m)
	m.AcquireActiveLease(ids)
	return ids, nil
}

func (m *PluginManager) LazyActivation() bool { return m.lazy }

func (m *PluginManager) WithPluginLease(ctx context.Context, requirements Requirements, resolve func() (Repository, FileStore), fn func() (any, error)) (value any, err error) {
	if !m.lazy {
		return fn()
	}
	ids, err := m.prepareLease(ctx, requirements, resolve)
	if err != nil {
		return nil, err
	}
	defer func() {
		if !m.ReleaseActiveLease(ids) {
			return
		}
		m.mu.Lock()
		over := float64(m.active.Len()) > m.limit
		m.mu.Unlock()
		if !over {
			return
		}
		defer m.enqueueSync()()
		if failure := m.evictAndCommit(emptyPluginIDSet); failure != nil {
			value, err = nil, failure
		}
	}()
	return fn()
}
