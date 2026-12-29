package vertex_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
	vt "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/vendortest"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/vertex"
)

type tokenRepo struct {
	rows            *jsonx.Object
	saveError       string
	trace, requests *jsonx.Array
	exchanges       []*jsonx.Object
	pending         []chan struct{}
	parallel        bool
}

func (r *tokenRepo) event(values ...any) { r.trace.Append(jsonx.NewArray(values...)) }

// A JavaScript turn starts all callers before resolving the repository reads,
// and then starts all exchanges before resolving any of them.
func (r *tokenRepo) pause() {
	if r.parallel {
		ch := make(chan struct{})
		r.pending = append(r.pending, ch)
		<-ch
	}
}

func (r *tokenRepo) GetByID(_ context.Context, id string) (*core.VersionedUpstream, error) {
	r.event("repo.getUpstream", id)
	row, ok := r.rows.Object(id)
	if !ok {
		return nil, nil
	}
	record := &core.VersionedUpstream{UpstreamRecord: *vt.Record(row), Version: int64(vt.Float(row, "version"))}
	r.pause()
	return record, nil
}

func (r *tokenRepo) SaveState(_ context.Context, id string, mutate func(jsonx.Value, int64) (jsonx.Value, error)) error {
	if r.saveError != "" {
		return errors.New(r.saveError)
	}
	row, ok := r.rows.Object(id)
	if !ok {
		return nil
	}
	state := row.Field("state")
	updated, err := mutate(state, int64(vt.Float(row, "version")))
	if err != nil || updated == state {
		return err
	}
	row.Set("state", updated)
	r.event("repo.saveState", id, updated)
	return nil
}

func (r *tokenRepo) fetch(ctx context.Context, url string, init httpx.FetchInit) (*httpx.Response, error) {
	data, err := httpx.ReadReplayableBody(ctx, init.Body)
	if err != nil {
		return nil, err
	}
	r.requests.Append(jsonx.NewObject(jsonx.M("url", url), jsonx.M("method", init.Method), jsonx.M("headers", coretest.Value(init.Headers)), jsonx.M("body", data)))
	r.event("http.request", url)
	for i, x := range r.exchanges {
		if x == nil || x.Field("url") != url {
			continue
		}
		r.exchanges[i] = nil
		r.pause()
		time.Sleep(time.Duration(vt.Float(x, "advanceMs")) * time.Millisecond)
		r.rows.Assign(vt.Obj(x, "reconfigure"))
		if e, ok := x.Object("error"); ok {
			err := errors.New(vt.Text(e, "message"))
			if e.Field("type") == "transport" {
				return nil, httpx.NewTransportError(err)
			}
			return nil, err
		}
		res := vt.Obj(x, "response")
		response := &httpx.Response{Status: int(vt.Float(res, "status")), Headers: httpx.NewHeaders(vt.Lines(res))}
		if chunks, ok := res.Array("body"); ok {
			var buf bytes.Buffer
			for _, chunk := range chunks.All() {
				switch v := chunk.(type) {
				case string:
					buf.WriteString(v)
				case []byte:
					buf.Write(v)
				default:
					return nil, fmt.Errorf("unexpected chunk %T", v)
				}
			}
			response.Body = io.NopCloser(&buf)
		}
		return response, nil
	}
	return nil, fmt.Errorf("unexpected exchange: %s", url)
}

func errorValue(err error) *jsonx.Object {
	o := jsonx.NewObject(jsonx.M("name", testvec.ErrorName(err)), jsonx.M("message", err.Error()))
	if exchange, ok := err.(*vertex.TokenExchangeError); ok {
		o.Set("status", jsonx.Int(int64(exchange.Status)))
		o.Set("headers", coretest.Value(exchange.Headers.Lines()))
		o.Set("body", coretest.Value(exchange.Body))
	}
	if cause := errors.Unwrap(err); cause != nil {
		o.Set("cause", errorValue(cause))
	}
	return o
}

func (r *tokenRepo) invoke(ctx context.Context, step *jsonx.Object, last vertex.Lease) (vertex.Lease, *jsonx.Object) {
	input := vt.Obj(step, "input")
	id := vt.Text(input, "upstreamId")
	var err error
	var value any = jsonx.Undefined
	switch step.Field("call") {
	case "lease.invalidate":
		err = last.Invalidate(ctx)
	case "invalidateVertexAccessToken":
		err = vertex.InvalidateAccessToken(ctx, id, vt.Text(input, "rejectedToken"), r)
	case "acquireVertexAccessToken":
		credentials, e := vertex.ParseCredentials(vt.Text(input, "credentials"))
		if e != nil {
			return last, jsonx.NewObject(jsonx.M("error", errorValue(e)))
		}
		version, ok := jsonx.ReadSafeInteger(input.Field("version"))
		if !ok {
			version = 1
		}
		req := vertex.TokenRequest{UpstreamID: id, Version: version, Credentials: credentials, Repo: r, Fetcher: r.fetch, ForceRefresh: input.Field("forceRefresh") == true}
		if input.Field("detach") != false {
			req.Detach = func(work func()) error { go work(); return nil }
		}
		if input.Field("onPersistError") == true {
			req.OnPersistError = func(err error) { r.event("onPersistError", errorValue(err)) }
		}
		last, err = vertex.AcquireAccessToken(ctx, req)
		value = jsonx.NewObject(jsonx.M("token", last.Token), jsonx.M("freshlyMinted", last.FreshlyMinted))
	default:
		err = fmt.Errorf("unknown call %v", step.Field("call"))
	}
	result := jsonx.NewObject()
	if err != nil {
		result.Set("error", errorValue(err))
	} else {
		result.Define("result", value)
	}
	return last, result
}

func tokenCalls(c *testvec.Case) {
	rows, _ := c.Field("upstreams").(*jsonx.Object)
	repo := &tokenRepo{rows: rows.ShallowCopy(), saveError: vt.Text(c.Raw, "saveStateError")}
	var last vertex.Lease
	for index, v := range vt.Array(c.Raw, "steps").All() {
		raw := v.(*jsonx.Object)
		expect := vt.Obj(raw, "expect")
		step := raw.ShallowCopy()
		step.Delete("expect")
		step = c.Decode(step).(*jsonx.Object)
		synctest.Test(c.TB.(*testing.T), func(t *testing.T) {
			ms, ok := jsonx.ReadSafeInteger(step.Field("nowMs"))
			if !ok {
				ms = 1800000000000
			}
			time.Sleep(time.Until(time.UnixMilli(ms)))
			repo.trace, repo.requests = jsonx.NewArray(), jsonx.NewArray()
			repo.exchanges = nil
			for _, v := range vt.Array(step, "exchanges").All() {
				repo.exchanges = append(repo.exchanges, v.(*jsonx.Object))
			}
			ctx := t.Context()
			if step.Field("abort") == "start" {
				var cancel context.CancelCauseFunc
				ctx, cancel = context.WithCancelCause(ctx)
				cancel(errors.New("client gone"))
			}
			var logs bytes.Buffer
			if expect.Has("logs") {
				defer log.SetOutput(log.Writer())
				log.SetOutput(&logs)
			}
			check := func(key string, got any) {
				want := expect.Field(key)
				if key == "error" && vt.Text(vt.Obj(expect, "error"), "name") == "DataError" {
					e := want.(*jsonx.Object).ShallowCopy()
					e.Delete("cause")
					want = e
				}
				if diff := testvec.Diff(c.Expect(want), got); diff != "" {
					t.Errorf("step %d %s: %s", index, key, diff)
				}
			}
			n := int(vt.Float(step, "parallel"))
			repo.parallel = n > 0
			if repo.parallel {
				outcomes := make([]*jsonx.Object, n)
				for i := range n {
					go func() { _, outcomes[i] = repo.invoke(ctx, step, last) }()
					synctest.Wait()
				}
				for len(repo.pending) > 0 {
					resume := repo.pending[0]
					repo.pending = repo.pending[1:]
					close(resume)
					synctest.Wait()
				}
				check("results", outcomes)
			} else {
				var result *jsonx.Object
				last, result = repo.invoke(ctx, step, last)
				for key, v := range result.All() {
					check(key, v)
				}
			}
			synctest.Wait()
			for _, x := range repo.exchanges {
				if x != nil {
					t.Errorf("unused exchange %s", vt.Text(x, "url"))
				}
			}
			check("requests", repo.requests)
			check("trace", repo.trace)
			if entries, ok := expect.Array("logs"); ok {
				lines := strings.Split(strings.TrimSuffix(logs.String(), "\n"), "\n")
				if len(lines) != entries.Len() {
					t.Fatalf("got %d log messages, want %d", len(lines), entries.Len())
				}
				for i, e := range entries.All() {
					pair := e.(*jsonx.Array)
					message := vt.Text(vt.Obj(pair.At(1).(*jsonx.Object), "$error"), "message")
					if !strings.HasSuffix(lines[i], pair.At(0).(string)+" "+message) {
						t.Errorf("unexpected log %q", lines[i])
					}
				}
			}
		})
	}
	states := jsonx.NewObject()
	for id, row := range repo.rows.All() {
		states.Set(id, row.(*jsonx.Object).Field("state"))
	}
	c.Diff("finalStates", c.Raw.Field("finalStates"), states)
}
