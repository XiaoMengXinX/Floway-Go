package host

import (
	"context"
	"errors"
	"net/http"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func modelsFetcher(req core.ModelsRequest) any {
	if req.Fetcher == nil {
		return jsonx.Undefined
	}
	fetch := fetcher(req.Fetcher).(fetchCallback)
	return fetchCallback(func(ctx context.Context, args []any) (any, error) {
		response, err := fetch(ctx, args)
		if cause := errors.Unwrap(err); cause != nil {
			return object("error", err, "cause", cause), nil
		}
		return response, err
	})
}

func modelsResponse(value any) *core.ModelsResponse {
	o, ok := value.(*jsonx.Object)
	if !ok {
		return nil
	}
	return &core.ModelsResponse{Status: integer(o.Field("status")), Headers: headers(o.Field("headers")), Body: str(o.Field("body"))}
}

func modelList(v any) []shared.Model {
	a, _ := v.(*jsonx.Array)
	out := make([]shared.Model, a.Len())
	for i, item := range a.All() {
		out[i], _ = item.(*jsonx.Object)
	}
	return out
}

func proxyList(entries []shared.ProxyFallbackEntry) *jsonx.Array {
	a := jsonx.NewArray()
	for _, e := range entries {
		a.Append(e.Object())
	}
	return a
}
func record(u *shared.UpstreamRecord) *jsonx.Object {
	if u == nil {
		return nil
	}
	var prefix *jsonx.Object
	if u.ModelPrefix != nil {
		prefix = u.ModelPrefix.Object()
	}
	v := object("id", u.ID, "kind", u.Kind, "name", u.Name, "enabled", u.Enabled,
		"usageRefreshIntervalMinutes", u.UsageRefreshIntervalMinutes, "sortOrder", u.SortOrder, "createdAt", u.CreatedAt, "updatedAt", u.UpdatedAt, "config", u.Config, "state", u.State, "optionOverrides", u.OptionOverrides, "disabledPublicModelIds", u.DisabledPublicModelIDs, "proxyFallbackList", proxyList(u.ProxyFallbackList), "modelPrefix", prefix, "hue", u.Hue)
	v.Assign(u.StoredFields())
	return v
}

func readRecord(o *jsonx.Object) (*shared.UpstreamRecord, error) {
	if o == nil {
		return nil, nil
	}
	prefix, err := shared.NormalizeModelPrefix(o.Field("modelPrefix"))
	if err != nil {
		return nil, err
	}
	u := &shared.UpstreamRecord{ModelPrefix: prefix, Config: o.Field("config"), State: o.Field("state")}
	u.ID, _ = o.String("id")
	u.Kind, _ = o.String("kind")
	u.Name, _ = o.String("name")
	u.CreatedAt, _ = o.String("createdAt")
	u.UpdatedAt, _ = o.String("updatedAt")
	u.Enabled, _ = o.Bool("enabled")
	u.OptionOverrides, _ = o.Object("optionOverrides")
	u.SortOrder, _ = jsonx.ReadFinite(o.Field("sortOrder"))
	u.UsageRefreshIntervalMinutes, _ = jsonx.ReadFinite(o.Field("usageRefreshIntervalMinutes"))
	u.Hue, _ = jsonx.ReadFinite(o.Field("hue"))
	disabled, _ := o.Array("disabledPublicModelIds")
	u.DisabledPublicModelIDs = stringsOf(disabled)
	entries, _ := o.Array("proxyFallbackList")
	u.ProxyFallbackList = readProxies(entries)
	return u, nil
}
func readProxies(entries *jsonx.Array) []shared.ProxyFallbackEntry {
	var out []shared.ProxyFallbackEntry
	for _, item := range entries.All() {
		e, _ := item.(*jsonx.Object)
		id, _ := e.String("id")
		entry := shared.ProxyFallbackEntry{ID: id}
		if colos, ok := e.Array("colos"); ok {
			entry.Colos = stringsOf(colos)
		}
		out = append(out, entry)
	}
	return out
}

func method(ctx context.Context, o *jsonx.Object, key string, args ...any) (any, error) {
	return Call(ctx, o.Field(key), o, args...)
}
func syncMethod(o *jsonx.Object, key string, args ...any) (any, error) {
	return CallSync(context.Background(), o.Field(key), o, args...)
}
func mustValue[T any](v any, err error) T {
	if err != nil {
		panic(err)
	}
	return v.(T)
}

func hookResult[T any](v T, err error) T {
	if err != nil {
		panic(core.HookFailure{Err: err})
	}
	return v
}

func hasHook(o *jsonx.Object, key string) bool {
	v := o.Field(key)
	return v != nil && v != jsonx.Undefined
}

func serializeRecord(o *jsonx.Object, key string, args ...any) (*jsonx.Object, error) {
	v, err := syncMethod(o, key, args...)
	if err != nil {
		return nil, err
	}
	if obj, ok := v.(*jsonx.Object); ok {
		return obj, nil
	}
	return nil, jsonx.TypeErrorf("%s() must return an object", key)
}

// Registration adapts a staged registration after the driver's shape and
// pipeline checks. The retained JS methods use their control-plane or runtime
// receiver except for hooks extracted by the caller.
func Registration(raw *jsonx.Object) (*cp.Registration, error) {
	// Staging copies the control-plane and runtime objects and filters pipelines.
	// Materialize those two receivers once so JS writes survive later calls.
	if fn, ok := raw.Field("serializeBlueprint").(*Function); ok {
		snapshot, err := fn.realm.run(context.Background(), "snapshot", raw)
		if err != nil {
			return nil, err
		}
		raw = asObject(snapshot)
	}
	kind, _ := raw.String("kind")
	rt, _ := raw.Object("runtime")
	defaults, _ := rt.Object("defaultOptions")
	mode, _ := rt.String("catalogMode")
	runtime := &core.Registration{Kind: kind, DefaultOptions: defaults, CatalogMode: shared.UpstreamCatalogMode(mode), Pipelines: map[core.ProtocolOp]*pipeline.Pipeline{}}
	pipes, _ := rt.Object("pipelines")
	for name, p := range pipes.All() {
		if p == jsonx.Undefined {
			continue
		}
		graph, ok := p.(*pipeline.Pipeline)
		if !ok {
			return nil, errors.New("compile expects a Pipeline created by compose")
		}
		runtime.Pipelines[core.ProtocolOp(name)] = graph
	}
	reg := &cp.Registration{Kind: kind, Runtime: runtime}
	fields, _ := raw.Object("createBodyFields")
	for k, v := range fields.All() {
		s, ok := v.(zodx.Schema)
		if !ok {
			return nil, errors.New("Invalid schema for field " + k)
		}
		reg.CreateBodyFields = append(reg.CreateBodyFields, zodx.F(k, s))
	}
	reg.NormalizeConfig = func(u *shared.UpstreamRecord) (any, error) { return syncMethod(raw, "normalizeConfig", record(u)) }
	reg.NormalizeImportConfig = func(u *shared.UpstreamRecord) (any, error) {
		f := raw.Field("normalizeImportConfig")
		if f == jsonx.Undefined || f == nil {
			f = raw.Field("normalizeConfig")
		}
		return CallSync(context.Background(), f, jsonx.Undefined, record(u))
	}
	if hasHook(raw, "mergeConfigPatch") {
		reg.MergeConfigPatch = func(existing, patch any) (any, error) {
			return syncMethod(raw, "mergeConfigPatch", record(existing.(*shared.UpstreamRecord)), patch)
		}
	}
	if hasHook(raw, "validateCreateState") {
		reg.ValidateCreateState = func(v any) (any, error) { return syncMethod(raw, "validateCreateState", v) }
	}
	if hasHook(raw, "normalizeImportState") {
		reg.NormalizeImportState = func(v any) (any, error) { return syncMethod(raw, "normalizeImportState", v) }
	}
	if hasHook(raw, "stateSurvivesConfigChange") {
		reg.StateSurvivesConfigChange = func(a, b any) (bool, error) {
			v, err := CallSync(context.Background(), raw.Field("stateSurvivesConfigChange"), jsonx.Undefined, a, b)
			return v == true, err
		}
	}
	if hasHook(raw, "validateManualModels") {
		reg.ValidateManualModels = func(v any) ([]shared.ModelConfig, error) {
			out, err := CallSync(context.Background(), raw.Field("validateManualModels"), jsonx.Undefined, v)
			return modelList(out), err
		}
	}
	reg.SerializeBlueprint = func(base *jsonx.Object) *jsonx.Object {
		return hookResult(serializeRecord(raw, "serializeBlueprint", base))
	}
	serializer := func(name string) cp.RecordSerializer {
		return func(base *jsonx.Object, u *shared.UpstreamRecord, manual []jsonx.Value) (*jsonx.Object, error) {
			return serializeRecord(raw, name, base, record(u), manual)
		}
	}
	reg.SerializeFull = serializer("serializeFull")
	reg.SerializeRedacted = serializer("serializeRedacted")
	if hasHook(raw, "projectResponse") {
		reg.ProjectResponse = func(ctx context.Context, u *shared.UpstreamRecord, quota bool) (*jsonx.Object, error) {
			v, err := method(ctx, raw, "projectResponse", record(u), object("includeQuota", quota))
			o, _ := v.(*jsonx.Object)
			return o, err
		}
	}
	if hasHook(raw, "createRoutes") {
		reg.CreateRoutes = func(d cp.RouteDeps) http.Handler { return mustValue[http.Handler](createRoutes(raw, d)) }
	}
	runtime.GetModels = func(ctx context.Context, u *shared.UpstreamRecord, req core.ModelsRequest) ([]shared.Model, error) {
		v, err := method(ctx, rt, "getModels", record(u), object("fetcher", modelsFetcher(req), "repo", runtimeRepo(req.Repo), "manualModels", req.ManualModels))
		if e, ok := err.(*Exception); ok && e.Name == "UpstreamModelsUnavailableError" {
			ref := retainedRef(e)
			if ref == nil {
				return nil, err
			}
			details, readErr := ref.realm.run(ctx, "modelsError", ref)
			if readErr != nil {
				return nil, readErr
			}
			if o, ok := details.(*jsonx.Object); ok {
				return nil, core.NewModelsUnavailableError(modelsResponse(o.Field("httpResponse")), e.Cause, modelsResponse(o.Field("displayResponse")))
			}
		}
		return modelList(v), err
	}
	if hasHook(rt, "projectManualModels") {
		runtime.ProjectManualModels = func(u *shared.UpstreamRecord, manual []shared.ModelConfig) ([]shared.Model, error) {
			v, err := syncMethod(rt, "projectManualModels", record(u), manual)
			return modelList(v), err
		}
	}
	if hasHook(rt, "optionDefaultsForRecord") {
		runtime.OptionDefaultsForRecord = func(u *shared.UpstreamRecord) shared.Options {
			o, _ := hookResult(syncMethod(rt, "optionDefaultsForRecord", record(u))).(*jsonx.Object)
			return o
		}
	}
	if hasHook(rt, "requiresNetworkForModels") {
		runtime.RequiresNetworkForModels = func(u *shared.UpstreamRecord) bool {
			v := hookResult(syncMethod(rt, "requiresNetworkForModels", record(u)))
			if v == nil || v == jsonx.Undefined {
				return runtime.CatalogMode != shared.LocalManualCatalog
			}
			return jsvalue.Truthy(v)
		}
	}
	if hasHook(rt, "sameRemoteConnection") {
		runtime.SameRemoteConnection = func(a, b *shared.UpstreamRecord) (bool, error) {
			v, e := syncMethod(rt, "sameRemoteConnection", record(a), record(b))
			return v == true, e
		}
	}
	if hasHook(rt, "runScheduledTask") {
		runtime.RunScheduledTask = func(ctx context.Context, u *shared.UpstreamRecord, task core.ScheduledTask) error {
			makeFetcher := asyncCallback(func(ctx context.Context, args []any) (any, error) {
				input, err := readRecord(args[0].(*jsonx.Object))
				if err != nil {
					return nil, err
				}
				f, err := task.Fetcher(ctx, input)
				return fetcher(f), err
			})
			_, err := method(ctx, rt, "runScheduledTask", record(u), object("repo", runtimeRepo(task.Repo), "fetcher", makeFetcher))
			return err
		}
	}
	return reg, nil
}

func runtimeRepo(repo *core.RuntimeRepo) *jsonx.Object {
	if repo == nil {
		return nil
	}
	return object("upstreams", object(
		"getById", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			u, err := repo.Upstreams.GetByID(ctx, str(a[0]))
			if err != nil || u == nil {
				return nil, err
			}
			v := record(&u.UpstreamRecord)
			v.Set("version", u.Version)
			return v, nil
		}),
		"saveState", saveState(repo.Upstreams.SaveState)),
		"recordUpstreamMetric", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			identity, err := shared.NormalizeMetricIdentity(a[1], a[2])
			if err != nil {
				return nil, err
			}
			value, _ := jsonx.ReadFinite(a[3])
			timestamp, _ := jsonx.ReadFinite(a[4])
			return jsonx.Undefined, repo.RecordUpstreamMetric(ctx, str(a[0]), shared.MetricSample{MetricIdentity: identity, Timestamp: timestamp, Value: value})
		}))
}
func saveState(save func(context.Context, string, func(any, int64) (any, error)) error) asyncCallback {
	return func(ctx context.Context, a []any) (any, error) {
		return jsonx.Undefined, save(ctx, str(a[0]), func(state any, version int64) (any, error) { return Call(ctx, a[1], jsonx.Undefined, state, version) })
	}
}
