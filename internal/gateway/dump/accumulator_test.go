package dump

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

type archiveMock struct {
	DumpStore
	DumpBroker
	c     *testvec.Case
	opts  *jsonx.Object
	trace *jsonx.Array
}

func (m *archiveMock) failure(key string) error {
	if msg, ok := m.opts.String(key); ok {
		return errors.New(msg)
	}
	return nil
}

type archiveSession struct {
	SpillSession
	mock *archiveMock
}

func (m *archiveMock) CreateSession(key, id string, startedAt int64) SpillSession {
	m.trace.Append(jsonx.NewArray("createSession", key, id, startedAt))
	return archiveSession{NewMemorySpillSession(), m}
}

type archiveWriter struct {
	SpillWriter
	mock *archiveMock
}

func (s archiveSession) NewRequestWriter(ct string) SpillWriter {
	s.mock.trace.Append(jsonx.NewArray("newRequestWriter", ct))
	return archiveWriter{s.SpillSession.NewRequestWriter(ct), s.mock}
}
func (w archiveWriter) Finish(ctx context.Context) (contracts.DumpBlobBody, error) {
	if err := w.mock.failure("captureFails"); err != nil {
		return contracts.DumpBlobBody{}, err
	}
	return w.SpillWriter.Finish(ctx)
}
func (s archiveSession) Discard(context.Context) error {
	s.mock.trace.Append(jsonx.NewArray("discard"))
	return nil
}

func (m *archiveMock) GetByID(_ context.Context, id string) (*repo.StoredUpstream, error) {
	m.trace.Append(jsonx.NewArray("upstreams.getById", id))
	row := obj(obj(m.opts, "upstreams"), id)
	if row == nil {
		return nil, nil
	}
	u := &repo.StoredUpstream{}
	u.ID, u.Name, u.Kind, u.Hue = str(row, "id"), str(row, "name"), str(row, "kind"), float64(num(row.Field("hue")))
	return u, nil
}

func responseValue(res contracts.StoredDumpResponse) *jsonx.Object {
	body := object("type", res.Body.Type)
	switch res.Body.Type {
	case "stream":
		body.Set("events", eventValues(res.Body.Events))
	case "bytes":
		body.Set("body", res.Body.Bytes)
	}
	return object("status", statusValue(res.Status), "headers", headerValues(res.Headers), "body", body)
}

func (m *archiveMock) Put(_ context.Context, key string, r contracts.DumpWriteRecord) error {
	response := responseValue(r.Response)
	if r.Response.Upstream != nil {
		u := r.Response.Upstream
		response.Set("upstream", responseValue(contracts.StoredDumpResponse{Status: u.Status, Headers: u.Headers, Body: contracts.StoredDumpResponseBody{Type: u.Body.Type, Events: u.Body.Events, Bytes: u.Body.Body.Bytes}}))
	}
	req := r.Request
	body := object("kind", req.Body.Kind)
	if req.Body.Encoding != "" {
		body.Set("encoding", req.Body.Encoding)
	}
	body.Set("bytes", req.Body.Bytes)
	request := object("method", req.Method, "path", req.Path, "headers", headerValues(req.Headers), "body", body)
	m.trace.Append(jsonx.NewArray("put", key, object("capture", expandCapture(m.c, r.Capture), "meta", r.Meta, "request", request, "response", response)))
	return m.failure("putFails")
}

func (m *archiveMock) Publish(_ context.Context, key string, meta contracts.DumpMetadata) error {
	m.trace.Append(jsonx.NewArray("publish", key, meta))
	return m.failure("publishFails")
}

const startMS int64 = 1780272000000

// Replay the shared clock and entropy inputs so a filtered subtest gets the
// same ULID counter as it would have after all earlier cases.
func accumulatorClocks(t *testing.T) map[string]*ulidGenerator {
	data, err := os.ReadFile("testdata/vectors/accumulator.json")
	must(t, err)
	raw, err := jsonx.Parse(string(data))
	must(t, err)
	g := ulidGenerator{lastTimestamp: -1, lastGenerated: -1}
	states := map[string]*ulidGenerator{}
	for _, v := range raw.(*jsonx.Array).All() {
		step := v.(*jsonx.Object)
		states[str(step, "name")] = &ulidGenerator{lastTimestamp: g.lastTimestamp, lastGenerated: g.lastGenerated, digits: g.digits}
		g.random = randomBytes(t, step)
		_, err = g.next(float64(startMS))
		must(t, err)
	}
	return states
}

func accumulatorVector(c *testvec.Case, ids *ulidGenerator) {
	input := c.Arg(0).(*jsonx.Object)
	req, res := obj(input, "request"), obj(input, "response")
	m := &archiveMock{c: c, opts: obj(input, "options"), trace: jsonx.NewArray()}
	now := startMS
	ids.random = randomBytes(c, c.Raw)

	a, err := newDumpAccumulator(c.Context(), "key1", RequestSnapshot{
		Method: str(req, "method"), Path: str(req, "path"), Headers: headerPairs(arr(req, "headers")),
	}, now, AccumulatorOptions{Store: m, Broker: m, Upstreams: m, Now: func() int64 { return now }}, ids)
	must(c, err)
	writer := a.BeginRequestBody(ContentTypeOf(a.request.Headers))
	writer.Write(req.Field("bytes").([]byte))
	if msg, ok := req.String("streamError"); ok {
		writer.Fail(errors.New(msg))
	} else {
		writer.Finish()
	}
	returned := jsonx.NewArray()
	var recorders []core.CaptureRecorder
	for _, v := range arr(input, "ops").All() {
		op := v.(*jsonx.Array)
		var arg any
		if op.Len() > 1 {
			arg = op.At(1)
		}
		switch op.At(0) {
		case "advance":
			now += num(arg)
		case "requestedModel":
			a.RequestedModel(arg.(string))
		case "setUpstream":
			a.SetUpstream(arg.(string))
		case "setTtftMs":
			if arg == nil {
				a.SetTTFTMS(nil)
			} else {
				n := arg.(jsonx.Number).Float64()
				a.SetTTFTMS(&n)
			}
		case "beginFailoverAttempt":
			a.BeginFailoverAttempt()
		case "markUpstreamAttemptError":
			a.MarkUpstreamAttemptError(arg.(string))
		case "consumeFailoverAttemptUpstreamError":
			returned.Append(jsonx.NewArray(op.At(0), nullable(a.ConsumeFailoverAttemptUpstreamError())))
		case "recordSentPayloadBytes":
			a.RecordSentPayloadBytes(num(arg))
		case "error":
			if op.Len() > 2 {
				a.Error(arg.(string), op.At(2).(string))
			} else {
				a.Error(arg.(string))
			}
		case "failed":
			must(c, a.Failed(reasonValue(arg)))
		case "frame":
			a.Frame(arg.(*jsonx.Object))
		case "upstreamFrame":
			a.UpstreamFrame(arg.(*jsonx.Object))
		case "setUpstreamTargetApi":
			a.SetUpstreamTargetAPI(arg.(string))
		case "upstreamApiError":
			envelope := arg.(*jsonx.Object)
			body, _ := envelope.Field("body").([]byte)
			a.UpstreamAPIError(int(num(envelope.Field("status"))), headerPairs(arr(envelope, "headers")), body)
		case "capture":
			recorders = append(recorders, a.HTTPCapture(core.CaptureRequest{UpstreamID: arg.(string), Method: "POST", URL: "https://u/", Bytes: []byte("up")}))
		case "respond":
			r := recorders[num(arg)]
			r.RecordResponse(core.ResponseHead{Status: int(num(op.At(2))), Headers: pipeline.Headers{pipeline.Plain("content-type", "text/plain")}})
			r.RecordChunk([]byte(op.At(3).(string)))
			r.Finish()
		case "success":
			id := arg.(*jsonx.Object)
			q, _ := op.At(2).(*jsonx.Object)
			must(c, a.Success(contracts.MeteredModelIdentity{Upstream: str(id, "upstream"), Model: str(id, "model")}, q))
		default:
			c.Fatalf("unknown op %v", op.At(0))
		}
	}
	c.CheckError(a.WriteCaptured(c.Context(), ResponseSnapshot{
		Status: ptrStatus(res.Field("status")), Headers: headerPairs(arr(res, "headers")), RawCaptured: flag(res, "rawCaptured"),
		Streamed: flag(res, "streamed"), Bytes: res.Field("bytes").([]byte), PayloadBytes: num(res.Field("payloadBytes")), StreamError: ptrString(res.Field("streamError")),
	}))
	if c.Raw.Has("returned") || returned.Len() > 0 {
		c.Diff("returned", c.Raw.Field("returned"), returned)
	}
	c.Diff("sentPayloadBytes", c.Raw.Field("sentPayloadBytes"), a.SentPayloadBytes())
	c.Diff("trace", c.Raw.Field("trace"), m.trace)
}

func TestRetainedDisconnect(t *testing.T) {
	for _, status := range []int{200, 499} {
		store := &captureArchive{session: NewMemorySpillSession()}
		a, err := NewDumpAccumulator(t.Context(), "k", RequestSnapshot{}, nil, 1, AccumulatorOptions{Store: store, Broker: store})
		must(t, err)
		a.MarkClientDisconnected()
		response := ResponseSnapshot{Status: &status}
		if status == 499 {
			a.Error("upstream")
		} else {
			response.RawCaptured = true
			response.Streamed = true
			response.Bytes = []byte("part")
			response.PayloadBytes = 4
		}
		must(t, a.WriteCaptured(t.Context(), response))
		meta := store.record.Meta
		if meta.Field("clientDisconnected") != true || num(meta.Field("status")) != int64(status) {
			t.Fatal(meta)
		}
		raw := store.record.Capture.Response
		if status == 499 {
			if raw != nil || str(obj(meta, "error"), "kind") != "upstream" {
				t.Fatal(store.record)
			}
		} else if meta.Field("error") != nil || raw == nil || !raw.Complete || string(raw.Body.Bytes) != "part" {
			t.Fatal(store.record)
		}
	}
}
