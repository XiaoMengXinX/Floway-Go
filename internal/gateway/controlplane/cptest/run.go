package cptest

import (
	"bytes"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

func (s *Scenario) body(v j.Value, json bool) []byte {
	value := s.c.Decode(v)
	if !json {
		switch x := value.(type) {
		case []byte:
			return x
		case string:
			return []byte(x)
		}
	}
	data, err := j.Encode(value)
	if err != nil {
		s.c.Fatal(err)
	}
	return data
}

var invalidEscape = regexp.MustCompile(`%([^0-9a-fA-F]|[0-9a-fA-F]([^0-9a-fA-F]|$)|$)`)

func (s *Scenario) request(step *j.Object) *http.Request {
	path, _ := step.String("path")
	u, err := weburl.Parse("http://gw.test" + path)
	if err != nil {
		s.c.Fatal(err)
	}
	method, _ := step.String("method")
	var body io.Reader
	h := http.Header{}
	add := func(lines *j.Array) {
		for _, entry := range lines.All() {
			pair := entry.(*j.Array)
			h.Add(pair.At(0).(string), strings.TrimSpace(pair.At(1).(string)))
		}
	}
	if actor, ok := step.String("as"); ok {
		add(s.actors.Field(actor).(*j.Array))
	}
	if raw, ok := step.Get("json"); ok {
		body = bytes.NewReader(s.body(raw, true))
		h.Add("Content-Type", "application/json")
	} else if raw, ok := step.Get("body"); ok {
		body = bytes.NewReader(s.body(raw, false))
	}
	headers, _ := step.Array("headers")
	add(headers)
	if body != nil && h.Values("Content-Type") == nil {
		h.Set("Content-Type", "text/plain;charset=UTF-8")
	}
	target := u.Origin() + invalidEscape.ReplaceAllString(u.Pathname(), "%25$1") + u.Search()
	r := httptest.NewRequestWithContext(s.c.Context(), method, target, body)
	r.Header = h
	return r
}

var stackFrames = regexp.MustCompile(`(?m)(?:\n +at [^\n]*)+`)
var stackField = regexp.MustCompile(`"stack":"(?:[^"\\]|\\.)*"`)

func (s *Scenario) response(step *j.Object) *j.Object {
	req := s.request(step)
	var result *http.Response
	if stream, ok := step.Array("stream"); ok {
		if s.Stream == nil {
			s.c.Fatal("stream scenario requires a stream driver")
		}
		result = s.Stream(s.Mux, req, stream)
	} else {
		w := httptest.NewRecorder()
		s.Mux.ServeHTTP(w, req)
		result = w.Result()
	}
	defer result.Body.Close()
	headers := j.NewArray()
	for _, key := range slices.SortedFunc(maps.Keys(result.Header), func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) }) {
		headers.Append(j.NewArray(strings.ToLower(key), strings.Join(result.Header[key], ", ")))
	}
	response := j.NewObject(j.M("status", j.Int(int64(result.StatusCode))), j.M("headers", headers))
	data, err := io.ReadAll(result.Body)
	if err != nil {
		s.c.Fatal(err)
	}
	if len(data) > 0 {
		if utf8.Valid(data) {
			response.Set("body", s.normalize(stackField.ReplaceAllString(string(data), `"stack":"<stack>"`)))
		} else {
			response.Set("body", data)
		}
	}
	return response
}

func (s *Scenario) check(step *j.Object, label string) {
	for len(s.background) > 0 {
		fn := s.background[0]
		s.background = s.background[1:]
		fn()
	}
	if len(s.exchanges)+len(s.random)+len(s.uuids) != 0 {
		s.c.Errorf("%s: unused exchanges=%d random=%d uuids=%d", label, len(s.exchanges), len(s.random), len(s.uuids))
	}
	for _, args := range s.logs.All() {
		values := args.(*j.Array)
		for i, v := range values.All() {
			if text, ok := v.(string); ok {
				values.Set(i, s.normalize(stackFrames.ReplaceAllString(text, "\n<stack>")))
			}
		}
	}
	for key, actual := range map[string]*j.Array{"trace": s.trace, "logs": s.logs, "output": s.output} {
		expected, ok := step.Array(key)
		if !ok {
			expected = j.NewArray()
		}
		s.c.Diff(label+" "+key, expected, actual)
	}
}

// Run dispatches all steps through the registered handlers and compares the
// wire responses, side effects, traces, logs and deterministic input consumption.
func (s *Scenario) Run(c *testvec.Case) {
	c.Helper()
	tables := s.tables()
	before := s.snapshot(tables)
	steps := c.Raw.Field("steps").(*j.Array)
	for i, v := range steps.All() {
		step := v.(*j.Object)
		label := fmt.Sprintf("step %d %v", i, step.Field("path"))
		s.reset(step)
		if overlay, ok := step.Get("overlay"); ok {
			if err := s.Overlay(overlay); err != nil {
				c.Fatal(err)
			}
		}
		c.Diff(label+" response", step.Field("response"), s.response(step))
		s.check(step, label)
		after := s.snapshot(tables)
		expected, ok := step.Object("after")
		if !ok {
			expected = j.NewObject()
		}
		c.Diff(label+" after", expected, testvec.AnyOrder(s.changes(before, after)))
		before = after
	}
}

// CheckAfter returns a check to run after a function vector mutates the database.
// Capture the initial state with defer s.CheckAfter()() before invoking the function.
func (s *Scenario) CheckAfter() func() {
	tables := s.tables()
	before := s.snapshot(tables)
	return func() {
		s.check(s.c.Raw, "function")
		expected, ok := s.c.Raw.Object("after")
		if !ok {
			expected = j.NewObject()
		}
		s.c.Diff("after", expected, testvec.AnyOrder(s.changes(before, s.snapshot(tables))))
	}
}
