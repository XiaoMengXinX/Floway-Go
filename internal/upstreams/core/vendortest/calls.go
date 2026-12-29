package vendortest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	tv "github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type Fixture struct {
	mu                         sync.Mutex
	rows                       *j.Object
	saveFailure, metricFailure string
	exchanges                  []*j.Object
	requests, trace, logs      *j.Array
	expect                     *j.Object
	t                          *testing.T
}

func fixture(c *tv.Case) *Fixture {
	rows, _ := c.Field("upstreams").(*j.Object)
	return &Fixture{rows: rows.ShallowCopy(), saveFailure: Text(c.Raw, "saveStateError"), metricFailure: Text(c.Raw, "metricError")}
}

func (f *Fixture) Repo() *core.RuntimeRepo { return &core.RuntimeRepo{Upstreams: f, Metrics: f} }
func (f *Fixture) Warn(args ...any)        { f.logs.Append(j.NewArray(args...)) }
func (f *Fixture) record(fields ...any)    { f.trace.Append(j.NewArray(fields...)) }
func (f *Fixture) GetByID(_ context.Context, id string) (*core.VersionedUpstream, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("repo.getUpstream", id)
	row, ok := f.rows.Object(id)
	if !ok {
		return nil, nil
	}
	return &core.VersionedUpstream{UpstreamRecord: *Record(row), Version: int64(Float(row, "version"))}, nil
}

func (f *Fixture) SaveState(_ context.Context, id string, mutate func(any, int64) (any, error)) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.saveFailure != "" {
		return errors.New(f.saveFailure)
	}
	row, ok := f.rows.Object(id)
	if !ok {
		return &s.UpstreamGoneError{UpstreamID: id}
	}
	state := row.Field("state")
	next, err := mutate(state, int64(Float(row, "version")))
	if err != nil || state == next {
		return err
	}
	row.Set("state", next)
	f.record("repo.saveState", id, next)
	return nil
}

func (f *Fixture) Record(_ context.Context, id string, m s.MetricSample) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("repo.metric", id, m.Name, m.Labels, j.Float(m.Value), j.Float(m.Timestamp))
	if f.metricFailure != "" {
		return errors.New(f.metricFailure)
	}
	return nil
}

func (f *Fixture) ScheduledTask() core.ScheduledTask {
	return core.ScheduledTask{Repo: f.Repo(), Fetcher: func(context.Context, *s.UpstreamRecord) (httpx.Fetcher, error) {
		f.record("fetcher")
		return f.Fetch, nil
	}}
}

func Lines(o *j.Object) []httpx.HeaderLine {
	var lines []httpx.HeaderLine
	for _, item := range Array(o, "headers").All() {
		pair := item.(*j.Array)
		lines = append(lines, httpx.HeaderLine{Name: pair.At(0).(string), Value: pair.At(1).(string)})
	}
	return lines
}

type body struct {
	*strings.Reader
	cancel func()
}

func (b *body) Close() error {
	if b.Len() != 0 {
		b.cancel()
	}
	return nil
}

func (f *Fixture) take(url string, request *j.Object) *j.Object {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests.Append(request)
	f.record("http.request", url)
	for i, x := range f.exchanges {
		if x == nil || Text(x, "url") != url {
			continue
		}
		// Concurrent show requests have a single URL. Match the tag in the request
		// to the exchange at its position in the catalog.
		if strings.HasSuffix(url, "/api/show") {
			want := Array(f.expect, "requests").At(i).(*j.Object)
			if !j.Equal(request.Field("body"), want.Field("body")) {
				continue
			}
		}
		f.exchanges[i] = nil
		for key, value := range Obj(x, "reconfigure").All() {
			f.rows.Set(key, value)
		}
		return x
	}
	f.t.Errorf("unexpected request %s", url)
	return nil
}

func (f *Fixture) Fetch(ctx context.Context, url string, init httpx.FetchInit) (*httpx.Response, error) {
	req := j.NewObject(j.M("url", url), j.M("method", init.Method), j.M("headers", coretest.Value(init.Headers)))
	if init.Body != nil {
		r, err := init.Body.Open(ctx)
		if err != nil {
			return nil, err
		}
		b, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			return nil, err
		}
		req.Set("body", coretest.Value(b))
	}
	x := f.take(url, req)
	if x == nil {
		return nil, errors.New("unexpected request")
	}
	time.Sleep(time.Duration(Float(x, "advanceMs")) * time.Millisecond)
	if e, ok := x.Object("error"); ok {
		msg := Text(e, "message")
		switch Text(e, "type") {
		case "transport":
			return nil, httpx.NewTransportError(errors.New(msg))
		case "nonError":
			return nil, &p.Thrown{Value: msg}
		}
		return nil, errors.New(msg)
	}
	raw := Obj(x, "response")
	response := &httpx.Response{Status: int(Float(raw, "status")), Headers: httpx.NewHeaders(Lines(raw))}
	if parts, ok := raw.Array("body"); ok {
		var text strings.Builder
		for _, v := range parts.All() {
			text.WriteString(v.(string))
		}
		response.Body = &body{strings.NewReader(text.String()), func() { f.mu.Lock(); defer f.mu.Unlock(); f.record("http.cancelBody", url, nil) }}
	}
	return response, nil
}

func (f *Fixture) start(t *testing.T, step *j.Object) {
	f.t = t
	f.expect = Obj(step, "expect")
	f.requests = j.NewArray()
	f.trace = j.NewArray()
	f.logs = j.NewArray()
	ms, ok := j.ReadSafeInteger(step.Field("nowMs"))
	if !ok {
		ms = 1800000000000
	}
	time.Sleep(time.Until(time.UnixMilli(ms)))
	list := Array(step, "exchanges")
	f.exchanges = make([]*j.Object, list.Len())
	// Kimi's two fetches see the same clock after the usage exchange advances it.
	var advance any
	for i, value := range list.All() {
		x := value.(*j.Object).ShallowCopy()
		if strings.HasSuffix(Text(x, "url"), "/usages") {
			advance = x.Field("advanceMs")
		}
		if advance != nil && strings.HasSuffix(Text(x, "url"), "/me") {
			x.Set("advanceMs", advance)
		}
		f.exchanges[i] = x
	}
}

func errorValue(err error) *j.Object {
	if e, ok := err.(*p.Thrown); ok {
		return j.NewObject(j.M("thrown", e.Value))
	}
	o := j.NewObject(j.M("name", tv.ErrorName(err)), j.M("message", err.Error()))
	switch e := err.(type) {
	case *core.ModelsUnavailableError:
		o.Set("displayResponse", coretest.Value(e.DisplayResponse))
		o.Set("httpResponse", coretest.Value(e.HTTPResponse))
	case *httpx.AggregateError:
		list := j.NewArray()
		for _, failure := range e.Errors {
			list.Append(errorValue(failure))
		}
		o.Set("errors", list)
	}
	if cause := errors.Unwrap(err); cause != nil {
		o.Set("cause", errorValue(cause))
	}
	return o
}

func compareSet(t *testing.T, key string, want, got *j.Array) {
	remaining := slices.Clone(got.Items())
	for _, v := range want.All() {
		i := slices.IndexFunc(remaining, func(item any) bool { return tv.Diff(v, item) == "" })
		if i < 0 {
			t.Errorf("%s: missing %v, remaining %v", key, coreText(v), coreText(j.NewArray(remaining...)))
			return
		}
		remaining = slices.Delete(remaining, i, i+1)
	}
	if len(remaining) > 0 {
		t.Errorf("extra %s: %s", key, coreText(j.NewArray(remaining...)))
	}
}

func coreText(v any) string { b, _ := j.Encode(v); return string(b) }
func traceGroups(trace *j.Array) (ordered, concurrent *j.Array) {
	ordered, concurrent = j.NewArray(), j.NewArray()
	var last *j.Array
	for _, v := range trace.All() {
		event := v.(*j.Array)
		switch event.At(0) {
		case "http.request", "http.cancelBody":
			concurrent.Append(event)
		case "repo.saveState":
			if last != nil {
				concurrent.Append(j.NewArray(last.At(0), last.At(1)))
			}
			last = event
		default:
			ordered.Append(event)
		}
	}
	if last != nil {
		concurrent.Append(last)
	}
	return
}

func (f *Fixture) check(t *testing.T) {
	synctest.Wait()
	for _, x := range f.exchanges {
		if x != nil {
			t.Errorf("unused exchange %s", Text(x, "url"))
		}
	}
	compareSet(t, "requests", Array(f.expect, "requests"), f.requests)
	compareSet(t, "logs", Array(f.expect, "logs"), f.logs)
	if len(f.exchanges) <= 1 {
		if diff := tv.Diff(Array(f.expect, "trace"), f.trace); diff != "" {
			t.Errorf("trace: %s", diff)
		}
		return
	}
	want, events := traceGroups(Array(f.expect, "trace"))
	got, actual := traceGroups(f.trace)
	if diff := tv.Diff(want, got); diff != "" {
		t.Error("trace", diff)
	}
	compareSet(t, "concurrent trace", events, actual)
}

func (f *Fixture) final(c *tv.Case) {
	states := j.NewObject()
	for id, row := range f.rows.All() {
		states.Set(id, row.(*j.Object).Field("state"))
	}
	c.Diff("finalStates", c.Raw.Field("finalStates"), states)
}

type Invoke func(context.Context, *Fixture, string, *j.Object) (any, error)

func Calls(invoke Invoke) func(*tv.Case) {
	return func(c *tv.Case) {
		f := fixture(c)
		for i, raw := range Array(c.Raw, "steps").All() {
			step := raw.(*j.Object)
			synctest.Test(c.TB.(*testing.T), func(t *testing.T) {
				f.start(t, step)
				ctx := t.Context()
				if step.Field("abort") == "start" {
					var cancel context.CancelCauseFunc
					ctx, cancel = context.WithCancelCause(ctx)
					cancel(errors.New("client gone"))
				}
				got, err := invoke(ctx, f, Text(step, "call"), Obj(step, "input"))
				label := fmt.Sprintf("step %d", i)
				if err != nil {
					if diff := tv.Diff(c.Expect(f.expect.Field("error")), tv.AnyOrder(errorValue(err))); diff != "" {
						t.Errorf("%s: %v (%s)", label, diff, coreText(errorValue(err)))
					}
				} else if f.expect.Has("error") {
					t.Errorf("%s: expected error %s", label, coreText(f.expect.Field("error")))
				} else if diff := tv.Diff(c.Expect(f.expect.Field("result")), got); diff != "" {
					t.Errorf("%s: %s", label, diff)
				}
				f.check(t)
			})
		}
		f.final(c)
	}
}

func Version(input *j.Object) *int64 {
	if v, ok := j.ReadSafeInteger(input.Field("expectedVersion")); ok {
		return &v
	}
	return nil
}
