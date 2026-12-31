package runtime

import (
	"context"
	"fmt"
	"math"
	"os"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type PluginOperationError struct {
	Code               string
	InUse, Diagnostics *jsonx.Array
	Name               string
	Message            string
}

func NewPluginOperationError(code, message string, inUse, ds *jsonx.Array) *PluginOperationError {
	return &PluginOperationError{code, inUse, ds, "PluginOperationError", message}
}

func (e *PluginOperationError) Error() string     { return e.Message }
func (e *PluginOperationError) ErrorName() string { return e.Name }

// OwnFields preserves the enumerable fields of the JavaScript error.
func (e *PluginOperationError) OwnFields() *jsonx.Object {
	fields := jsonx.NewObject(jsonx.M("code", e.Code))
	fields.Define("inUse", jsonx.Undefined)
	fields.Define("diagnostics", jsonx.Undefined)
	if e.InUse != nil {
		fields.Set("inUse", e.InUse)
	}
	if e.Diagnostics != nil {
		fields.Set("diagnostics", e.Diagnostics)
	}
	fields.Set("name", e.Name)
	return fields
}

func notFound(id string) error {
	return NewPluginOperationError("not-found", fmt.Sprintf("Plugin \"%s\" not found.", id), nil, nil)
}

type driverInstance struct{ PluginContributionDriver }

func originalDriver(driver PluginContributionDriver) PluginContributionDriver {
	if wrapped, ok := driver.(*driverInstance); ok {
		return wrapped.PluginContributionDriver
	}
	return driver
}

type PluginManager struct {
	drivers    []PluginContributionDriver
	hostImport HostImport
	table      *jsonx.Object
	lazy       bool
	limit      float64
	now        func() time.Time
	logError   func(string, error)
	web        *PluginWebAssetCache

	mu              sync.Mutex
	tail            chan struct{}
	reports, active *jsonx.Object
	leases          map[string]int
	manifests       map[string]parsedManifest
}

func NewPluginManager(drivers []PluginContributionDriver, options PluginManagerOptions) *PluginManager {
	m := &PluginManager{
		drivers: slices.Clone(drivers), hostImport: options.HostImport, table: options.HostCompatTable,
		lazy: options.ActivationMode == "lazy", limit: math.Inf(1), now: options.Now, logError: options.LogError,
		web:     NewPluginWebAssetCache(options.MaxCachedWebAssetPlugins),
		reports: jsonx.NewInsertionOrderedObject(), active: jsonx.NewInsertionOrderedObject(), leases: map[string]int{}, manifests: map[string]parsedManifest{},
	}
	// Pointer drivers already carry identity. Each value registration needs
	// its own identity for the dirty set and the boot rollback map.
	for i, d := range m.drivers {
		if reflect.ValueOf(d).Kind() != reflect.Pointer {
			m.drivers[i] = &driverInstance{d}
		}
	}
	if m.table == nil {
		m.table = shared.HostCompatTable
	}
	if m.now == nil {
		m.now = time.Now
	}
	if m.logError == nil {
		m.logError = func(msg string, err error) { fmt.Fprintln(os.Stderr, msg, err) }
	}
	if options.MaxActiveServerPlugins != nil {
		m.limit = *options.MaxActiveServerPlugins
	}
	return m
}

func (m *PluginManager) timestamp() string { return m.now().UTC().Format("2006-01-02T15:04:05.000Z") }

// Each caller waits only for its predecessor. A failed operation releases its
// successor in exactly the same way as a successful one.
func (m *PluginManager) enqueueSync() func() {
	m.mu.Lock()
	prev := m.tail
	done := make(chan struct{})
	m.tail = done
	m.mu.Unlock()
	if prev != nil {
		<-prev
	}
	return func() { close(done) }
}

func (m *PluginManager) cacheReport(id string, report *jsonx.Object) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if report == nil {
		m.reports.Delete(id)
		delete(m.manifests, id)
	} else {
		m.reports.Set(id, report)
	}
}

func (m *PluginManager) cachedReport(r *repo.Plugin) *jsonx.Object {
	m.mu.Lock()
	defer m.mu.Unlock()
	cached := obj(m.reports, r.ID)
	if cached.Field("sha256") == r.SHA256 && cached.Field("enabled") == r.Enabled {
		return cached
	}
	return nil
}

func (m *PluginManager) touchActiveServerPlugin(id, sha string) {
	m.active.Delete(id)
	m.active.Set(id, sha)
}

func (m *PluginManager) removeActive(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.active.Delete(id)
}

func (m *PluginManager) GetActiveServerPluginIDsForTesting() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.active.Keys()
}

type driverSet []PluginContributionDriver

func (s *driverSet) add(drivers ...PluginContributionDriver) {
	for _, d := range drivers {
		if !slices.Contains(*s, d) {
			*s = append(*s, d)
		}
	}
}

func (m *PluginManager) deactivatePluginAcrossDrivers(id string, dirty *driverSet) error {
	m.removeActive(id)
	for _, d := range m.drivers {
		changed, err := d.Deactivate(id)
		if err != nil {
			return err
		}
		if changed {
			dirty.add(d)
		}
	}
	return nil
}

func commitDrivers(dirty driverSet) error {
	for _, d := range dirty {
		if err := d.CommitChanges(); err != nil {
			return err
		}
	}
	return nil
}

func (m *PluginManager) deactivateAndCommit(id string) error {
	var dirty driverSet
	if err := m.deactivatePluginAcrossDrivers(id, &dirty); err != nil {
		return err
	}
	return commitDrivers(dirty)
}

func (m *PluginManager) ResetForTesting() error {
	m.mu.Lock()
	ids := m.reports.Keys()
	for id := range m.active.All() {
		if !m.reports.Has(id) {
			ids = append(ids, id)
		}
	}
	m.reports = jsonx.NewInsertionOrderedObject()
	m.active = jsonx.NewInsertionOrderedObject()
	clear(m.leases)
	clear(m.manifests)
	m.web.Clear()
	m.mu.Unlock()
	var dirty driverSet
	for _, id := range ids {
		if err := m.deactivatePluginAcrossDrivers(id, &dirty); err != nil {
			return err
		}
	}
	return commitDrivers(dirty)
}

func (m *PluginManager) reconcileReportsAgainstRecords(records []*repo.Plugin) map[string]*repo.Plugin {
	byID := make(map[string]*repo.Plugin, len(records))
	for _, r := range records {
		byID[r.ID] = r
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, entry := range m.manifests {
		if r := byID[id]; r == nil || r.SHA256 != entry.sha {
			delete(m.manifests, id)
		}
	}
	for _, id := range m.reports.Keys() {
		r, report := byID[id], obj(m.reports, id)
		if r == nil || report.Field("sha256") != r.SHA256 || report.Field("enabled") != r.Enabled {
			m.reports.Delete(id)
		}
	}
	return byID
}

func (m *PluginManager) reconcileRuntimeAgainstRecords(records []*repo.Plugin) (driverSet, error) {
	byID := m.reconcileReportsAgainstRecords(records)
	m.mu.Lock()
	var stale []string
	for id, sha := range m.active.All() {
		r := byID[id]
		if r == nil || !r.Enabled || r.SHA256 != sha {
			stale = append(stale, id)
		}
	}
	m.mu.Unlock()
	var dirty driverSet
	for _, id := range stale {
		if err := m.deactivatePluginAcrossDrivers(id, &dirty); err != nil {
			return nil, err
		}
		m.web.EvictPlugin(id)
	}
	return dirty, nil
}

func (m *PluginManager) inspectUsageBatch(ctx context.Context, entries []ManifestEntry, db Repository) (map[string]*jsonx.Array, error) {
	out := make(map[string]*jsonx.Array, len(entries))
	for _, e := range entries {
		out[e.ID] = jsonx.NewArray()
	}
	if len(entries) == 0 || len(m.drivers) == 0 {
		return out, nil
	}
	type result struct {
		index int
		refs  map[string]*jsonx.Array
		err   error
	}
	ch := make(chan result, len(m.drivers))
	for i, d := range m.drivers {
		// Start each worker in registration order without waiting for its result.
		started := make(chan struct{})
		go func() {
			close(started)
			refs, err := d.InspectUsage(ctx, entries, db)
			ch <- result{i, refs, err}
		}()
		<-started
	}
	ordered := make([]map[string]*jsonx.Array, len(m.drivers))
	// Promise.all observes already rejected inputs in argument order.
	// Once attached, the first rejection wins even if earlier calls are pending.
	ready := len(ch)
	for i := range m.drivers {
		x := <-ch
		if x.err != nil {
			for j := i + 1; j < ready; j++ {
				if other := <-ch; other.err != nil && other.index < x.index {
					x = other
				}
			}
			return nil, x.err
		}
		ordered[x.index] = x.refs
	}
	for _, refs := range ordered {
		for id, items := range refs {
			if items.Len() == 0 {
				continue
			}
			usage := out[id]
			if usage == nil {
				return nil, jsonx.TypeErrorf("Cannot read properties of undefined (reading 'push')")
			}
			usage.Append(items.Items()...)
		}
	}
	return out, nil
}

func (m *PluginManager) inspectUsageSingle(ctx context.Context, manifest *jsonx.Object, db Repository) (*jsonx.Array, error) {
	if manifest == nil {
		return jsonx.NewArray(), nil
	}
	id := str(manifest, "id")
	usage, err := m.inspectUsageBatch(ctx, []ManifestEntry{{id, manifest}}, db)
	return usage[id], err
}

func (m *PluginManager) assertUpdateAllowed(ctx context.Context, existing *repo.Plugin, next *jsonx.Object, db Repository) (*jsonx.Array, error) {
	old, _, err := m.storedManifest(existing)
	if err != nil || old == nil {
		return nil, err
	}
	usage, err := m.inspectUsageSingle(ctx, old, db)
	if err != nil {
		return nil, err
	}
	if next == nil {
		if usage.Len() != 0 {
			return nil, NewPluginOperationError("conflict", fmt.Sprintf("Plugin \"%s\" cannot be replaced with an unsupported manifest schema while in use by %d resource(s).", existing.ID, usage.Len()), usage, nil)
		}
		return usage, nil
	}
	for _, d := range m.drivers {
		result, err := d.ValidateUpdate(next, usage)
		if err != nil {
			return nil, err
		}
		if !result.OK {
			return nil, NewPluginOperationError("conflict", result.Error, result.InUse, nil)
		}
	}
	return usage, nil
}

func (m *PluginManager) resolveUsageForCandidate(ctx context.Context, existing *repo.Plugin, next *jsonx.Object, db Repository) (*jsonx.Array, error) {
	if existing != nil {
		usage, err := m.assertUpdateAllowed(ctx, existing, next, db)
		if err != nil || usage != nil {
			return usage, err
		}
	}
	return m.inspectUsageSingle(ctx, next, db)
}
