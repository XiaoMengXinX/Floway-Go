package host

import (
	"context"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	gw "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
)

type Routes struct {
	*Reference
	prefix     string
	background func(*http.Request) platform.BackgroundScheduler
}

const manualModelActions = `
 manualRoutes:(f,t,save,fullUpstreamActionError)=>pack(Reflect.apply(f,t,[{
  // The async callback packs ordinary arrays by value. Capture the original
  // before crossing that boundary, just as for a validator result.
  saveUpstream:async({manualModels,...change})=>save(change,()=>manualModels),
  fullUpstreamActionError
 }])),
 manualInput:(f,t,v)=>{
  const value=Reflect.apply(f,t,[v]);
  if(value==null)return pack(value);
  const id=++serial;
  refs.set(id,value);
  return ["ref",id]
 },
 manualConfig:value=>pack(stringify(storedJSON(value))),
 manualPresent:items=>items.length>0,
 manualRows:items=>pack(manualModelRows(items)),
 manualIDs:effectiveManual=>{
  const map=effectiveManual.map;
  if(typeof map!=="function")throw new TypeError("effectiveManual.map is not a function");
  return pack(Reflect.apply(map,effectiveManual,[m=>{
   if(m==null)throw new TypeError("Cannot read properties of "+m+" (reading 'upstreamModelId')");
   const id=m.upstreamModelId;
   return typeof id==="string"?id:null
  }]))
 },
 projectManual:(f,t,u,manual)=>{
  const models=Reflect.apply(f,t,[u,manual])??[];
  // Only the first model for a given ID and kind reaches JSON storage.
  const seen=new Map(),rows=[];
  for(const m of models){
   const {id,kind}=m;
   if(!id)continue;
   let kinds=seen.get(id);
   if(!kinds)seen.set(id,kinds=new Set());
   if(kinds.has(kind))continue;
   kinds.add(kind);
   rows.push([{id,kind,upstreamModelId:m.upstreamModelId},m])
  }
  return pack(rows.map(([key,m])=>[key,stringify(storedJSON(m))]))
 },
`

func manualModelsInput(ctx context.Context, f *Function, receiver, v any) (cp.ManualModelsInput, error) {
	value, err := f.realm.run(ctx, "manualInput", f, receiver, v)
	if err != nil || value == jsonx.Undefined {
		return cp.ManualModelsInput{}, err
	}
	return cp.ManualModelsInput{Raw: &value}, nil
}

func manualRef(manual cp.ManualModelsInput) *Reference {
	if !manual.HasRawValue() {
		return nil
	}
	// manualInput returns a reference for every non-nullish JS value.
	return (*manual.Raw).(*Reference)
}

// Serialize each projection as a root value so its toJSON receives the same
// key as a single model write. Its index fields come from the original object.
func manualJSON(ctx context.Context, ref *Reference, action string, args ...any) (jsonx.Value, error) {
	value, err := ref.realm.run(ctx, action, append([]any{ref}, args...)...)
	if err != nil || value == jsonx.Undefined {
		return value, err
	}
	if action == "projectManual" {
		rows := value.(*jsonx.Array)
		for i, row := range rows.All() {
			pair := row.(*jsonx.Array)
			payload := pair.At(1)
			if raw, ok := payload.(string); ok {
				converted, err := rewriteLegacyOptionEnvelope(raw, legacyModelOptionEnvelope)
				if err != nil {
					return nil, err
				}
				payload = converted
			}
			model, err := repo.ProjectedModel(pair.At(0).(*jsonx.Object), payload)
			if err != nil {
				return nil, err
			}
			rows.Set(i, model)
		}
		return rows, nil
	}
	return jsonx.Parse(value.(string))
}

// StoredManualModels snapshots the input at comparison time, before projection.
func StoredManualModels(ctx context.Context, manual cp.ManualModelsInput) (jsonx.Value, error) {
	if ref := manualRef(manual); ref != nil {
		value, err := manualJSON(ctx, ref, "manualConfig")
		if err != nil {
			return nil, err
		}
		if models, ok := value.(*jsonx.Array); ok {
			converted, err := atomicPluginModels(models, false)
			if err != nil {
				return nil, err
			}
			out := jsonx.NewArray()
			for _, model := range converted {
				out.Append(model)
			}
			return out, nil
		}
		return value, nil
	}
	a := jsonx.NewArray()
	for _, m := range manual.Models {
		a.Append(m)
	}
	return a, nil
}

// ManualModelsForWrite reads the rows after any mutations by projection.
func ManualModelsForWrite(ctx context.Context, manual cp.ManualModelsInput) ([]repo.ManualModelRow, error) {
	ref := manualRef(manual)
	if ref == nil {
		return repo.ManualModelRows(manual.Models), nil
	}
	value, err := ref.realm.run(ctx, "manualRows", ref)
	if err != nil {
		return nil, err
	}
	var rows []repo.ManualModelRow
	err = readRepoValue(ctx, reflect.ValueOf(&rows).Elem(), value)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		if raw, ok := rows[i].ConfigJSON.(string); ok {
			converted, err := rewriteLegacyOptionEnvelope(raw, map[string]bool{"optionOverrides": false})
			if err != nil {
				return nil, err
			}
			rows[i].ConfigJSON = converted
		}
	}
	return rows, nil
}

func HasManualModels(ctx context.Context, manual cp.ManualModelsInput) (bool, error) {
	if ref := manualRef(manual); ref != nil {
		present, err := ref.realm.run(ctx, "manualPresent", ref)
		return present == true, err
	}
	return len(manual.Models) > 0, nil
}

func ManualModelIDs(ctx context.Context, manual cp.ManualModelsInput) (map[string]bool, error) {
	ids := make(map[string]bool, len(manual.Models))
	if ref := manualRef(manual); ref != nil {
		value, err := ref.realm.run(ctx, "manualIDs", ref)
		if err != nil {
			return nil, err
		}
		for _, id := range asArray(value).All() {
			if id, ok := id.(string); ok {
				ids[id] = true
			}
		}
	} else {
		for _, m := range manual.Models {
			id, _ := m.String("upstreamModelId")
			ids[id] = true
		}
	}
	return ids, nil
}

func createRoutes(raw *jsonx.Object, d cp.RouteDeps) (http.Handler, error) {
	save := asyncCallback(func(ctx context.Context, a []any) (any, error) {
		input := a[0].(*jsonx.Object)
		prev, _ := input.Object("previous")
		next, _ := input.Object("next")
		change := cp.Change{}
		change.PreviousVersion, _ = jsonx.ReadSafeInteger(prev.Field("version"))
		cache, _ := prev.Object("modelsCache")
		change.PreviousModelsCache.Revision = intField(cache, "revision")
		change.PreviousModelsCache.FetchedAt = intField(cache, "fetchedAt")
		if last, ok := cache.Object("lastError"); ok {
			change.PreviousModelsCache.LastError = &repo.UpstreamModelsCacheError{Message: str(last.Field("message")), At: int64(integer(last.Field("at"))), FailureCount: int64(integer(last.Field("failureCount")))}
		}
		var err error
		if change.Previous, err = readRecord(prev); err != nil {
			return nil, err
		}
		if change.Next, err = readRecord(next); err != nil {
			return nil, err
		}
		manual, err := manualModelsInput(ctx, a[1].(*Function), jsonx.Undefined, jsonx.Undefined)
		if err != nil {
			return nil, err
		}
		change.ManualModels, change.RawManualModels = manual.Models, manual.Raw
		refresh, _ := input.Object("refreshContext")
		if location, ok := refresh.String("runtimeLocation"); ok {
			change.RuntimeLocation = &location
		}
		stored, err := d.SaveStoredUpstream(ctx, change)
		if err != nil {
			return nil, err
		}
		legacy, err := legacyRecord(&stored.UpstreamRecord)
		if err != nil {
			return nil, err
		}
		legacy.Assign(StoredFields(stored))
		return legacy, nil
	})
	check := asyncCallback(func(_ context.Context, a []any) (any, error) {
		status, message := d.FullUpstreamActionError(a[0].(*jsonx.Object), str(a[1]))
		if status == 0 {
			return nil, nil
		}
		return object("status", status, "error", message), nil
	})
	f, ok := raw.Field("createRoutes").(*Function)
	if !ok {
		return nil, jsonx.TypeErrorf("%s is not a function", raw.Field("createRoutes"))
	}
	app, err := f.realm.run(context.Background(), "manualRoutes", f, raw, save, check)
	if err != nil {
		return nil, err
	}
	ref, ok := app.(*Reference)
	if !ok {
		return nil, jsonx.TypeErrorf("createRoutes() must return a Hono instance")
	}
	return &Routes{ref, "/api/upstreams/" + str(raw.Field("kind")), d.Background}, nil
}
func (r *Routes) Matches(method, path string) bool {
	v, err := r.realm.run(context.Background(), "matches", r.Reference, method, strings.TrimPrefix(path, r.prefix))
	return err == nil && v == true
}

func (r *Routes) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	status, header, body, err := r.PrepareAction(req)
	if err != nil {
		_ = gw.InternalErrorResponse(w, req, err)
		return
	}
	for name, values := range header {
		for _, value := range values {
			w.Header().Add(name, value)
		}
	}
	w.WriteHeader(status)
	gw.WriteResponseStream(w, body)
}

// A synchronous bridge callback holds the realm lock. Schedule abort on
// another turn and join it only after the request or body read returns.
type routeAbort struct {
	stop   func() bool
	notify func()
}

func (a *routeAbort) watch(turn context.Context, args []any) (any, error) {
	ctx := turn.(*callbackContext).Context
	if cause := context.Cause(ctx); cause != nil {
		return cause.Error(), nil
	}
	a.notify = sync.OnceFunc(func() {
		_, _ = CallSync(context.WithoutCancel(ctx), args[0], nil, context.Cause(ctx).Error())
	})
	a.stop = context.AfterFunc(ctx, a.notify)
	return jsonx.Undefined, nil
}

func (a *routeAbort) finish(ctx context.Context) {
	if a.stop != nil {
		a.stop()
		if ctx.Err() != nil {
			a.notify()
		}
		*a = routeAbort{}
	}
}

// PrepareAction runs the Hono app up to its response head. The returned body
// writer streams the response after PrepareAction returns.
func (r *Routes) PrepareAction(req *http.Request) (int, http.Header, func(http.ResponseWriter) error, error) {
	ctx := req.Context()
	var body any
	if req.Body != nil && req.Body != http.NoBody {
		b, err := io.ReadAll(req.Body)
		if err != nil {
			return 0, nil, nil, err
		}
		body = b
	}
	url := req.URL.String()
	if !req.URL.IsAbs() {
		scheme := "http"
		if req.TLS != nil {
			scheme = "https"
		}
		url = scheme + "://" + req.Host + url
	}
	headers := jsonx.NewArray()
	for k, values := range req.Header {
		for _, v := range values {
			headers.Append(jsonx.NewArray(k, v))
		}
	}
	env := jsonx.NewObject()
	if r.background != nil {
		schedule := r.background(req)
		env.Set("schedule", callback(func(_ context.Context, args []any) (any, error) {
			gw.RunBackground(ctx, schedule, func(ctx context.Context) error {
				_, err := Call(ctx, args[0], jsonx.Undefined)
				return err
			})
			return jsonx.Undefined, nil
		}))
	}
	if b, ok := gw.BindingsFromContext(ctx); ok {
		env.Set("bindings", routeBindings(b))
	}
	var abort routeAbort
	init := object("method", req.Method, "headers", headers, "body", body)
	v, err := r.realm.run(ctx, "request", r.Reference, url, init, env, r.prefix, authVars(ctx), callback(abort.watch))
	if ctx.Err() != nil {
		err = context.Cause(ctx)
	}
	if err != nil {
		abort.finish(ctx)
		return 0, nil, nil, err
	}
	res := v.(*jsonx.Object)
	lines, _ := res.Array("headers")
	header := http.Header{}
	for _, line := range lines.All() {
		pair := line.(*jsonx.Array)
		header.Add(str(pair.At(0)), str(pair.At(1)))
	}
	status := integer(res.Field("status"))
	reader, _ := res.Field("reader").(*Reference)
	if reader == nil {
		abort.finish(ctx)
		return status, header, func(http.ResponseWriter) error { return nil }, nil
	}
	return status, header, func(w http.ResponseWriter) (err error) {
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		defer func() {
			abort.finish(ctx)
			if err != nil {
				_, _ = reader.realm.run(context.WithoutCancel(ctx), "cancel", reader, err)
			}
		}()
		for {
			chunk, err := reader.realm.run(ctx, "read", reader)
			if ctx.Err() != nil {
				return context.Cause(ctx)
			}
			if err != nil {
				return err
			}
			var data []byte
			switch value := chunk.(type) {
			case nil:
				return nil
			case []byte:
				data = value
			case string:
				data = []byte(jsonx.ToWellFormed(value))
			default:
				return jsonx.TypeErrorf("Expected a string or Uint8Array response chunk")
			}
			if _, err = w.Write(data); err != nil {
				return err
			}
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		}
	}, nil
}

func fetcher(f httpx.Fetcher) any {
	if f == nil {
		return jsonx.Undefined
	}
	return fetchCallback(func(_ context.Context, a []any) (any, error) {
		init := a[1].(*jsonx.Object)
		ctx := a[2].(goHandle).value.(context.Context)
		opts := httpx.FetchInit{Method: str(init.Field("method"))}
		h, _ := init.Array("headers")
		for _, v := range h.All() {
			p := v.(*jsonx.Array)
			opts.Headers = append(opts.Headers, httpx.HeaderLine{Name: str(p.At(0)), Value: str(p.At(1))})
		}
		if b, ok := init.Field("body").([]byte); ok {
			opts.Body = httpx.BytesBody(b)
		}
		res, err := f(ctx, str(a[0]), opts)
		if err != nil {
			return nil, err
		}
		return fetchResponse(ctx, res), nil
	})
}

type fetchCallback callback

func repoBindings() callback {
	return func(_ context.Context, cached []any) (any, error) {
		db, err := repo.Get()
		if err != nil {
			return nil, err
		}
		return nativeRepo(db, cached), nil
	}
}

// RejectingFunction constructs one of the preflight route dependencies.
func RejectingFunction(message string) any {
	return asyncCallback(func(context.Context, []any) (any, error) { return nil, errors.New(message) })
}

// ValidateRoutes checks fetch in the plugin realm before object serialization.
func ValidateRoutes(ctx context.Context, fn any, deps *jsonx.Object) error {
	f, ok := fn.(*Function)
	if !ok {
		return errors.New("createRoutes is not a function")
	}
	valid, err := f.realm.run(ctx, "validateRoutes", f, deps)
	if err != nil {
		return err
	}
	if valid != true {
		return errors.New("createRoutes() must return a Hono instance")
	}
	return nil
}

// HasFetch includes prototype methods, as on a Hono instance.
func HasFetch(value any) bool {
	switch v := value.(type) {
	case *Reference:
		ok, err := v.realm.run(context.Background(), "hasFetch", v)
		return err == nil && ok == true
	case *jsonx.Object:
		_, ok := v.Field("fetch").(*Function)
		return ok
	}
	return false
}

// Handler matches a kind-local path, then serves the original authenticated
// request so that handlers see the gateway URL and request context.
func (r *Routes) Handler(req *http.Request) (http.Handler, string) {
	v, err := r.realm.run(req.Context(), "route", r.Reference, req.Method, req.URL.Path)
	if err != nil || v == nil {
		return nil, ""
	}
	return r, str(v)
}

func storedRecord(u *repo.StoredUpstream) *jsonx.Object {
	v := record(&u.UpstreamRecord)
	v.Assign(StoredFields(u))
	return v
}

// StoredFields returns the additional fields visible to hooks on persisted upstreams.
func StoredFields(u *repo.StoredUpstream) *jsonx.Object {
	v := object("version", u.Version)
	cache := object("revision", nil, "fetchedAt", nil, "lastError", nil)
	set(cache, "revision", u.ModelsCache.Revision)
	set(cache, "fetchedAt", u.ModelsCache.FetchedAt)
	if last := u.ModelsCache.LastError; last != nil {
		cache.Set("lastError", object("message", last.Message, "at", last.At, "failureCount", last.FailureCount))
	}
	v.Set("modelsCache", cache)
	return v
}
