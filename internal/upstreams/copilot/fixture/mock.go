package fixture

import (
	"context"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	tv "github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	ct "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	v "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/vendortest"
)

// Mock supplies ordered HTTP exchanges, storage and metric observations.
type Mock struct {
	Row, Step    *j.Object
	Trace, Waits *j.Array
	Control      bool
	Cancel       context.CancelCauseFunc
	index        int
	last         time.Time
}

func (m *Mock) Begin(step *j.Object) {
	m.Step = step
	m.Trace = j.NewArray()
	m.Waits = j.NewArray()
	m.index = 0
	m.last = time.Time{}
	ms, ok := j.ReadSafeInteger(step.Field("nowMs"))
	if !ok {
		ms = 1800000000000
	}
	time.Sleep(time.Until(time.UnixMilli(ms)))
	if step.Field("remove") == true {
		m.Row = nil
	}
	if changes, ok := step.Object("set"); ok {
		m.Row.Assign(changes)
	}
}

func (m *Mock) Event(fields ...any)     { m.Trace.Append(j.NewArray(fields...)) }
func (m *Mock) Repo() *core.RuntimeRepo { return &core.RuntimeRepo{Upstreams: m, Metrics: m} }
func (m *Mock) GetByID(_ context.Context, id string) (*core.VersionedUpstream, error) {
	m.Event("repo.getUpstream", id)
	if m.Row == nil {
		return nil, nil
	}
	r := v.Record(m.Row)
	r.UpdatedAt = v.Text(m.Row, "updatedAt")
	r.CreatedAt = v.Text(m.Row, "createdAt")
	r.Hue = v.Float(m.Row, "hue")
	r.SortOrder = v.Float(m.Row, "sortOrder")
	for _, x := range v.Array(m.Row, "proxyFallbackList").All() {
		r.ProxyFallbackList = append(r.ProxyFallbackList, s.ProxyFallbackEntry{ID: v.Text(x.(*j.Object), "id")})
	}
	return &core.VersionedUpstream{UpstreamRecord: *r, Version: int64(v.Float(m.Row, "version"))}, nil
}

func (m *Mock) SaveState(_ context.Context, id string, mutate func(any, int64) (any, error)) error {
	if m.Step.Field("failSave") == true {
		m.Event("repo.saveState", id, "failed")
		return errors.New("storage down")
	}
	old := m.Row.Field("state")
	next, err := mutate(old, int64(v.Float(m.Row, "version")))
	if err != nil {
		return err
	}
	if old == next {
		m.Event("repo.saveState", id, "unchanged")
	} else {
		m.Row.Set("state", next)
		m.Event("repo.saveState", id, next)
	}
	return nil
}

func (m *Mock) Record(_ context.Context, id string, sample s.MetricSample) error {
	if m.Control {
		m.Event("metrics.record", j.NewObject(j.M("upstreamId", id), j.M("name", sample.Name), j.M("labels", sample.Labels), j.M("value", j.Float(sample.Value)), j.M("timestamp", j.Float(sample.Timestamp))))
	} else {
		m.Event("repo.metric", id, sample.Name, sample.Labels, j.Float(sample.Value), j.Float(sample.Timestamp))
	}
	if m.Step.Field("failMetric") == true {
		return errors.New("metrics down")
	}
	return nil
}

func (m *Mock) RecordAsync(ctx context.Context, id string, sample s.MetricSample, done func(error)) {
	done(m.Record(ctx, id, sample))
}

func (m *Mock) Fetch(ctx context.Context, url string, init httpx.FetchInit) (*httpx.Response, error) {
	req := j.NewObject(j.M("method", init.Method), j.M("url", url), j.M("headers", ct.Value(init.Headers)))
	if init.Body != nil {
		b, err := httpx.ReadReplayableBody(ctx, init.Body)
		if err != nil {
			return nil, err
		}
		req.Set("body", string(b))
	}
	if init.Redirect == httpx.RedirectManual {
		req.Set("redirect", "manual")
	}
	m.Event("http", req)
	if !m.last.IsZero() && time.Since(m.last) > 0 {
		m.Waits.Append(j.Int(time.Since(m.last).Milliseconds()))
	}
	m.last = time.Now()
	ex := v.Array(m.Step, "exchanges")
	if m.index >= ex.Len() {
		return nil, errors.New("unexpected fetch")
	}
	x := ex.At(m.index).(*j.Object)
	m.index++
	if diff, ok := x.Object("rowDuring"); ok {
		m.Row.Assign(diff)
	}
	if x.Field("abort") == true {
		m.Cancel(errors.New("client gone"))
	}
	if e, ok := x.Object("error"); ok {
		err := errors.New(v.Text(e, "message"))
		if e.Field("type") == "transport" {
			return nil, httpx.NewTransportError(err)
		}
		return nil, err
	}
	raw := v.Obj(x, "response")
	h := httpx.NewHeaders(v.Lines(raw))
	if !raw.Has("headers") {
		h.Set("content-type", "application/json")
	}
	r := &httpx.Response{Status: int(v.Float(raw, "status")), Headers: h}
	if b := raw.Field("body"); b != nil {
		str, ok := b.(string)
		if !ok {
			str = common.JSONText(b)
		}
		r.Body = io.NopCloser(strings.NewReader(str))
	}
	return r, nil
}

func (m *Mock) Check(c *tv.Case) {
	c.Helper()
	if n := v.Array(m.Step, "exchanges").Len(); m.index != n {
		c.Errorf("used %d of %d exchanges", m.index, n)
	}
	copy := *c
	copy.Raw = j.NewObject(j.M("result", v.Array(m.Step, "trace")))
	ct.Check(&copy, m.Trace, nil)
	if waits, ok := m.Step.Array("waits"); ok {
		c.Diff("waits", waits, m.Waits)
	} else if m.Waits.Len() != 0 {
		c.Error("unexpected retry waits", m.Waits)
	}
}
