package hosts

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy/shared"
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

func newDump(ctx context.Context, b *gwruntime.Bindings, key *repo.APIKey, method, path string, headers []contracts.DumpHeader, body requestBody, start time.Time) (*dump.DumpAccumulator, error) {
	return dump.NewDumpAccumulator(context.WithoutCancel(ctx), key.ID, dump.RequestSnapshot{
		Method: method, Path: path, Headers: headers, BodyByteLength: int64(len(body.data)), StreamError: body.streamError,
	}, body.data, start.UnixMilli(), dump.AccumulatorOptions{Upstreams: b.Repo.Upstreams, Store: b.DumpStore, Broker: b.DumpBroker})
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

func submitDumpWrite(ctx context.Context, d *dump.DumpAccumulator, snapshot dump.ResponseSnapshot, host *pipeline.Host, waitUntil platform.BackgroundScheduler) {
	gwruntime.RunBackground(ctx, waitUntil, func(ctx context.Context) error {
		host.DrainBackground()
		err := d.WriteCaptured(ctx, snapshot)
		if err != nil {
			fmt.Fprintln(os.Stderr, "[dump] archive write failed:", err)
		}
		return err
	})
}

func launchInboundHTTPCall(host *pipeline.Host, entry *pipeline.Compiled, r *http.Request, body *requestBody, services *common.GatewayServices) *pipeline.Call {
	data := body.data
	body.data = nil
	parsed := ParseHTTPRequestBody(data, strings.Join(r.Header.Values("Content-Type"), ", "))
	return host.Run(entry, pipeline.NewRecord(
		common.InboundHTTPURL.Of(requestURL(r)), common.InboundHTTPMethod.Of(r.Method),
		core.InboundHTTPHeaders.Of(StripFlowayAuthHeaders(pipeline.HeadersFromHTTP(requestHeaders(r)))),
		common.InboundHTTPBody.Of(parsed),
	), services)
}

func ServePipelineHTTP(w http.ResponseWriter, r *http.Request, route common.CompiledGatewayHTTPRoute, options Options) error {
	start := common.RequestTime(options.Now)
	body := readRequestBody(r)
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
		d, err = newDump(ctx, b, auth.APIKey, r.Method, gwruntime.RequestPath(r), WebHeaderPairs(requestHeaders(r)), body, start)
		if err != nil {
			return err
		}
	}
	services := common.NewGatewayServices(common.GatewayServicesOptions{
		Auth: auth, Now: options.Now, StartedAt: start, RuntimeLocation: gwruntime.GetRuntimeLocation(), Bindings: b, Dump: d, WithUpstreamKind: options.bind(b),
	})
	host := pipeline.NewHost(ctx, pipeline.HostOptions{Assertions: options.Assertions, WaitUntil: func(t *pipeline.Task) error {
		waitUntil(func() { <-t.Done() })
		return nil
	}})
	call := launchInboundHTTPCall(host, route.Entry, r, &body, services)
	res, callErr := call.Wait()
	var reader *pipeline.Reader[protocol.SSEFrame]
	closeHost := func() {
		host.Cancel(call)
		if reader != nil {
			reader.Discard()
		}
		host.Close()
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
	if callErr != nil && v.Stream != nil {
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
	if v.Stream == nil || !allowsBody(status) {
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
			submitDumpWrite(ctx, d, snapshot, host, waitUntil)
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
			submitDumpWrite(ctx, d, snapshot, host, waitUntil)
		}
	}()
	init, err := responseInit(status, lines)
	if err != nil {
		return err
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
	return tap.writeSSE(ctx, w, reader)
}

type sseCapture struct {
	dump     *dump.DumpAccumulator
	snapshot *dump.ResponseSnapshot
	chunks   [][]byte
}

func (tap *sseCapture) writeSSE(ctx context.Context, w http.ResponseWriter, reader *pipeline.Reader[protocol.SSEFrame]) error {
	d, snapshot := tap.dump, tap.snapshot
	flush := func() {
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}
	flush()
	for {
		next := reader.Start()
		select {
		case <-ctx.Done():
		case <-next.Done():
		}
		if ctx.Err() != nil {
			msg := context.Cause(ctx).Error()
			if context.Cause(ctx) == context.Canceled {
				msg = "Client cancelled response stream"
			}
			snapshot.StreamError = &msg
			return nil
		}
		item, ok, err := next.Wait()
		var frame string
		if err == nil {
			if !ok {
				return nil
			}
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
		chunk := shared.UTF8Bytes(frame)
		if d != nil {
			tap.chunks = append(tap.chunks, bytes.Clone(chunk))
			snapshot.PayloadBytes += int64(len(chunk))
		}
		if _, err := w.Write(chunk); err != nil {
			msg := err.Error()
			snapshot.StreamError = &msg
			return err
		}
		flush()
	}
}
