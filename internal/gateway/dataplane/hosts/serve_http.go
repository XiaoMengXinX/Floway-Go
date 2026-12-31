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

func (o *inboundOffload) schedulePostRequestWork(ctx context.Context, host *pipeline.Host, waitUntil platform.BackgroundScheduler, d *dump.DumpAccumulator, snapshot *dump.ResponseSnapshot) {
	if d == nil && o.pack == nil {
		return
	}
	gwruntime.RunBackground(ctx, waitUntil, func(ctx context.Context) error {
		host.DrainBackground()
		defer o.discard(ctx, nil)
		if d == nil {
			return nil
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

func (o *inboundOffload) launchInboundHTTPCall(host *pipeline.Host, entry *pipeline.Compiled, r *http.Request, d *dump.DumpAccumulator, start time.Time, options Options) (*pipeline.Call, *common.GatewayServices, error) {
	launched := false
	defer func() {
		if !launched {
			o.discard(r.Context(), nil)
			if d != nil {
				discardDump(context.WithoutCancel(r.Context()), d)
			}
		}
	}()
	parsed, err := o.readRequestBody(r, d)
	if err != nil {
		return nil, nil, err
	}
	b := o.bindings
	if o.pack != nil {
		local := *b
		local.FileStore = o.pack
		b = &local
	}
	services := common.NewGatewayServices(common.GatewayServicesOptions{
		ClientSignal: host.Context(), Auth: o.auth, Now: options.Now, StartedAt: start, RuntimeLocation: gwruntime.GetRuntimeLocation(), Bindings: b, Dump: d, WithUpstreamKind: options.bind(o.bindings),
	})
	call := host.Run(entry, pipeline.NewRecord(
		common.InboundHTTPURL.Of(requestURL(r)), common.InboundHTTPMethod.Of(r.Method),
		core.InboundHTTPHeaders.Of(StripFlowayAuthHeaders(pipeline.HeadersFromHTTP(requestHeaders(r)))),
		common.InboundHTTPBody.Of(parsed),
	), services)
	launched = true
	return call, services, nil
}

func ServePipelineHTTP(w http.ResponseWriter, r *http.Request, route common.CompiledGatewayHTTPRoute, options Options) error {
	start := common.RequestTime(options.Now)
	ctx, cancel := context.WithCancelCause(r.Context())
	defer cancel(nil)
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
	host := pipeline.NewHost(ctx, pipeline.HostOptions{Assertions: options.Assertions, WaitUntil: func(t *pipeline.Task) error {
		waitUntil(func() { <-t.Done() })
		return nil
	}})
	offload := inboundOffload{schema: route.SpillSchema, bindings: b, auth: auth, now: options.Now}
	call, services, callErr := offload.launchInboundHTTPCall(host, route.Entry, r, d, start, options)
	var res pipeline.Record
	var captured *dump.ResponseSnapshot
	if callErr != nil {
		d = nil
	} else {
		defer func() { offload.schedulePostRequestWork(ctx, host, waitUntil, d, captured) }()
		select {
		case <-call.Done():
			res, callErr = call.Wait()
		case <-ctx.Done():
		}
	}
	var reader *pipeline.Reader[protocol.SSEFrame]
	var byteReader *pipeline.Reader[[]byte]
	retained := false
	closeHost := func() {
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
			retained = services.Retained()
		}
	}
	if callErr != nil || ctx.Err() != nil {
		closeHost()
		if ctx.Err() != nil {
			if retained {
				captured = &dump.ResponseSnapshot{Status: new(499), Headers: dumpHeaders(nil), Bytes: []byte{}}
			}
			w.WriteHeader(499)
			return nil
		}
		res = route.RenderHostError(common.HostError{Error: callErr})
	}
	v := common.InboundHTTPResponseKey.Get(res)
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
			if retained {
				snapshot.StreamError = nil
			}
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
		gwruntime.WriteResponseStream(w, func(w http.ResponseWriter) error {
			return tap.writeRawAudio(ctx, w, byteReader, cancel, r.Method)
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
			msg := err.Error()
			// The write can observe the disconnect before the read watcher.
			if ctx.Err() != nil || disconnectedWrite(err) {
				msg = "Stream aborted"
				cancel(HTTPDisconnectReason(method))
			} else {
				cancel(err)
			}
			snapshot.StreamError = &msg
			return err
		}
		flush()
	}
	return nil
}

func (tap *sseCapture) writeRawAudio(ctx context.Context, w http.ResponseWriter, reader *pipeline.Reader[[]byte], cancel context.CancelCauseFunc, method string) error {
	flush := func() {
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}
	flush()
	for item, err := range reader.AllContext(ctx) {
		if ctx.Err() != nil {
			msg := "Stream aborted"
			tap.snapshot.StreamError = &msg
			return nil
		}
		if err == nil {
			err = item.Err
		}
		if err != nil {
			msg := err.Error()
			tap.snapshot.StreamError = &msg
			if tap.dump != nil {
				if failure := tap.dump.Failed(err); failure != nil {
					return failure
				}
			}
			// The status and audio bytes are already on the wire. Propagate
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
			msg := err.Error()
			if ctx.Err() != nil || disconnectedWrite(err) {
				msg = "Stream aborted"
				cancel(HTTPDisconnectReason(method))
			} else {
				cancel(err)
			}
			tap.snapshot.StreamError = &msg
			return err
		}
		flush()
	}
	return nil
}
