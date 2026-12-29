// Package routing registers ordered control-plane handlers.
package routing

import (
	"errors"
	"net/http"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	gwruntime "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

type ObjectHandler func(http.ResponseWriter, *http.Request, *jsonx.Object) error

func JSON(schema zodx.Schema, h ObjectHandler) gwruntime.Handler { return validated("json", schema, h) }
func Query(schema zodx.Schema, h ObjectHandler) gwruntime.Handler {
	return validated("query", schema, h)
}

func validated(target string, schema zodx.Schema, h ObjectHandler) gwruntime.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		value, err := gwruntime.Validate(r, target, schema)
		if err != nil {
			return err
		}
		return h(w, r, value.(*jsonx.Object))
	}
}

// Dispatch can decline a request before writing a response.
type Dispatch func(http.ResponseWriter, *http.Request) (bool, error)

type Options struct {
	LogError func(error)
	Repo     *repo.Repo
	Now      func() int64
	Output   func(string)
	NoColor  bool
	Fallback gwruntime.Handler
}

type Mux struct {
	opts              Options
	public, protected []route
	auth              gwruntime.Handler
	Setup, Actions    Dispatch
}

type route struct {
	method   string
	segments []string
	admin    bool
	handler  gwruntime.Handler
}

// Public registers a route before authentication. A :name captures one segment,
// and a final :name{.+} captures the entire nonempty suffix. Both are decoded
// into r.PathValue(name).
func (m *Mux) Public(method, path string, h gwruntime.Handler) {
	m.public = append(m.public, route{method, strings.Split(path, "/"), false, h})
}
func (m *Mux) Auth(method, path string, h gwruntime.Handler) {
	m.protected = append(m.protected, route{method, strings.Split(path, "/"), false, h})
}
func (m *Mux) Admin(method, path string, h gwruntime.Handler) {
	m.protected = append(m.protected, route{method, strings.Split(path, "/"), true, h})
}

func (rt route) match(method string, parts []string) bool {
	if rt.method != method && rt.method != "ALL" {
		return false
	}
	for i, s := range rt.segments {
		if s == "*" {
			return true
		}
		if i >= len(parts) {
			return false
		}
		if strings.HasPrefix(s, ":") {
			if i == len(rt.segments)-1 && strings.HasSuffix(s, "{.+}") {
				if parts[i] == "" && i+1 >= len(parts) {
					return false
				}
				for _, part := range parts[i:] {
					if strings.ContainsAny(part, "\n\r\u2028\u2029") {
						return false
					}
				}
				return true
			}
			if parts[i] == "" {
				return false
			}
		} else if parts[i] != s {
			return false
		}
	}
	return len(parts) == len(rt.segments)
}

func find(routes []route, r *http.Request, path string) *route {
	method := r.Method
	if method == http.MethodHead {
		method = http.MethodGet
	}
	parts := strings.Split(path, "/")
	rawParts := strings.Split(r.URL.EscapedPath(), "/")
	for i := range routes {
		rt := &routes[i]
		if !rt.match(method, parts) {
			continue
		}
		for index, s := range rt.segments {
			if name, ok := strings.CutPrefix(s, ":"); ok {
				raw := rawParts[index]
				if key, rest := strings.CutSuffix(name, "{.+}"); rest {
					name = key
					raw = strings.Join(rawParts[index:], "/")
				}
				r.SetPathValue(name, gwruntime.DecodePathParameter(raw))
			}
		}
		return rt
	}
	return nil
}

func (m *Mux) OnError(w http.ResponseWriter, r *http.Request, err error) error {
	var invalid *zodx.RequestError
	if errors.As(err, &invalid) {
		return gwruntime.WriteError(w, r, invalid.Status, invalid.Message)
	}
	if m.opts.LogError != nil {
		m.opts.LogError(err)
	}
	return gwruntime.InternalErrorResponse(w, r, err)
}

func adminOnly(w http.ResponseWriter, r *http.Request, next gwruntime.Handler) error {
	user, err := gwruntime.UserFromContext(r.Context())
	if err != nil {
		return err
	}
	if !user.IsAdmin {
		return gwruntime.WriteError(w, r, 403, "Admin privileges required")
	}
	return next(w, r)
}

func inGroup(path, base string) bool { return path == base || strings.HasPrefix(path, base+"/") }

func (m *Mux) authenticated(w http.ResponseWriter, r *http.Request) error {
	path := gwruntime.RequestPath(r)
	if m.Actions != nil {
		if handled, err := m.Actions(w, r); handled || err != nil {
			return err
		}
	}
	rt := find(m.protected, r, path)
	if rt == nil {
		if inGroup(path, "/api") {
			return adminOnly(w, r, m.opts.Fallback)
		}
		return m.opts.Fallback(w, r)
	}
	if rt.admin {
		return adminOnly(w, r, rt.handler)
	}
	return rt.handler(w, r)
}

func (m *Mux) dispatch(w http.ResponseWriter, r *http.Request) error {
	path := gwruntime.RequestPath(r)
	if rt := find(m.public, r, path); rt != nil {
		return rt.handler(w, r)
	}
	if inGroup(path, "/api") || inGroup(path, "/auth") {
		return m.auth(w, r)
	}
	return m.opts.Fallback(w, r)
}
