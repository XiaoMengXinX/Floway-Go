package routes

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/routing"
	gwruntime "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

const UpstreamsAPIBasePath = "/api/upstreams"

func upstreamKindBasePath(kind string) string { return UpstreamsAPIBasePath + "/" + kind }

// Lease runs work while the plugin providing kind is active.
type Lease func(r *http.Request, kind string, work func() error) error

type UpstreamDeps struct {
	Registry  cp.Registry
	Routes    cp.RouteDeps
	WithLease Lease
}

func (d UpstreamDeps) lease(r *http.Request, kind string, work func() error) error {
	if d.WithLease == nil {
		return work()
	}
	return d.WithLease(r, kind, work)
}

func (d UpstreamDeps) validateCreate(next routing.ObjectHandler) gwruntime.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		raw, err := gwruntime.Validate(r, "json", zodx.Unknown())
		if err != nil {
			return err
		}
		obj, _ := raw.(*jsonx.Object)
		kind, _ := obj.String("kind")
		var data *jsonx.Object
		validate := func() error {
			parsed, err := cp.ValidateCreateUpstreamBody(r.Context(), d.Registry, raw)
			if err != nil {
				return err
			}
			data = parsed
			return nil
		}
		if kind == "" {
			err = validate()
		} else {
			err = d.lease(r, kind, validate)
		}
		if err != nil {
			return err
		}
		return next(w, r, data)
	}
}

// ActionRoutes exposes the route lookup of http.ServeMux. Lookup uses the
// kind-local path, while the selected handler gets the original authenticated request.
type ActionRoutes interface {
	http.Handler
	Handler(*http.Request) (http.Handler, string)
}

// PreparedAction runs a dynamic action up to its response head. The returned
// writer streams the body after the plugin lease has ended.
type PreparedAction interface {
	PrepareAction(*http.Request) (int, http.Header, func(http.ResponseWriter) error, error)
}

type bufferedResponse struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func newBufferedResponse() *bufferedResponse { return &bufferedResponse{header: http.Header{}} }

func (b *bufferedResponse) Header() http.Header { return b.header }
func (b *bufferedResponse) WriteHeader(status int) {
	if b.status == 0 {
		b.status = status
	}
}
func (b *bufferedResponse) Write(p []byte) (int, error) {
	if b.status == 0 {
		b.status = http.StatusOK
	}
	return b.body.Write(p)
}

func buildActionRoutes(deps cp.RouteDeps, create func(cp.RouteDeps) http.Handler) (app ActionRoutes, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			if e, ok := recovered.(error); ok {
				err = e
			} else {
				err = fmt.Errorf("%v", recovered)
			}
		}
	}()
	handler := create(deps)
	app, ok := handler.(ActionRoutes)
	if !ok {
		return nil, errors.New("createRoutes() must return a route handler")
	}
	return app, nil
}

func (d UpstreamDeps) dynamicActions() (routing.Dispatch, func()) {
	var mu sync.Mutex
	cache := map[string]ActionRoutes{}
	type buildEntry struct {
		ready chan struct{}
		app   ActionRoutes
		err   error
	}
	building := map[string]*buildEntry{}
	unsubscribe := d.Registry.Subscribe(&shared.Listener{Notify: func() error {
		mu.Lock()
		clear(cache)
		mu.Unlock()
		return nil
	}})
	resolve := func(kind string) (ActionRoutes, error) {
		reg, ok := d.Registry.Find(kind)
		if !ok || reg.CreateRoutes == nil {
			return nil, nil
		}
		mu.Lock()
		if app := cache[kind]; app != nil {
			mu.Unlock()
			return app, nil
		}
		if entry := building[kind]; entry != nil {
			mu.Unlock()
			<-entry.ready
			return entry.app, entry.err
		}
		entry := &buildEntry{ready: make(chan struct{})}
		building[kind] = entry
		mu.Unlock()
		// Plugin code can change the registry synchronously while building its routes.
		app, err := buildActionRoutes(d.Routes, reg.CreateRoutes)
		mu.Lock()
		delete(building, kind)
		entry.app, entry.err = app, err
		if err == nil {
			cache[kind] = app
		}
		close(entry.ready)
		mu.Unlock()
		return app, err
	}
	type actionResponse struct {
		header http.Header
		status int
		body   []byte
		stream func(http.ResponseWriter) error
	}
	dispatch := func(w http.ResponseWriter, r *http.Request) (bool, error) {
		path := gwruntime.RequestPath(r)
		rest, ok := strings.CutPrefix(path, UpstreamsAPIBasePath+"/")
		if !ok {
			return false, nil
		}
		kind, _, ok := strings.Cut(rest, "/")
		if !ok || !shared.IsValidUpstreamKind(kind) {
			return false, nil
		}
		handled := false
		var response *actionResponse
		err := d.lease(r, kind, func() error {
			app, err := resolve(kind)
			if err != nil {
				return err
			}
			if app == nil {
				return nil
			}
			local := strings.TrimPrefix(path, upstreamKindBasePath(kind))
			// ServeMux redirects unclean paths before matching registered routes.
			_, standardMux := app.(*http.ServeMux)
			if standardMux && strings.Contains(local, "//") {
				return nil
			}
			probe := r.WithContext(r.Context())
			probe.URL = &url.URL{Path: local}
			if r.Method == http.MethodHead {
				probe.Method = http.MethodGet
			}
			handler, pattern := app.Handler(probe)
			if pattern == "" || pattern == "/*" || pattern == "ALL /*" {
				return nil
			}
			handled = true
			if prepared, ok := handler.(PreparedAction); ok {
				status, header, body, err := prepared.PrepareAction(r)
				if err != nil {
					return err
				}
				response = &actionResponse{header: header, status: status, stream: body}
				return nil
			}
			buffer := newBufferedResponse()
			handler.ServeHTTP(buffer, r)
			status := buffer.status
			if status == 0 {
				status = http.StatusOK
			}
			response = &actionResponse{header: buffer.header, status: status, body: buffer.body.Bytes()}
			return nil
		})
		if err != nil {
			return handled, err
		}
		if !handled {
			return false, nil
		}
		if response != nil {
			for name, values := range response.header {
				for _, value := range values {
					w.Header().Add(name, value)
				}
			}
			w.WriteHeader(response.status)
			if response.stream != nil {
				if err := response.stream(w); err != nil {
					_ = gwruntime.InternalErrorResponse(w, r, err)
				}
			} else if len(response.body) > 0 {
				if _, err := w.Write(response.body); err != nil {
					_ = gwruntime.InternalErrorResponse(w, r, err)
				}
			}
		}
		return true, nil
	}
	return dispatch, unsubscribe
}

// RegisterUpstreams installs dynamic actions and the registry-aware creation
// validator. The caller releases the registry subscription when the app closes.
func RegisterUpstreams(m *routing.Mux, d UpstreamDeps, create routing.ObjectHandler) func() {
	dispatch, close := d.dynamicActions()
	m.Actions = dispatch
	m.Admin("POST", UpstreamsAPIBasePath, d.validateCreate(create))
	return close
}
