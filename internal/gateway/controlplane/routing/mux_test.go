package routing_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/routing"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestPathValue(t *testing.T) {
	t.Parallel()
	mux := routing.New(routing.Options{Output: func(string) {}})
	echo := func(w http.ResponseWriter, r *http.Request) error {
		_, err := io.WriteString(w, r.PathValue("modelAction"))
		return err
	}
	mux.Public("GET", "/v1/models/:modelAction{.+}", echo)
	mux.Public("GET", "/single/:modelAction", echo)
	mux.Public("GET", "/api/upstreams/:modelAction", echo)
	for _, test := range []struct {
		path   string
		status int
		body   string
	}{
		{"/v1/models/a/b%2Fc%3Aaction", 200, "a/b/c:action"},
		{"/v1/m%6Fdels/a%20b/%E4%B8%AD", 200, "a b/中"},
		{"/v1/models/", 404, "404 Not Found"},
		{"/v1/models//", 200, "/"},
		{"/v1/models/a%0Ab", 404, "404 Not Found"},
		{"/v1/models/a%0Db", 404, "404 Not Found"},
		{"/v1/models/a%E2%80%A8b", 404, "404 Not Found"},
		{"/single/a%2Fb", 200, "a/b"},
		{"/other/%2e%2e/single/a%2Fb", 200, "a/b"},
		{"/single/./abc", 200, "abc"},
		{"/single/a/b", 404, "404 Not Found"},
		{"/single/%FF", 200, "%FF"},
		{"/api/upstreams/a%252Fb", 200, "a%2Fb"},
		{"/api/upstreams/%25%32%46", 200, "%2F"},
		{"/api/upstreams/a%FFz%2F", 200, "a%FFz/"},
	} {
		r := httptest.NewRequest("GET", test.path, nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != test.status || w.Body.String() != test.body {
			t.Errorf("%s: got %d %q, want %d %q", test.path, w.Code, w.Body.String(), test.status, test.body)
		}
	}
}

type invalidCause struct{}

func (invalidCause) Error() string           { return "invalid cause" }
func (invalidCause) CauseValue() jsonx.Value { return make(chan int) }

func TestUnencodableErrorStatus(t *testing.T) {
	mux := routing.New(routing.Options{Output: func(string) {}})
	mux.Public("GET", "/failure", func(http.ResponseWriter, *http.Request) error { return invalidCause{} })
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/failure", nil))
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status %d, body %q", w.Code, w.Body)
	}
}
