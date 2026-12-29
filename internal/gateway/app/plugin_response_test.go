package app_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/hosts"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

type pluginChunkRecorder struct {
	*httptest.ResponseRecorder
	cancel    context.CancelFunc
	remaining int64
	chunks    *jsonx.Array
}

func (w *pluginChunkRecorder) Write(p []byte) (int, error) {
	if w.remaining == 0 {
		return 0, context.Canceled
	}
	n, err := w.ResponseRecorder.Write(p)
	if n > 0 {
		w.chunks.Append(string(p[:n]))
		w.remaining--
		if w.remaining == 0 {
			w.cancel()
		}
	}
	return n, err
}

func (w *pluginChunkRecorder) WriteString(s string) (int, error) { return w.Write([]byte(s)) }

func checkPluginResponse(c *testvec.Case, step *jsonx.Object, handler http.Handler, req *http.Request) {
	c.Helper()
	ctx, cancel := context.WithCancel(req.Context())
	defer cancel()
	rec := httptest.NewRecorder()
	var writer http.ResponseWriter = rec
	var stream *pluginChunkRecorder
	if n, ok := jsonx.ReadSafeInteger(step.Field("abortAfter")); ok {
		stream = &pluginChunkRecorder{rec, cancel, n, jsonx.NewArray()}
		writer = stream
		if n == 0 {
			cancel()
		}
	}
	handler.ServeHTTP(writer, req.WithContext(ctx))
	res := rec.Result()
	defer res.Body.Close()
	want, _ := step.Object("response")
	got := jsonx.NewObject(jsonx.M("status", jsonx.Int(int64(res.StatusCode))))
	if want.Field("status") != got.Field("status") {
		c.Logf("HTTP %d: %.500s", res.StatusCode, rec.Body.String())
	}
	label := req.Method + " " + req.URL.RequestURI() + " response"
	if fields, ok := want.Object("body"); step.Has("install") && ok && !want.Has("headers") {
		value, err := jsonx.Parse(rec.Body.String())
		body, ok := value.(*jsonx.Object)
		if !ok {
			c.Errorf("%s: expected JSON object, got %q (%v)", label, rec.Body.String(), err)
			return
		}
		selected := jsonx.NewObject()
		for key := range fields.All() {
			if v, exists := body.Get(key); exists {
				selected.Set(key, v)
			}
		}
		got.Set("body", selected)
		c.Diff(label, want, got)
		return
	}
	headers := jsonx.NewArray()
	for _, h := range hosts.WebHeaderPairs(res.Header) {
		headers.Append(jsonx.NewArray(h.Name, h.Value))
	}
	got.Set("headers", headers)
	if stream != nil {
		expected, _ := want.Array("chunks")
		for i, v := range stream.chunks.All() {
			if i < expected.Len() {
				stream.chunks.Set(i, pluginResponseText(expected.At(i), v.(string)))
			}
		}
		if stream.remaining > 0 {
			stream.chunks.Append("<end>")
		}
		got.Set("chunks", stream.chunks)
	} else if rec.Body.Len() > 0 {
		if utf8.Valid(rec.Body.Bytes()) {
			got.Set("body", pluginResponseText(want.Field("body"), rec.Body.String()))
		} else {
			got.Set("body", rec.Body.Bytes())
		}
	}
	c.Diff(label, want, got)
}

// Match wire text directly to preserve JSON key order, escaping and SSE framing.
func pluginResponseText(expected any, actual string) string {
	want, ok := expected.(string)
	if !ok || !strings.Contains(want, "<") {
		return actual
	}
	// The base64 carrier includes a 12-byte IV, 16-byte tag and 2-byte trailer length.
	pattern := strings.NewReplacer(
		"<random>", `[A-Za-z0-9_-]+`,
		"<opaque>", `[A-Za-z0-9_+/-]{40,}={0,2}`,
		"<stack>", `(?:[^"\\\x00-\x1f]|\\(?:["\\/bfnrt]|u[[:xdigit:]]{4}))+`,
	).Replace(regexp.QuoteMeta(want))
	if regexp.MustCompile(`\A` + pattern + `\z`).MatchString(actual) {
		return want
	}
	return actual
}

func TestPluginResponseAbort(t *testing.T) {
	step, err := jsonx.Parse(`{"abortAfter":2,"response":{"status":200,"headers":[["content-type","text/event-stream"]],"chunks":["data: {\"id\":\"msg_<random>\"}\n\n","data: {\"stack\":\"<stack>\"}\n\n"]}}`)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/stream", nil)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {\"id\":\"msg_abc123\"}\n\n"))
		if r.Context().Err() != nil {
			t.Fatal("canceled before second chunk")
		}
		w.Write([]byte("data: {\"stack\":\"Error: \\\"x\\\"\\n    at f\"}\n\n"))
		if r.Context().Err() != context.Canceled || req.Context().Err() != nil {
			t.Fatal("expected only the handler context to be canceled")
		}
	})
	checkPluginResponse(&testvec.Case{TB: t}, step.(*jsonx.Object), handler, req)
}

func TestPluginResponseBytes(t *testing.T) {
	step, err := jsonx.Parse(`{"response":{"status":200,"headers":[["content-type","application/octet-stream"]],"body":{"$bytes":"AP8K"}}}`)
	if err != nil {
		t.Fatal(err)
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Write([]byte{0, 255, 10})
	})
	checkPluginResponse(&testvec.Case{TB: t}, step.(*jsonx.Object), handler, httptest.NewRequest(http.MethodGet, "/bytes", nil))
}
