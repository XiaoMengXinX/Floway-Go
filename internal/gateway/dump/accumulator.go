package dump

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

type RequestSnapshot struct {
	Method, Path   string
	Headers        []contracts.DumpHeader
	BodyByteLength *int64
	StreamError    *string
}

type ResponseSnapshot struct {
	Status                *int
	Headers               []contracts.DumpHeader
	RawCaptured, Streamed bool
	Bytes                 []byte
	Encoding              string
	PayloadBytes          int64
	StreamError           *string
}

type UpstreamLookup interface {
	GetByID(context.Context, string) (*repo.StoredUpstream, error)
}

type AccumulatorOptions struct {
	Upstreams UpstreamLookup
	Store     DumpStore
	Broker    DumpBroker
	Now       func() int64
}

type DumpAccumulator struct {
	keyID        string
	request      RequestSnapshot
	startedAt    int64
	options      AccumulatorOptions
	id           string
	ctx          context.Context
	session      *HTTPCapture
	prepared     chan struct{}
	preparedBody contracts.DumpRequestBody
	prepareErr   error

	mu      sync.Mutex
	state   accumulatorState
	observe func(string, ...any)
}

type accumulatorState struct {
	model, upstreamID, targetAPI, attemptError *string
	ttft, input, output                        *float64
	sent                                       int64
	failure                                    contracts.DumpErrorMeta
	events, upstreamEvents                     []contracts.DumpStreamEvent
	envelope                                   *contracts.StoredDumpUpstreamResponse
}

func (a *DumpAccumulator) repo() (UpstreamLookup, error) {
	if a.options.Upstreams != nil {
		return a.options.Upstreams, nil
	}
	r, err := repo.Get()
	if err != nil {
		return nil, err
	}
	return r.Upstreams, nil
}

func (a *DumpAccumulator) broker() (DumpBroker, error) {
	if a.options.Broker != nil {
		return a.options.Broker, nil
	}
	return GetDumpBroker()
}

// NewDumpAccumulator starts eager capture when body is supplied.
func NewDumpAccumulator(ctx context.Context, keyID string, request RequestSnapshot, body []byte, startedAt int64, opts AccumulatorOptions) (*DumpAccumulator, error) {
	return newDumpAccumulator(ctx, keyID, request, body, startedAt, opts, &generateULID)
}

func newDumpAccumulator(ctx context.Context, keyID string, request RequestSnapshot, body []byte, startedAt int64, opts AccumulatorOptions, ids *ulidGenerator) (*DumpAccumulator, error) {
	if opts.Now == nil {
		opts.Now = nowMS
	}
	id, err := ids.next(float64(startedAt))
	if err != nil {
		return nil, err
	}
	if request.BodyByteLength == nil {
		n := int64(len(body))
		request.BodyByteLength = &n
	}
	if opts.Store == nil {
		opts.Store, err = GetDumpStore()
		if err != nil {
			return nil, err
		}
	}
	a := &DumpAccumulator{
		keyID: keyID, id: id, ctx: ctx, request: request, startedAt: startedAt, options: opts,
		prepared: make(chan struct{}),
		session:  &HTTPCapture{spill: opts.Store.CreateSession(keyID, id, startedAt)},
	}
	if body == nil {
		a.preparedBody.Kind = "bytes"
		close(a.prepared)
	} else {
		go func() {
			defer close(a.prepared)
			a.preparedBody, a.prepareErr = a.session.spill.CaptureRequest(ctx, ContentTypeOf(request.Headers), body)
		}()
	}
	return a, nil
}

// InboundWriter isolates storage failures from request parsing.
type InboundWriter struct {
	acc  *DumpAccumulator
	sink SpillWriter
}

func (a *DumpAccumulator) NewInboundWriter(ct string) *InboundWriter {
	return &InboundWriter{a, a.session.spill.NewRequestWriter(ct)}
}

func (w *InboundWriter) Write(chunk []byte) {
	if len(chunk) == 0 || w.sink == nil {
		return
	}
	if err := w.sink.Write(w.acc.ctx, chunk); err != nil {
		w.acc.prepareErr = err
		w.sink.Abort()
		w.sink = nil
	}
}

func (w *InboundWriter) Finish(total int64) {
	a := w.acc
	a.request.BodyByteLength = &total
	if w.sink != nil {
		sink := w.sink
		w.sink = nil
		b, err := sink.Finish(a.ctx)
		if err != nil {
			sink.Abort()
		}
		a.preparedBody, a.prepareErr = b.DumpRequestBody, err
	}
}

func (w *InboundWriter) Fail(_ error, message string) {
	if w.sink != nil {
		w.sink.Abort()
		w.sink = nil
	}
	a := w.acc
	a.session.spill.Discard(context.WithoutCancel(a.ctx))
	a.request.BodyByteLength = new(int64)
	a.request.StreamError = &message
	a.preparedBody, a.prepareErr = contracts.DumpRequestBody{Kind: "bytes"}, nil
}

func (a *DumpAccumulator) CaptureBuffered(ct string, data []byte, streamError *string) {
	n := int64(len(data))
	a.request.BodyByteLength = &n
	a.request.StreamError = streamError
	a.preparedBody, a.prepareErr = a.session.spill.CaptureRequest(a.ctx, ct, data)
}

func (a *DumpAccumulator) Discard(ctx context.Context) error {
	ctx = context.WithoutCancel(ctx)
	a.session.Finalize(ctx)
	<-a.prepared
	return a.session.spill.Discard(ctx)
}

func (a *DumpAccumulator) HTTPCapture(req core.CaptureRequest) core.CaptureRecorder {
	return a.session.Capture(req)
}
func (a *DumpAccumulator) Exchanges() []contracts.DumpWriteExchange { return a.session.Exchanges() }

// ObserveForTesting runs fn under the accumulator lock, in mutation order.
// The observer must not call back into the accumulator.
func (a *DumpAccumulator) ObserveForTesting(fn func(string, ...any)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.observe = fn
}

func (a *DumpAccumulator) RequestedModel(model string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.observe != nil {
		a.observe("RequestedModel", model)
	}
	a.state.model = &model
}
func (a *DumpAccumulator) SetUpstream(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.observe != nil {
		a.observe("SetUpstream", id)
	}
	a.state.upstreamID = &id
}
func (a *DumpAccumulator) SetTTFTMS(ms *float64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.observe != nil {
		a.observe("SetTTFTMS", ms)
	}
	if a.state.ttft == nil && ms != nil {
		v := *ms
		a.state.ttft = &v
	}
}
func (a *DumpAccumulator) BeginFailoverAttempt() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.observe != nil {
		a.observe("BeginFailoverAttempt")
	}
	a.state.attemptError = nil
}
func (a *DumpAccumulator) MarkUpstreamAttemptError(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.observe != nil {
		a.observe("MarkUpstreamAttemptError", id)
	}
	a.state.attemptError = &id
}
func (a *DumpAccumulator) ConsumeFailoverAttemptUpstreamError() *string {
	a.mu.Lock()
	defer a.mu.Unlock()
	id := a.state.attemptError
	a.state.attemptError = nil
	return id
}

func (a *DumpAccumulator) Error(kind string, upstream ...string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.observe != nil {
		a.observe("Error", kind, upstream)
	}
	a.state.failure = object("kind", kind)
	if len(upstream) > 0 {
		id := upstream[0]
		a.state.upstreamID = &id
	}
}

func oneLineError(reason any) (string, error) {
	var text string
	if e, ok := reason.(error); ok {
		text = e.Error()
	} else {
		var err error
		text, err = common.ToString(reason)
		if err != nil {
			return "", err
		}
	}
	text = strings.Join(strings.FieldsFunc(text, jsonx.IsSpace), " ")
	if jsonx.UTF16Len(text) > 500 {
		text = jsonx.Slice(text, 0, 497) + "…"
	}
	return text, nil
}

func (a *DumpAccumulator) Failed(reason any) error {
	text, ok := reason.(string)
	if !ok {
		var err error
		text, err = oneLineError(reason)
		if err != nil {
			return err
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.observe != nil {
		a.observe("Failed", reason)
	}
	a.state.failure = object("kind", "failed", "reason", text)
	return nil
}

func (a *DumpAccumulator) event(frame *jsonx.Object) contracts.DumpStreamEvent {
	return object("frame", frame, "ts", jsonx.Int(a.options.Now()-a.startedAt))
}
func (a *DumpAccumulator) Frame(frame *jsonx.Object) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.observe != nil {
		a.observe("Frame", frame)
	}
	a.state.events = append(a.state.events, a.event(frame))
}
func (a *DumpAccumulator) SetUpstreamTargetAPI(api string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.observe != nil {
		a.observe("SetUpstreamTargetAPI", api)
	}
	a.state.targetAPI = &api
}
func (a *DumpAccumulator) UpstreamFrame(frame *jsonx.Object) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.observe != nil {
		a.observe("UpstreamFrame", frame)
	}
	a.state.upstreamEvents = append(a.state.upstreamEvents, a.event(frame))
}

func (a *DumpAccumulator) UpstreamAPIError(status int, headers []contracts.DumpHeader, body []byte) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.observe != nil {
		a.observe("UpstreamAPIError", status, headers, body)
	}
	result := contracts.StoredDumpUpstreamBody{Type: "none"}
	if body != nil {
		result = contracts.StoredDumpUpstreamBody{Type: "bytes", Body: memoryBlob(body, "")}
	}
	a.state.envelope = &contracts.StoredDumpUpstreamResponse{Status: &status, Headers: slices.Clone(headers), Body: result}
}

func (a *DumpAccumulator) RecordSentPayloadBytes(n int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.state.sent += n
}
func (a *DumpAccumulator) SentPayloadBytes() int64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.state.sent
}

func addQuantity(total, n *float64) *float64 {
	if total == nil {
		return n
	}
	if n == nil {
		return total
	}
	sum := *total + *n
	return &sum
}
func (a *DumpAccumulator) Success(identity contracts.MeteredModelIdentity, quantities contracts.UsageQuantities) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.observe != nil {
		a.observe("Success", identity, quantities)
	}
	a.state.model = &identity.Model
	a.state.upstreamID = &identity.Upstream
	if quantities == nil {
		return nil
	}
	// Capture accepts numeric counts as well as billing decimal strings.
	original := quantities
	for key, value := range original.All() {
		if n, ok := value.(jsonx.Number); ok {
			if original == quantities {
				quantities = original.ShallowCopy()
			}
			quantities.Set(key, n.String())
		}
	}
	input, err := contracts.SumInputTokenQuantities(quantities)
	if err != nil {
		return err
	}
	output, err := contracts.OutputTokenQuantity(quantities)
	if err != nil {
		return err
	}
	a.state.input = addQuantity(a.state.input, input)
	a.state.output = addQuantity(a.state.output, output)
	return nil
}

func upstreamRef(id, name string, kind jsonx.Value, hue float64) contracts.DumpUpstreamRef {
	return object("id", id, "name", name, "kind", kind, "hue", jsonx.Float(hue))
}

func (a *DumpAccumulator) resolveUpstreamRef(ctx context.Context, id *string) (any, error) {
	if id == nil || *id == "" {
		return nil, nil
	}
	lookup, err := a.repo()
	if err != nil {
		return nil, err
	}
	u, err := lookup.GetByID(ctx, *id)
	if err != nil || u == nil {
		return nil, err
	}
	return upstreamRef(u.ID, u.Name, u.Kind, u.Hue), nil
}

func (s accumulatorState) buildTranslatedUpstreamView(xs []contracts.DumpWriteExchange) *contracts.StoredDumpUpstreamResponse {
	if s.targetAPI == nil {
		return nil
	}
	if s.envelope != nil {
		return s.envelope
	}
	var head *contracts.DumpWriteExchangeResponse
	if len(xs) > 0 {
		head = xs[len(xs)-1].Response
		if s.upstreamID != nil {
			for i := len(xs) - 1; i >= 0; i-- {
				if xs[i].UpstreamID == *s.upstreamID {
					head = xs[i].Response
					break
				}
			}
		}
	}
	view := &contracts.StoredDumpUpstreamResponse{}
	if head != nil {
		view.Status = &head.Status
		view.Headers = head.Headers
	}
	if len(s.upstreamEvents) > 0 {
		view.Body = contracts.StoredDumpUpstreamBody{Type: "stream", Events: s.upstreamEvents}
		return view
	}
	if head == nil {
		return nil
	}
	view.Body.Type = "none"
	if head.Body.Length() > 0 {
		view.Body = contracts.StoredDumpUpstreamBody{Type: "bytes", Body: head.Body}
	}
	return view
}

func storedBody(events []contracts.DumpStreamEvent, data []byte, streamError *string) contracts.StoredDumpResponseBody {
	if len(events) > 0 {
		return contracts.StoredDumpResponseBody{Type: "stream", Events: events}
	}
	if len(data) > 0 || streamError != nil {
		return contracts.StoredDumpResponseBody{Type: "bytes", Bytes: data}
	}
	return contracts.StoredDumpResponseBody{Type: "none"}
}

func quantity(n *float64) any {
	if n == nil {
		return nil
	}
	return jsonx.Float(*n)
}

func (a *DumpAccumulator) WriteCaptured(ctx context.Context, response ResponseSnapshot) error {
	defer func() {
		<-a.prepared
		a.session.spill.Discard(context.WithoutCancel(ctx))
	}()
	if err := a.session.Finalize(ctx); err != nil {
		return err
	}
	completed := a.options.Now()
	a.mu.Lock()
	s := a.state
	a.mu.Unlock()
	body := storedBody(s.events, response.Bytes, response.StreamError)
	capture := &contracts.DumpWriteCapture{Exchanges: a.Exchanges()}
	upstreamID := s.upstreamID
	if xs := capture.Exchanges; upstreamID == nil && len(xs) > 0 {
		upstreamID = &xs[len(xs)-1].UpstreamID
	}
	upstream, err := a.resolveUpstreamRef(ctx, upstreamID)
	if err != nil {
		return err
	}
	req := a.request
	var failure any
	if s.failure != nil {
		failure = s.failure
	} else if reason := cmp.Or(req.StreamError, response.StreamError); reason != nil {
		failure = object("kind", "failed", "reason", *reason)
	}
	if !response.Streamed {
		s.ttft = nil
	}
	meta := object("id", a.id, "startedAt", jsonx.Int(a.startedAt), "completedAt", jsonx.Int(completed),
		"method", req.Method, "path", req.Path, "status", statusValue(response.Status), "upstream", upstream,
		"model", nullable(s.model), "inputTokens", quantity(s.input), "outputTokens", quantity(s.output),
		"requestBytes", jsonx.Int(*req.BodyByteLength), "responseBytes", jsonx.Int(response.PayloadBytes),
		"durationMs", jsonx.Int(completed-a.startedAt), "ttftMs", quantity(s.ttft), "error", failure, "targetApi", nullable(s.targetAPI))
	if response.RawCaptured {
		capture.Response = &contracts.DumpWriteResponse{Body: memoryBlob(response.Bytes, response.Encoding), Complete: response.StreamError == nil, Error: response.StreamError}
	}
	view := s.buildTranslatedUpstreamView(capture.Exchanges)
	<-a.prepared
	if a.prepareErr != nil {
		return a.prepareErr
	}
	record := contracts.DumpWriteRecord{Capture: capture, Meta: meta,
		Request: contracts.DumpWriteRequest{Method: req.Method, Path: req.Path, Headers: req.Headers, Body: a.preparedBody},
		Response: contracts.StoredDumpResponse{
			Status: response.Status, Headers: response.Headers, Body: body, Upstream: view}}
	if err = a.options.Store.Put(ctx, a.keyID, record); err != nil {
		return err
	}
	broker, err := a.broker()
	if err != nil {
		return err
	}
	return broker.Publish(ctx, a.keyID, meta)
}
