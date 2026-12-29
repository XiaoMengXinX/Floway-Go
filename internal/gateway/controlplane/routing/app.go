package routing

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	gwruntime "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

func New(opts Options) *Mux {
	if opts.Now == nil {
		opts.Now = func() int64 { return time.Now().UnixMilli() }
	}
	if opts.Output == nil {
		opts.Output = func(line string) { fmt.Println(line) }
		if _, ok := os.LookupEnv("NO_COLOR"); ok {
			opts.NoColor = true
		}
	}
	if opts.Fallback == nil {
		opts.Fallback = NotFound
	}
	m := &Mux{opts: opts}
	m.auth = gwruntime.ControlPlaneAuthMiddleware(opts.Repo, m.authenticated)
	m.Public("GET", "/api/health", func(w http.ResponseWriter, r *http.Request) error {
		return gwruntime.WriteJSON(w, r, 200, jsonx.NewObject(jsonx.M("status", "ok"), jsonx.M("service", "floway")))
	})
	m.Public("GET", "/favicon.ico", func(w http.ResponseWriter, r *http.Request) error { w.WriteHeader(204); return nil })
	m.Auth("GET", "/api/runtime-info", func(w http.ResponseWriter, r *http.Request) error {
		info := gwruntime.GetRuntimeInfo()
		return gwruntime.WriteJSON(w, r, 200, jsonx.NewObject(jsonx.M("kind", info.Kind), jsonx.M("runtimeLocation", info.RuntimeLocation)))
	})
	return m
}

func NotFound(w http.ResponseWriter, r *http.Request) error {
	w.Header().Set("Content-Type", "text/plain; charset=UTF-8")
	w.WriteHeader(404)
	_, err := io.WriteString(w, "404 Not Found")
	return err
}

func cors(w http.ResponseWriter, r *http.Request) bool {
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", "*")
	if r.Method != http.MethodOptions {
		return false
	}
	h.Set("Access-Control-Allow-Methods", "GET,HEAD,PUT,POST,DELETE,PATCH,QUERY")
	if raw := strings.Join(r.Header.Values("Access-Control-Request-Headers"), ","); raw != "" {
		names := strings.Split(raw, ",")
		for i, name := range names {
			names[i] = jsonx.Trim(name)
		}
		h.Set("Access-Control-Allow-Headers", strings.Join(names, ","))
		h.Set("Vary", "Access-Control-Request-Headers")
	}
	w.WriteHeader(204)
	return true
}

func elapsed(ms int64) string {
	unit := "ms"
	if ms >= 1000 {
		ms = (ms + 500) / 1000
		unit = "s"
	}
	s := strconv.FormatInt(ms, 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s + unit
}

func statusText(status int, noColor bool) string {
	s := strconv.Itoa(status)
	if !noColor {
		color := map[int]string{2: "32", 3: "36", 4: "33", 5: "31"}[status/100]
		if color != "" {
			s = "\x1b[" + color + "m" + s + "\x1b[0m"
		}
	}
	return s
}

type response struct {
	http.ResponseWriter
	head        bool
	corsEnabled bool
	started     func(int)
}

func (w *response) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *response) WriteHeader(status int) {
	if w.corsEnabled {
		w.ResponseWriter.Header().Set("Access-Control-Allow-Origin", "*")
	}
	if w.started != nil {
		w.started(status)
		w.started = nil
	}
	w.ResponseWriter.WriteHeader(status)
}
func (w *response) Write(p []byte) (int, error) {
	if w.started != nil {
		w.WriteHeader(200)
	}
	if w.head {
		return len(p), nil
	}
	return w.ResponseWriter.Write(p)
}
func (w *response) Flush() {
	if w.started != nil {
		w.WriteHeader(200)
	}
	_ = http.NewResponseController(w.ResponseWriter).Flush()
}

// Parse dot segments before any middleware, including the public setup routes.
// Escaped slashes remain within their original segments.
func normalizePath(r *http.Request) *http.Request {
	if !strings.Contains(r.URL.Path, "/.") {
		return r
	}
	path := r.URL.EscapedPath()
	normalized, _ := weburl.Parse("http://localhost" + path)
	raw := normalized.Pathname()
	if raw == path {
		return r
	}
	u := *r.URL
	u.RawPath = raw
	u.Path, _ = url.PathUnescape(raw)
	req := r.WithContext(r.Context())
	req.URL = &u
	return req
}

func (m *Mux) ServeHTTP(dst http.ResponseWriter, r *http.Request) {
	r = normalizePath(r)
	w := &response{ResponseWriter: dst, head: r.Method == http.MethodHead}
	if m.Setup != nil {
		handled, err := m.Setup(w, r)
		if err != nil {
			m.OnError(w, r, err)
			return
		}
		if handled {
			return
		}
	}
	line := r.Method + " " + r.URL.RequestURI()
	m.opts.Output("<-- " + line)
	start := m.opts.Now()
	// A streaming handler may remain active long after headers are sent.
	w.started = func(status int) {
		m.opts.Output("--> " + line + " " + statusText(status, m.opts.NoColor) + " " + elapsed(m.opts.Now()-start))
	}
	if cors(w, r) {
		return
	}
	w.corsEnabled = true
	if err := m.dispatch(w, r); err != nil && w.started != nil {
		m.OnError(w, r, err)
	}
	if w.started != nil {
		w.WriteHeader(200)
	}
}
