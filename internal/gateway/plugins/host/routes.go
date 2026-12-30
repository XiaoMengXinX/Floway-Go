package host

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"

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
		if v, ok := input.Get("manualModels"); ok {
			change.ManualModels = modelList(v)
		}
		refresh, _ := input.Object("refreshContext")
		if location, ok := refresh.String("runtimeLocation"); ok {
			change.RuntimeLocation = &location
		}
		stored, err := d.SaveStoredUpstream(ctx, change)
		if err != nil {
			return nil, err
		}
		return storedRecord(stored), nil
	})
	check := asyncCallback(func(_ context.Context, a []any) (any, error) {
		status, message := d.FullUpstreamActionError(a[0].(*jsonx.Object), str(a[1]))
		if status == 0 {
			return nil, nil
		}
		return object("status", status, "error", message), nil
	})
	app, err := syncMethod(raw, "createRoutes", object("saveUpstream", save, "fullUpstreamActionError", check))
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
	if err := r.serve(w, req); err != nil {
		_ = gw.InternalErrorResponse(w, req, err)
	}
}
func (r *Routes) serve(w http.ResponseWriter, req *http.Request) error {
	status, header, body, err := r.PrepareAction(req)
	if err != nil {
		return err
	}
	for name, values := range header {
		for _, value := range values {
			w.Header().Add(name, value)
		}
	}
	w.WriteHeader(status)
	return body(w)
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
	v, err := r.realm.run(ctx, "request", r.Reference, url, object("method", req.Method, "headers", headers, "body", body), env, r.prefix, authVars(ctx))
	if err != nil {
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
	if reader == nil || req.Method == http.MethodHead {
		return status, header, func(http.ResponseWriter) error { return nil }, nil
	}
	return status, header, func(w http.ResponseWriter) error {
		for {
			chunk, err := reader.realm.run(ctx, "read", reader)
			if err != nil {
				if ctx.Err() != nil {
					_, _ = reader.realm.run(context.WithoutCancel(ctx), "cancel", reader, context.Cause(ctx))
				}
				return err
			}
			if chunk == nil {
				return nil
			}
			if _, err = w.Write(chunk.([]byte)); err != nil {
				_, _ = reader.realm.run(context.WithoutCancel(ctx), "cancel", reader, err)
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
	return fetchCallback(func(ctx context.Context, a []any) (any, error) {
		init := a[1].(*jsonx.Object)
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
	var current *repo.Repo
	return func(_ context.Context, _ []any) (any, error) {
		db, err := repo.Get()
		if err != nil {
			return nil, err
		}
		if db == current {
			return nil, nil
		}
		current = db
		ups := object("getById", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			u, err := db.Upstreams.GetByID(ctx, str(a[0]))
			if err != nil || u == nil {
				return nil, err
			}
			return storedRecord(u), nil

		}), "saveState", saveState(db.Upstreams.SaveState),
			"listMeta", asyncCallback(func(ctx context.Context, _ []any) (any, error) {
				// A plugin can pass the already-started query to the background scheduler.
				list, err := db.Upstreams.ListMeta(context.WithoutCancel(ctx))
				if err != nil {
					return nil, err
				}
				a := jsonx.NewArray()
				for _, u := range list {
					a.Append(object("id", u.ID, "name", u.Name, "kind", u.Kind, "enabled", u.Enabled, "sortOrder", u.SortOrder, "hue", u.Hue))
				}
				return a, nil
			}))
		o := stores(db)
		o.Set("upstreams", ups)
		return object("stores", o, "restoreUsers", restoreUsers(db)), nil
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
