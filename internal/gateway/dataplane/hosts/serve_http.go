package hosts

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func requestAuth(ctx context.Context) (*common.GatewayAuth, error) {
	user, err := gwruntime.UserFromContext(ctx)
	if err != nil {
		return nil, err
	}
	key, err := gwruntime.APIKeyFromContext(ctx)
	if err != nil {
		return nil, err
	}
	settings, err := gwruntime.ClientSettingsFromContext(ctx)
	if err != nil {
		return nil, err
	}
	return &common.GatewayAuth{User: user, APIKey: key, UpstreamIDs: gwruntime.EffectiveUpstreamIDsFromContext(ctx), ClientSettings: settings}, nil
}

func newDump(ctx context.Context, b *gwruntime.Bindings, key *repo.APIKey, method, path string, headers []contracts.DumpHeader, body []byte, start time.Time) (*dump.DumpAccumulator, error) {
	return dump.NewDumpAccumulator(context.WithoutCancel(ctx), key.ID, dump.RequestSnapshot{
		Method: method, Path: path, Headers: headers,
	}, body, start.UnixMilli(), dump.AccumulatorOptions{Upstreams: b.Repo.Upstreams, Store: b.DumpStore, Broker: b.DumpBroker})
}

func concatChunks(chunks [][]byte, total int) []byte {
	if total == 0 {
		return []byte{}
	}
	if len(chunks) == 1 {
		return chunks[0]
	}
	return bytes.Join(chunks, nil)
}

func discardDump(ctx context.Context, d *dump.DumpAccumulator) {
	if err := d.Discard(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "[dump] discard failed:", err)
	}
}

type afterDrain struct {
	retained atomic.Bool
	mu       sync.Mutex
	tasks    []func(context.Context)
}

func (a *afterDrain) register(task func(context.Context)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.tasks = append(a.tasks, task)
}

func (a *afterDrain) run(ctx context.Context) {
	a.mu.Lock()
	tasks := a.tasks
	a.tasks = nil
	a.mu.Unlock()
	for _, task := range slices.Backward(tasks) {
		task(ctx)
	}
}

func (a *afterDrain) schedulePostRequestWork(ctx context.Context, host *pipeline.Host, waitUntil platform.BackgroundScheduler, d *dump.DumpAccumulator, snapshot *dump.ResponseSnapshot) {
	a.mu.Lock()
	empty := len(a.tasks) == 0
	a.mu.Unlock()
	disconnected := ctx.Err() != nil
	if d == nil && empty && !disconnected {
		return
	}
	gwruntime.RunBackground(ctx, waitUntil, func(ctx context.Context) error {
		host.DrainBackground()
		defer a.run(ctx)
		if d == nil {
			return nil
		}
		if a.retained.Load() {
			if snapshot == nil && disconnected {
				snapshot = &dump.ResponseSnapshot{Status: new(499), Headers: dumpHeaders(nil), Bytes: []byte{}}
			} else if snapshot != nil {
				snapshot.StreamError = nil
			}
		}
		if snapshot == nil {
			discardDump(ctx, d)
			return nil
		}
		err := d.WriteCaptured(ctx, *snapshot)
		if err != nil {
			fmt.Fprintln(os.Stderr, "[dump] archive write failed:", err)
		}
		return err
	})
}

func (o *inboundOffload) launchInboundHTTPCall(packs *connectionPacks, cleanup *afterDrain, host *pipeline.Host, route common.CompiledGatewayHTTPRoute, r *http.Request, d *dump.DumpAccumulator, start time.Time, options Options) (*pipeline.Call, *common.GatewayServices, error) {
	var body pipeline.Field
	if route.RawBody {
		raw, err := o.rawBody(host, r)
		if err != nil {
			return nil, nil, err
		}
		body = common.InboundHTTPRaw.Of(raw)
	} else {
		parsed, err := o.readAndRegister(r, d, nil, packs)
		if err != nil {
			return nil, nil, err
		}
		body = common.InboundHTTPBody.Of(parsed)
	}
	b := *o.bindings
	if packs.size() > 0 {
		b.FileStore = packs
		cleanup.register(packs.discardAll)
	}
	services := common.NewGatewayServices(common.GatewayServicesOptions{
		ClientSignal: host.Context(), OnAfterDrain: cleanup.register,
		OnRetained: func() func() {
			cleanup.retained.Store(true)
			return nil
		},
		Auth: o.auth, Now: options.Now, StartedAt: start, RuntimeLocation: gwruntime.GetRuntimeLocation(), Bindings: &b, Dump: d, WithUpstreamKind: options.bind(o.bindings),
	})
	if route.RawBody {
		services.ReadInboundBody = o.bodyStage(r, packs)
	}
	call := host.Run(route.Entry, pipeline.NewRecord(
		common.InboundHTTPURL.Of(requestURL(r)), common.InboundHTTPMethod.Of(r.Method),
		core.InboundHTTPHeaders.Of(StripFlowayAuthHeaders(pipeline.HeadersFromHTTP(inboundHeaders(r, route.RawBody)))),
		body,
	), services)
	return call, services, nil
}

func ServePipelineHTTP(w http.ResponseWriter, r *http.Request, route common.CompiledGatewayHTTPRoute, options Options) error {
	return ServePipelineRoute(w, r, "", func() (common.CompiledGatewayHTTPRoute, error) { return route, nil }, options)
}

func ServePipelineRoute(w http.ResponseWriter, r *http.Request, key string, resolve func() (common.CompiledGatewayHTTPRoute, error), options Options) error {
	start := common.RequestTime(options.Now)
	ctx := r.Context()
	auth, err := requestAuth(ctx)
	if err != nil {
		return err
	}
	b, err := options.Resolvers.GatewayRuntimeBindingsFromContext(r)
	if err != nil {
		return err
	}
	waitUntil, err := options.Resolvers.BackgroundSchedulerFromContext(r)
	if err != nil {
		return err
	}
	var d *dump.DumpAccumulator
	if auth.APIKey.DumpRetentionSeconds != nil {
		d, err = newDump(ctx, b, auth.APIKey, r.Method, gwruntime.RequestPath(r), WebHeaderPairs(requestHeaders(r)), nil, start)
		if err != nil {
			return err
		}
	}
	client, cancel, stop := gwruntime.ClientSignal(ctx)
	defer stop()
	host := pipeline.NewHost(client, pipeline.HostOptions{Assertions: options.Assertions, WaitUntil: func(t *pipeline.Task) error {
		waitUntil(func() { <-t.Done() })
		return nil
	}})
	packs := newConnectionPacks(b.FileStore)
	offload := inboundOffload{bindings: b, auth: auth, now: options.Now}
	var route common.CompiledGatewayHTTPRoute
	var call *pipeline.Call
	var services *common.GatewayServices
	var callErr error
	var res pipeline.Record
	var captured *dump.ResponseSnapshot
	var cleanup afterDrain
	run := func() error {
		var resolveErr error
		route, resolveErr = resolve()
		if resolveErr != nil {
			return resolveErr
		}
		offload.schema = route.SpillSchema
		call, services, callErr = offload.launchInboundHTTPCall(packs, &cleanup, host, route, r, d, start, options)
		if callErr != nil {
			return nil
		}
		select {
		case <-call.Done():
			res, callErr = call.Wait()
		case <-ctx.Done():
		}
		offload.stopUpload()
		return nil
	}
	if options.WithPipelineStages != nil && key != "" {
		err = options.WithPipelineStages(ctx, key, b, run)
	} else {
		err = run()
	}
	defer func() { cleanup.schedulePostRequestWork(client, host, waitUntil, d, captured) }()
	var reader *pipeline.Reader[protocol.SSEFrame]
	var byteReader *pipeline.Reader[[]byte]
	closeHost := func() {
		if ctx.Err() != nil {
			cancel(context.Cause(ctx))
		}
		if call != nil {
			host.Cancel(call)
		}
		if reader != nil {
			reader.Discard()
		}
		if byteReader != nil {
			byteReader.Discard()
		}
		host.Close()
		if services != nil {
			services.Retained()
		}
	}
	if err != nil {
		closeHost()
		return err
	}
	if callErr != nil || ctx.Err() != nil {
		closeHost()
		if ctx.Err() != nil {
			w.WriteHeader(499)
			return nil
		}
		res = route.RenderHostError(common.HostError{Error: callErr})
	}
	v := common.InboundHTTPResponseKey.Get(res)
	if v.GatewayError != nil {
		v = common.InboundHTTPResponseKey.Get(route.RenderHostError(common.HostError{Gateway: &v}))
	}
	if callErr != nil && (v.Stream != nil || v.Bytes != nil) {
		return errBuffered
	}
	headers := v.Head.Headers
	if contract, ok := callErr.(*core.ContractError); ok {
		headers = append(headers[:len(headers):len(headers)], common.FilterResponseHeaders(contract.Headers, true)...)
	}
	lines, err := headers.PlainEntries()
	if err != nil {
		if callErr == nil {
			closeHost()
		}
		return err
	}
	status := v.Head.Status
	snapshot := dump.ResponseSnapshot{Status: &status, RawCaptured: true}
	if d != nil {
		snapshot.Headers = dumpHeaders(lines)
	}
	if v.Stream == nil && v.Bytes == nil || !allowsBody(status) {
		if callErr == nil {
			closeHost()
		}
		data, err := allowedBytes(v)
		if err != nil {
			return err
		}
		if d != nil {
			if callErr != nil {
				if err := d.Failed(callErr); err != nil {
					return err
				}
			}
			snapshot.Bytes = data
			snapshot.PayloadBytes = int64(len(data))
			captured = &snapshot
		}
		response, err := bufferedResponse(status, lines, data)
		if err != nil {
			return err
		}
		return response.Write(w, r)
	}

	tap := sseCapture{dump: d, snapshot: &snapshot}
	defer func() {
		closeHost()
		if d != nil && snapshot.Streamed {
			snapshot.Bytes = concatChunks(tap.chunks, int(snapshot.PayloadBytes))
			captured = &snapshot
		}
	}()
	init, err := responseInit(status, lines)
	if err != nil {
		return err
	}
	if v.Bytes != nil {
		byteReader, err = v.Bytes.Open(host)
		if err != nil {
			return err
		}
		for key, values := range init.Header {
			w.Header()[key] = values
		}
		w.WriteHeader(status)
		snapshot.Streamed = true
		snapshot.Encoding = "base64"
		if protocol.IsEventStreamMediaType(init.Header.Get("content-type")) {
			snapshot.Encoding = "utf8"
		}
		gwruntime.WriteResponseStream(w, func(w http.ResponseWriter) error {
			return tap.writeBytes(ctx, w, byteReader, cancel, r.Method)
		})
		return nil
	}
	reader, err = v.Stream.Open(host)
	if err != nil {
		return err
	}
	for key, values := range init.Header {
		w.Header()[key] = values
	}
	w.WriteHeader(status)
	snapshot.Streamed = true
	snapshot.Encoding = "utf8"
	return tap.writeSSE(ctx, w, reader, cancel, r.Method)
}

// HTTPDisconnectReason is the client signal after request body processing.
// GET and HEAD have no Fetch body, so the incoming abort wins for them.
func HTTPDisconnectReason(method string) httpx.StringReason {
	if method == http.MethodGet || method == http.MethodHead {
		return "Error: aborted"
	}
	return "Client connection prematurely closed."
}

func disconnectedWrite(err error) bool {
	return errors.Is(err, io.ErrClosedPipe) || errors.Is(err, net.ErrClosed) ||
		errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNRESET)
}

type sseCapture struct {
	dump     *dump.DumpAccumulator
	snapshot *dump.ResponseSnapshot
	chunks   [][]byte
}

func (tap *sseCapture) writeFailed(ctx context.Context, cancel context.CancelCauseFunc, method string, err error) {
	msg := err.Error()
	if cause := context.Cause(ctx); cause != nil {
		msg = "Stream aborted"
		cancel(cause)
	} else if disconnectedWrite(err) {
		// A socket write can detect the disconnect before the read watcher.
		msg = "Stream aborted"
		cancel(HTTPDisconnectReason(method))
	} else {
		cancel(err)
	}
	tap.snapshot.StreamError = &msg
}

func (tap *sseCapture) writeSSE(ctx context.Context, w http.ResponseWriter, reader *pipeline.Reader[protocol.SSEFrame], cancel context.CancelCauseFunc, method string) error {
	d, snapshot := tap.dump, tap.snapshot
	flush := func() {
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}
	flush()
	var scratch []byte
	for item, err := range reader.AllContext(ctx) {
		if ctx.Err() != nil {
			msg := "Stream aborted"
			snapshot.StreamError = &msg
			return nil
		}
		var frame string
		if err == nil {
			if !item.OK() {
				msg := "Stream aborted"
				snapshot.StreamError = &msg
				return nil
			}
			frame, err = item.Value.Serialize()
		}
		if err != nil {
			msg := err.Error()
			snapshot.StreamError = &msg
			if d != nil && ctx.Err() == nil {
				if failure := d.Failed(err); failure != nil {
					return failure
				}
			}
			return err
		}
		if len(frame) == 0 {
			continue
		}
		chunk := append(scratch[:0], jsonx.ToWellFormed(frame)...)
		// Capture the frame delivered to the transport, including a frame
		// whose socket write fails after the client disconnects.
		if d != nil {
			tap.chunks = append(tap.chunks, chunk)
			snapshot.PayloadBytes += int64(len(chunk))
		} else if len(chunk) <= int(readSize) {
			scratch = chunk
		}
		if _, err := w.Write(chunk); err != nil {
			tap.writeFailed(ctx, cancel, method, err)
			return err
		}
		flush()
	}
	return nil
}

func (tap *sseCapture) writeBytes(ctx context.Context, w http.ResponseWriter, reader *pipeline.Reader[[]byte], cancel context.CancelCauseFunc, method string) error {
	flush := func() {
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}
	flush()
	for item, err := range reader.AllContext(ctx) {
		if ctx.Err() != nil || err == nil && !item.OK() {
			msg := "Stream aborted"
			tap.snapshot.StreamError = &msg
			return nil
		}
		if err != nil {
			msg := err.Error()
			tap.snapshot.StreamError = &msg
			if tap.dump != nil {
				if failure := tap.dump.Failed(err); failure != nil {
					return failure
				}
			}
			// The status and response bytes are already on the wire. Propagate
			// the failure so the host aborts rather than closes successfully.
			return err
		}
		chunk := item.Value
		if len(chunk) == 0 {
			continue
		}
		if tap.dump != nil {
			tap.chunks = append(tap.chunks, chunk)
			tap.snapshot.PayloadBytes += int64(len(chunk))
		}
		if _, err := w.Write(chunk); err != nil {
			tap.writeFailed(ctx, cancel, method, err)
			return err
		}
		flush()
	}
	return nil
}
