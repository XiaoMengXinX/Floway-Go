package runtime

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	_ "modernc.org/sqlite"
)

type fixture struct {
	PluginStore
	db                    *sql.DB
	c                     *testvec.Case
	manager               *PluginManager
	now                   time.Time
	setup, faults, owners *jsonx.Object
	trace, logs           *jsonx.Array
	files                 map[string][]byte
	archives              map[string][]byte
	held                  map[string]hold
}

func (f *fixture) record(values ...any) { f.trace.Append(jsonx.NewArray(values...)) }
func (f *fixture) fault(key string) error {
	value := f.faults.Field(key)
	if list, ok := value.(*jsonx.Array); ok {
		if list.Len() == 0 {
			return nil
		}
		value = list.At(0)
		f.faults.Set(key, jsonx.NewArray(list.Items()[1:]...))
	}
	if msg, ok := value.(string); ok && msg != "" {
		return errors.New(msg)
	}
	return nil
}

func (f *fixture) Get(ctx context.Context, key string) ([]byte, error) {
	f.record("files.get", key)
	return f.files[key], f.fault("files.get")
}

func (f *fixture) Put(ctx context.Context, key string, data []byte) error {
	f.record("files.put", key)
	if err := f.fault("files.put"); err != nil {
		return err
	}
	f.files[key] = data
	return nil
}

func (f *fixture) DeleteKeys(ctx context.Context, keys []string) error {
	f.record("files.deleteKeys", keys)
	if err := f.fault("files.deleteKeys"); err != nil {
		return err
	}
	for _, k := range keys {
		delete(f.files, k)
	}
	return nil
}

func (f *fixture) GetByID(ctx context.Context, id string) (*repo.Plugin, error) {
	if f.faults.Field("staleGetById") == true {
		f.faults.Delete("staleGetById")
		return nil, nil
	}
	return f.PluginStore.GetByID(ctx, id)
}

func (f *fixture) Insert(ctx context.Context, r *repo.Plugin) (bool, error) {
	f.record("plugins.insert", r.ID)
	if err := f.fault("plugins.insert"); err != nil {
		return false, err
	}
	return f.PluginStore.Insert(ctx, r)
}

func (f *fixture) Update(ctx context.Context, r *repo.Plugin) (bool, error) {
	f.record("plugins.update", r.ID)
	if err := f.fault("plugins.update"); err != nil {
		return false, err
	}
	return f.PluginStore.Update(ctx, r)
}

func (f *fixture) UpdateEvaluation(ctx context.Context, id, sha string, e repo.PluginEvaluation) (bool, error) {
	o := jsonx.NewObject(jsonx.M("archiveIncompatible", e.ArchiveIncompatible), jsonx.M("archiveDiagnosticsJson", e.ArchiveDiagnosticsJSON), jsonx.M("serverStatus", e.ServerStatus), jsonx.M("serverDiagnosticsJson", e.ServerDiagnosticsJSON), jsonx.M("serverCompatFingerprint", e.ServerCompatFingerprint))
	f.record("plugins.updateEvaluation", id, sha, o)
	if err := f.fault("plugins.updateEvaluation"); err != nil {
		return false, err
	}
	return f.PluginStore.UpdateEvaluation(ctx, id, sha, e)
}

func (f *fixture) SetEnabled(ctx context.Context, id string, enabled bool, now string) (bool, error) {
	f.record("plugins.setEnabled", id)
	if err := f.fault("plugins.setEnabled"); err != nil {
		return false, err
	}
	return f.PluginStore.SetEnabled(ctx, id, enabled, now)
}

func (f *fixture) DeleteByID(ctx context.Context, id string) (bool, error) {
	f.record("plugins.deleteById", id)
	if err := f.fault("plugins.deleteById"); err != nil {
		return false, err
	}
	return f.PluginStore.DeleteByID(ctx, id)
}

func (f *fixture) LoadServerModule(ctx context.Context, o LoadOptions) (PluginModule, error) {
	f.record("loader.load", o.PluginID, o.SHA256)
	config := obj(f.setup, o.PluginID)
	if msg, ok := config.String("loadThrow"); ok {
		return nil, errors.New(msg)
	}
	return f, nil
}

func (f *fixture) Setup(ctx context.Context, o *jsonx.Object) error {
	id := str(o, "pluginId")
	f.record("setup", o.Keys(), id)
	config := obj(f.setup, id)
	if msg, ok := config.String("throwText"); ok {
		return errors.New(msg)
	}
	register := o.Field("register").(func(string))
	if kinds, ok := config.Array("register"); ok {
		for _, k := range kinds.All() {
			register(k.(string))
		}
	} else {
		register(id)
	}
	for _, key := range []string{"setupThrow", "setupReject"} {
		if msg, ok := config.String(key); ok {
			return errors.New(msg)
		}
	}
	return nil
}

func (f *fixture) EvictServerModule(ctx context.Context, id, sha string) error {
	f.record("loader.evict", id, sha)
	return f.fault("evict")
}

func (f *fixture) Type() string { return "upstreams" }
func declared(m *jsonx.Object) []string {
	var out []string
	for _, v := range arr(obj(m, "contributions"), "upstreams").All() {
		out = append(out, str(v.(*jsonx.Object), "kind"))
	}
	return out
}

func idsOf(entries []ManifestEntry) []string {
	ids := []string{}
	for _, e := range entries {
		ids = append(ids, e.ID)
	}
	return ids
}

func (f *fixture) InspectUsage(ctx context.Context, entries []ManifestEntry, db Repository) (map[string]*jsonx.Array, error) {
	f.record("driver.inspectUsage", idsOf(entries))
	out := map[string]*jsonx.Array{}
	for _, e := range entries {
		refs := jsonx.NewArray()
		kinds := declared(e.Manifest)
		for _, v := range arr(f.c.Raw, "upstreams").All() {
			row := v.(*jsonx.Array)
			k := row.At(1).(string)
			if k != "builtin" && slices.Contains(kinds, k) {
				refs.Append(jsonx.NewObject(jsonx.M("contributionType", "upstream"), jsonx.M("contributionId", k), jsonx.M("resourceId", row.At(0)), jsonx.M("resourceName", row.At(2))))
			}
		}
		out[e.ID] = refs
	}
	return out, nil
}

func (f *fixture) ValidateUpdate(next *jsonx.Object, refs *jsonx.Array) (UpdateValidationResult, error) {
	kinds := declared(next)
	missing := jsonx.NewInsertionOrderedObject()
	used := jsonx.NewArray()
	for _, v := range refs.All() {
		k := str(v.(*jsonx.Object), "contributionId")
		if !slices.Contains(kinds, k) {
			missing.Set(k, true)
			used.Append(v)
		}
	}
	if used.Len() > 0 {
		return UpdateValidationResult{Error: "Update removes upstream kind(s) still in use: " + strings.Join(missing.Keys(), ", "), InUse: used}, nil
	}
	return UpdateValidationResult{OK: true}, nil
}

func (f *fixture) ResolveMatchingPluginIDs(ctx context.Context, entries []ManifestEntry, db Repository, req Requirements) ([]string, error) {
	kinds := req["upstreams"]
	if req == nil {
		for _, v := range arr(f.c.Raw, "upstreams").All() {
			kinds = append(kinds, v.(*jsonx.Array).At(1).(string))
		}
	}
	ids := []string{}
	for _, e := range entries {
		for _, k := range declared(e.Manifest) {
			if slices.Contains(kinds, k) {
				ids = append(ids, e.ID)
				break
			}
		}
	}
	f.record("driver.resolveMatchingPluginIds", idsOf(entries), ids)
	return ids, nil
}

func (f *fixture) removeOwners(id string) bool {
	changed := false
	for _, k := range f.owners.Keys() {
		if f.owners.Field(k) == id {
			f.owners.Delete(k)
			changed = true
		}
	}
	return changed
}

func (f *fixture) Deactivate(id string) (bool, error) {
	changed := f.removeOwners(id)
	f.record("driver.deactivate", id, changed)
	return changed, nil
}

func (f *fixture) CommitChanges() error {
	f.record("driver.commitChanges", f.owners.ShallowCopy())
	return f.fault("commit")
}

type mockSession struct {
	f                    *fixture
	id                   string
	declared, registered []string
}

func (f *fixture) CreateSetupSession(id string, m *jsonx.Object) (ContributionSetupSession, error) {
	return &mockSession{f, id, declared(m), []string{}}, nil
}

func (s *mockSession) AttachContext(ctx *jsonx.Object) error {
	ctx.Set("register", func(k string) { s.registered = append(s.registered, k) })
	return nil
}

func (s *mockSession) Preflight() (SessionResult, error) { return s.evaluate(false), nil }
func (s *mockSession) Activate() (SessionResult, error)  { return s.evaluate(true), nil }
func (s *mockSession) evaluate(apply bool) SessionResult {
	ds := jsonx.NewArray()
	r := SessionResult{HasDeclaredContributions: len(s.declared) > 0, Diagnostics: ds}
	action := "session.preflight"
	if apply {
		action = "session.activate"
		r.OverlayChanged = s.f.removeOwners(s.id)
	}
	s.f.record(action, s.id, s.registered)
	for _, k := range s.registered {
		if !slices.Contains(s.declared, k) {
			ds.Append(diagnostic("server", "SETUP_THROW", "undeclared "+k, k))
			continue
		}
		r.HasActiveContributions = true
		if apply {
			s.f.owners.Set(k, s.id)
			r.OverlayChanged = true
		}
	}
	for _, k := range s.declared {
		if !slices.Contains(s.registered, k) {
			ds.Append(diagnostic("server", "SETUP_THROW", "missing "+k, k))
		}
	}
	r.HasErrors = ds.Len() > 0
	return r
}
