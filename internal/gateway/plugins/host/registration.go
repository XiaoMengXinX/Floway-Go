package host

import (
	"context"
	"errors"
	"net/http"
	"weak"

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
	options, _ := o.Object("optionOverrides")
	u.OptionOverrides, err = atomicPluginOptions(options, false)
	if err != nil {
		return nil, err
	}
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

// ErrManualModelsValidator identifies the method call used by imports.
// Create and update extract the validator before invoking it.
var ErrManualModelsValidator = jsonx.TypeErrorf("registration.validateManualModels is not a function")

func registrationMethod(raw *jsonx.Object, name string, args ...any) (any, error) {
	f, ok := raw.Field(name).(*Function)
	if !ok {
		return nil, jsonx.TypeErrorf("registration.%s is not a function", name)
	}
	return storedHook(f, raw, args...)
}

func normalizeConfig(fn, receiver any, u *shared.UpstreamRecord) (any, error) {
	f, ok := fn.(*Function)
	if !ok {
		return nil, jsonx.TypeErrorf("%s is not a function", fn)
	}
	input, err := legacyRecord(u)
	if err != nil {
		return nil, err
	}
	return storedHook(f, receiver, input)
}

func serializeBlueprint(o, base *jsonx.Object) (*jsonx.Object, error) {
	projected, err := legacyBase(base)
	if err != nil {
		return nil, err
	}
	v, err := syncMethod(o, "serializeBlueprint", projected)
	if err != nil {
		return nil, err
	}
	if obj, ok := v.(*jsonx.Object); ok {
		return atomicRecordOptions(obj)
	}
	return nil, jsonx.TypeErrorf("serializeBlueprint() must return an object")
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
	legacyDefaults, _ := rt.Object("defaultOptions")
	defaults, err := atomicPluginOptions(legacyDefaults, true)
	if err != nil {
		return nil, err
	}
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
	reg.NormalizeConfig = func(u *shared.UpstreamRecord) (any, error) {
		return normalizeConfig(raw.Field("normalizeConfig"), raw, u)
	}
	reg.NormalizeImportConfig = func(u *shared.UpstreamRecord) (any, error) {
		f := raw.Field("normalizeImportConfig")
		if f == jsonx.Undefined || f == nil {
			f = raw.Field("normalizeConfig")
		}
		return normalizeConfig(f, jsonx.Undefined, u)
	}
	if raw.Field("mergeConfigPatch") != jsonx.Undefined {
		reg.MergeConfigPatch = func(existing, patch any) (any, error) {
			input, err := legacyRecord(existing.(*shared.UpstreamRecord))
			if err != nil {
				return nil, err
			}
			return registrationMethod(raw, "mergeConfigPatch", input, patch)
		}
	}
	if raw.Field("validateCreateState") != jsonx.Undefined {
		reg.ValidateCreateState = func(v any) (any, error) { return registrationMethod(raw, "validateCreateState", v) }
	}
	if raw.Field("normalizeImportState") != jsonx.Undefined {
		reg.NormalizeImportState = func(v any) (any, error) { return registrationMethod(raw, "normalizeImportState", v) }
	}
	if f := raw.Field("stateSurvivesConfigChange"); f != jsonx.Undefined {
		reg.StateSurvivesConfigChange = func(a, b any) (bool, error) {
			if _, ok := f.(*Function); !ok {
				return false, jsonx.TypeErrorf("stateSurvives is not a function")
			}
			v, err := CallSync(context.Background(), f, jsonx.Undefined, a, b)
			return jsvalue.Truthy(v), err
		}
	}
	if f := raw.Field("validateManualModels"); f != jsonx.Undefined {
		reg.ValidateManualModelsInput = func(v any, asMethod bool) (cp.ManualModelsInput, error) {
			validator, ok := f.(*Function)
			if !ok {
				return cp.ManualModelsInput{}, ErrManualModelsValidator
			}
			receiver := jsonx.Value(jsonx.Undefined)
			if asMethod {
				receiver = raw
			}
			input, err := legacyManualValue(v)
			if err != nil {
				return cp.ManualModelsInput{}, err
			}
			return manualModelsInput(context.Background(), validator, receiver, input)
		}
		reg.ValidateManualModels = func(v any) ([]shared.ModelConfig, error) {
			manual, err := reg.ValidateManualModelsInput(v, true)
			if err != nil || !manual.HasRawValue() {
				return nil, err
			}
			value, err := StoredManualModels(context.Background(), manual)
			if err != nil {
				return nil, err
			}
			return modelList(value), nil
		}
	}
	reg.SerializeBlueprint = func(base *jsonx.Object) *jsonx.Object {
		return hookResult(serializeBlueprint(raw, base))
	}
	reg.SerializeFull = recordSerializer(raw, "serializeFull")
	reg.SerializeRedacted = recordSerializer(raw, "serializeRedacted")
	if raw.Field("projectResponse") != jsonx.Undefined {
		reg.ProjectResponse = func(ctx context.Context, u *shared.UpstreamRecord, quota bool) (*jsonx.Object, error) {
			if _, ok := raw.Field("projectResponse").(*Function); !ok {
				return nil, jsonx.TypeErrorf("registration.projectResponse is not a function")
			}
			input, err := legacyRecord(u)
			if err != nil {
				return nil, err
			}
			v, err := method(ctx, raw, "projectResponse", input, object("includeQuota", quota))
			o, _ := v.(*jsonx.Object)
			return o, err
		}
	}
	if ref := retainedRef(raw); ref != nil {
		reg.SerializeDashboard = dashboardSerializer(ref)
		reg.PrepareExport = func(u *shared.UpstreamRecord, manual []jsonx.Value) jsonx.Value {
			input, err := legacyRecord(u)
			if err != nil {
				return &exportCall{reg: ref, err: err}
			}
			models, err := legacyManualValues(manual)
			return &exportCall{reg: ref, record: input, manual: models, err: err}
		}
	}
	if hasHook(raw, "createRoutes") {
		reg.CreateRoutes = func(d cp.RouteDeps) http.Handler { return mustValue[http.Handler](createRoutes(raw, d)) }
	}
	runtime.GetModels = func(ctx context.Context, u *shared.UpstreamRecord, req core.ModelsRequest) ([]shared.Model, error) {
		f, ok := rt.Field("getModels").(*Function)
		if !ok {
			return nil, jsonx.TypeErrorf("registration.getModels is not a function")
		}
		input, err := legacyRecord(u)
		if err != nil {
			return nil, err
		}
		manual, err := legacyModels(req.ManualModels)
		if err != nil {
			return nil, err
		}
		v, err := f.realm.run(ctx, "getModels", f, rt, input, object("fetcher", modelsFetcher(req), "repo", runtimeRepo(req.Repo), "manualModels", manual))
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
		if err != nil {
			return nil, err
		}
		return atomicPluginModels(v, true)
	}
	if hasHook(rt, "projectManualModels") {
		runtime.ProjectManualModels = func(u *shared.UpstreamRecord, manual []shared.ModelConfig) ([]shared.Model, error) {
			return projectManualModels(rt, u, manual)
		}
	}
	if hasHook(rt, "optionDefaultsForRecord") {
		runtime.OptionDefaultsForRecord = func(u *shared.UpstreamRecord) shared.Options {
			optRecord := hookResult(legacyRecord(u))
			o, _ := hookResult(syncMethod(rt, "optionDefaultsForRecord", optRecord)).(*jsonx.Object)
			return hookResult(atomicPluginOptions(o, true))
		}
	}
	if f := rt.Field("requiresNetworkForModels"); jsvalue.Truthy(f) {
		runtime.RequiresNetworkForModels = func(u *shared.UpstreamRecord) bool {
			return jsvalue.Truthy(hookResult(syncMethod(rt, "requiresNetworkForModels", hookResult(legacyRecord(u)))))
		}
	}
	if hasHook(rt, "sameRemoteConnection") {
		runtime.SameRemoteConnection = func(a, b *shared.UpstreamRecord) (bool, error) {
			previous, err := legacyRecord(a)
			if err != nil {
				return false, err
			}
			next, err := legacyRecord(b)
			if err != nil {
				return false, err
			}
			v, e := syncMethod(rt, "sameRemoteConnection", previous, next)
			return jsvalue.Truthy(v), e
		}
	}
	if f := rt.Field("runScheduledTask"); f != jsonx.Undefined {
		runtime.RunScheduledTask = func(ctx context.Context, u *shared.UpstreamRecord, task core.ScheduledTask) error {
			if _, ok := f.(*Function); !ok {
				return jsonx.TypeErrorf("runScheduledTask is not a function")
			}
			makeFetcher := asyncCallback(func(ctx context.Context, args []any) (any, error) {
				input, err := readRecord(args[0].(*jsonx.Object))
				if err != nil {
					return nil, err
				}
				f, err := task.Fetcher(ctx, input)
				return fetcher(f), err
			})
			input, err := legacyRecord(u)
			if err != nil {
				return err
			}
			_, err = Call(ctx, f, jsonx.Undefined, input, object("repo", runtimeRepo(task.Repo), "fetcher", makeFetcher))
			return err
		}
	}
	retainRuntime(runtime, rt)
	return reg, nil
}

// ProjectManualModels passes the validator's original value to plugin hooks.
func ProjectManualModels(reg *core.Registration, u *shared.UpstreamRecord, manual cp.ManualModelsInput) ([]shared.Model, error) {
	if ref := manualRef(manual); ref != nil {
		if receiver, ok := runtimeReceivers.Load(weak.Make(reg)); ok && receiver.(runtimeReceiver).realm == ref.realm {
			return projectManualModels(receiver.(runtimeReceiver).value, u, ref)
		}
		value, err := StoredManualModels(context.Background(), manual)
		if err != nil {
			return nil, err
		}
		manual.Models = modelList(value)
	}
	return reg.ProjectManualModels(u, manual.Models)
}

func projectManualModels(rt *jsonx.Object, u *shared.UpstreamRecord, manual any) ([]shared.Model, error) {
	f, ok := rt.Field("projectManualModels").(*Function)
	if !ok {
		return nil, jsonx.TypeErrorf("%s is not a function", rt.Field("projectManualModels"))
	}
	input, err := legacyRecord(u)
	if err != nil {
		return nil, err
	}
	if models, ok := manual.([]shared.ModelConfig); ok {
		converted, err := legacyModels(models)
		if err != nil {
			return nil, err
		}
		manual = converted
	}
	v, err := manualJSON(context.Background(), f.Reference, "projectManual", rt, input, manual)
	if err != nil {
		return nil, err
	}
	return modelList(v), nil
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
			v, err := legacyRecord(&u.UpstreamRecord)
			if err != nil {
				return nil, err
			}
			v.Set("version", u.Version)
			return v, nil
		}),
		"saveState", saveState(repo.Upstreams.SaveState)),
		"recordUpstreamMetric", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			if len(a) < 5 {
				return nil, jsonx.TypeErrorf("Invalid upstream metric observation")
			}
			value, validValue := jsonx.ReadFinite(a[3])
			timestamp, validTime := jsonx.ReadFinite(a[4])
			if !validValue || !validTime {
				return nil, jsonx.TypeErrorf("Invalid upstream metric observation")
			}
			identity, err := shared.NormalizeMetricIdentity(a[1], a[2])
			if err != nil {
				return nil, err
			}
			return jsonx.Undefined, repo.RecordUpstreamMetric(ctx, str(a[0]), shared.MetricSample{MetricIdentity: identity, Timestamp: timestamp, Value: value})
		}))
}
func saveState(save func(context.Context, string, func(any, int64) (any, error)) error) asyncCallback {
	return func(ctx context.Context, a []any) (any, error) {
		return jsonx.Undefined, save(ctx, str(a[0]), func(state any, version int64) (any, error) {
			f, ok := a[1].(*Function)
			if !ok {
				return nil, jsonx.TypeErrorf("%s is not a function", a[1])
			}
			return f.realm.run(ctx, "mutateState", f, state, version)
		})
	}
}
