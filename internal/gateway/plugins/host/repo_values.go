package host

import (
	"context"
	"iter"
	"reflect"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/accesscontrol"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

// The repository uses typed records where the SDK uses plain objects.
// Bind a specific method value, never a method name supplied by JS.
func repoMethod(method any) asyncCallback {
	return repoMethodProjected(method, func(v any) (any, error) { return repoValue(v), nil })
}
func repoMethodProjected(method any, project func(any) (any, error)) asyncCallback {
	f := reflect.ValueOf(method)
	t := f.Type()
	return func(ctx context.Context, args []any) (any, error) {
		in := make([]reflect.Value, t.NumIn())
		in[0] = reflect.ValueOf(ctx)
		for i := 1; i < len(in); i++ {
			var v any = jsonx.Undefined
			if i <= len(args) {
				v = args[i-1]
			}
			in[i] = reflect.New(t.In(i)).Elem()
			if err := readRepoValue(ctx, in[i], v); err != nil {
				return nil, err
			}
		}
		out := f.Call(in)
		if err, _ := out[len(out)-1].Interface().(error); err != nil {
			return nil, err
		}
		if len(out) == 1 {
			return jsonx.Undefined, nil
		}
		return project(out[0].Interface())
	}
}

// An equality predicate on an integer key cannot match a fractional JS number.
// Keep the miss result specific to the operation and never substitute another ID.
func repoMatch(method any, miss any, path ...string) asyncCallback {
	return matchRepoMethod(repoMethod(method), miss, path...)
}
func matchRepoMethod(invoke asyncCallback, miss any, path ...string) asyncCallback {
	return func(ctx context.Context, args []any) (any, error) {
		var key any
		if len(args) > 0 {
			key = args[0]
		}
		for _, field := range path {
			key = asObject(key).Field(field)
		}
		if _, ok := jsonx.ReadSafeInteger(key); !ok {
			return repoValue(miss), nil
		}
		return invoke(ctx, args)
	}
}

var repoInitialisms = strings.NewReplacer("AAGUID", "Aaguid", "API", "Api", "ID", "Id", "URL", "Url", "JSON", "Json", "SHA256", "Sha256", "TTFT", "Ttft", "TPOT", "Tpot", "MS", "Ms", "US", "Us", "OK", "Ok")

func repoField(name string) string {
	name = repoInitialisms.Replace(name)
	return strings.ToLower(name[:1]) + name[1:]
}

func repoClassFields(ctx context.Context, ref *Reference, dst reflect.Value) (any, error) {
	switch dst.Addr().Interface().(type) {
	case *repo.User, *repo.UsersRestoreInput, *repo.UpstreamModelsWrite:
		// Read inherited getters and keep nested references for their own conversion.
		keys := make([]string, dst.NumField())
		for i := range keys {
			keys[i] = repoField(dst.Type().Field(i).Name)
		}
		return ref.realm.run(ctx, "repoFields", ref, keys)
	default:
		return ref.realm.run(ctx, "snapshot", ref)
	}
}

// The bridge already copied plain objects and arrays. Only class instances
// and other references such as nested Sets need JS storage conversion.
func resolveModelRefs[K any](ctx context.Context, fields iter.Seq2[K, any], set func(K, any)) error {
	for key, field := range fields {
		switch v := field.(type) {
		case *Reference:
			stored, err := manualJSON(ctx, v, "manualConfig")
			if err != nil {
				return err
			}
			set(key, stored)
		case *jsonx.Object:
			if err := resolveModelRefs(ctx, v.All(), v.Define); err != nil {
				return err
			}
		case *jsonx.Array:
			if err := resolveModelRefs(ctx, v.All(), v.Set); err != nil {
				return err
			}
		}
	}
	return nil
}

func readRepoValue(ctx context.Context, dst reflect.Value, v any) error {
	if v == nil || v == jsonx.Undefined {
		return nil
	}
	if val := reflect.ValueOf(v); val.Type().AssignableTo(dst.Type()) {
		dst.Set(val)
		return nil
	}
	if ref, ok := v.(*Reference); ok && dst.Kind() == reflect.Struct {
		fields, err := repoClassFields(ctx, ref, dst)
		if err != nil {
			return err
		}
		v = fields
	}
	o := asObject(v)
	switch x := dst.Addr().Interface().(type) {
	case *shared.UpstreamRecord:
		u, err := readRecord(o)
		if err != nil {
			return err
		}
		u.DisabledPublicModelIDs, err = shared.NormalizeDisabledPublicModelIDs(o.Field("disabledPublicModelIds"))
		if err != nil {
			return err
		}
		*x = *u
	case *repo.APIKeyUpdate:
		if name, ok := o.String("name"); ok {
			x.Name = repo.Some(name)
		}
		if key, ok := o.String("key"); ok {
			x.Key = repo.Some(key)
		}
		if enabled, ok := o.Bool("enabled"); ok {
			x.Enabled = repo.Some(enabled)
		}
		if ids := o.Field("upstreamIds"); ids != jsonx.Undefined {
			var list []string
			if ids != nil {
				list = stringsOf(asArray(ids))
			}
			x.UpstreamIDs = repo.Some(list)
		}
		if seconds := o.Field("dumpRetentionSeconds"); seconds != jsonx.Undefined {
			var retention *int64
			if err := readRepoValue(ctx, reflect.ValueOf(&retention).Elem(), seconds); err != nil {
				return err
			}
			x.DumpRetentionSeconds = repo.Some(retention)
		}
	case *accesscontrol.AccessScope:
		if kind := textField(o, "kind"); kind == "user" || kind == "group" {
			key := kind + "Id"
			if _, err := jsonx.RequireSafeInteger(o.Field(key), key); err != nil {
				return err
			}
		}
		*x = accesscontrol.ScopeOf(o)
	case *contracts.UserPreferences:
		p, err := contracts.ParseUserPreferences(v)
		*x = p
		return err
	case *contracts.ClientSettingsOverrides:
		settings, err := contracts.ParseClientSettingsOverrides(v)
		*x = settings
		return err
	case *contracts.WebSearchConfig:
		x.Backend = textField(o, "backend")
		x.TavilyAPIKey = textField(obj(o, "tavily"), "apiKey")
		x.MicrosoftWebIQAPIKey = textField(obj(o, "microsoftWebIq"), "apiKey")
		x.JinaAPIKey = textField(obj(o, "jina"), "apiKey")
		return readRepoValue(ctx, reflect.ValueOf(&x.PassthroughOpenAISearch).Elem(), o.Field("passthroughOpenAiSearch"))
	case *func(string) (string, error):
		*x = func(hour string) (string, error) {
			result, err := Call(ctx, v, jsonx.Undefined, hour)
			return str(result), err
		}
	default:
		switch dst.Kind() {
		case reflect.Pointer:
			dst.Set(reflect.New(dst.Type().Elem()))
			return readRepoValue(ctx, dst.Elem(), v)
		case reflect.Slice:
			a := v.(*jsonx.Array)
			if _, ok := x.(*[]repo.UpstreamModelEntry); ok {
				if err := resolveModelRefs(ctx, a.All(), a.Set); err != nil {
					return err
				}
			}
			dst.Set(reflect.MakeSlice(dst.Type(), a.Len(), a.Len()))
			for i, item := range a.All() {
				if err := readRepoValue(ctx, dst.Index(i), item); err != nil {
					return err
				}
			}
		case reflect.String:
			dst.SetString(v.(string))
		case reflect.Int64, reflect.Int:
			n, err := jsonx.RequireSafeInteger(v, "Repository argument")
			if err != nil {
				return err
			}
			if dst.OverflowInt(n) {
				return jsonx.RangeErrorf("Repository argument does not fit %s: %d", dst.Type(), n)
			}
			dst.SetInt(n)
		case reflect.Float64:
			dst.SetFloat(v.(jsonx.Number).Float64())
		case reflect.Struct:
			for i := range dst.NumField() {
				f := dst.Type().Field(i)
				if !f.IsExported() {
					continue
				}
				value := v
				if !f.Anonymous {
					value = o.Field(repoField(f.Name))
				}
				if alias, ok := x.(*contracts.ModelAlias); ok && f.Name == "Targets" {
					alias.SetTargetsValue(value)
					continue
				}
				if err := readRepoValue(ctx, dst.Field(i), value); err != nil {
					return err
				}
			}
		default:
			return jsonx.TypeErrorf("Invalid repository argument for %s", dst.Type())
		}
	}
	// Only these known SDK row types carry model option envelopes.
	switch x := dst.Addr().Interface().(type) {
	case *repo.UpstreamModelEntry:
		if x.Model != nil {
			models, err := atomicPluginModels(jsonx.NewArray(x.Model), true)
			if err != nil {
				return err
			}
			x.Model = models[0]
		}
	case *repo.ManualModelRow:
		if raw, ok := x.ConfigJSON.(string); ok {
			converted, err := rewriteLegacyOptionEnvelope(raw, map[string]bool{"optionOverrides": false})
			if err != nil {
				return err
			}
			x.ConfigJSON = converted
		}
	}
	return nil
}

func repoMap[K comparable, V any](keys []K, m map[K]V) mapEntries {
	out := make(mapEntries, 0, len(m))
	for _, key := range keys {
		if v, ok := m[key]; ok {
			out = append(out, []any{key, repoValue(v)})
			delete(m, key)
		}
	}
	return out
}

func repoValue(v any) any {
	if v == nil || v == jsonx.Undefined {
		return v
	}
	val := reflect.ValueOf(v)
	if (val.Kind() == reflect.Pointer || val.Kind() == reflect.Slice) && val.IsNil() {
		return nil
	}
	switch x := v.(type) {
	case *jsonx.Object, *jsonx.Array, jsonx.Number, jsonx.LazyText, []byte, []string, string, bool, int64, int, float64:
		return x
	case interface{ Object() *jsonx.Object }:
		return x.Object()
	case *repo.StoredUpstream:
		return storedRecord(x)
	case contracts.UpstreamMetricRecord:
		return object("upstreamId", x.UpstreamID, "name", x.Name, "timestamp", x.Timestamp, "value", x.Value, "labels", x.Labels)
	case *repo.UpstreamCatalog:
		return object("upstreams", repoValue(x.Upstreams), "modelsByUpstream", repoSortedMap(x.ModelsByUpstream))
	case *contracts.ModelAlias:
		return object("id", x.ID, "name", x.Name, "kind", string(x.Kind), "selection", string(x.Selection), "displayName", nullable(x.DisplayName),
			"visibleInModelsList", x.VisibleInModelsList, "targets", x.TargetsValue(), "announcedMetadata", x.AnnouncedMetadata, "sortOrder", x.SortOrder, "createdAt", x.CreatedAt, "updatedAt", x.UpdatedAt)
	case map[string][]contracts.UsageOverviewRecord:
		return repoAxes(x)
	case map[string][]contracts.PerformanceDisplayRecord:
		return repoAxes(x)
	}
	switch val.Kind() {
	case reflect.Pointer:
		return repoValue(val.Elem().Interface())
	case reflect.String:
		return val.String()
	case reflect.Slice:
		a := make([]any, val.Len())
		for i := range a {
			a[i] = repoValue(val.Index(i).Interface())
		}
		return a
	case reflect.Struct:
		o := jsonx.NewObject()
		for i := range val.NumField() {
			f := val.Type().Field(i)
			if !f.IsExported() {
				continue
			}
			field := val.Field(i)
			if f.Anonymous {
				o.Assign(asObject(repoValue(field.Interface())))
				continue
			}
			switch val.Type().Name() + "." + f.Name {
			case "APIKey.LastUsedAt", "AgentSetupMutation.Record", "PerformanceQuerySlice.Total":
				if field.IsNil() {
					continue
				}
			}
			o.Define(repoField(f.Name), repoValue(field.Interface()))
		}
		return o
	default:
		panic(jsonx.TypeErrorf("Unexpected repository result %T", v))
	}
}

func repoAxes[T any](axes map[string][]T) *jsonx.Object {
	o := jsonx.NewObject()
	for _, k := range []string{"none", "keyId", "userId", "model", "upstream", "operation", "runtimeLocation"} {
		if records, ok := axes[k]; ok {
			o.Set(k, repoValue(records))
		}
	}
	return o
}
