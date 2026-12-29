package core_test

import (
	"context"
	"io"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func operationRequest(payload *jsonx.Object) pipeline.Record {
	return pipeline.NewRecord(
		core.Upstream.Of(&shared.UpstreamSnapshot{ID: "up", Kind: "custom", Config: obj("baseUrl", "https://up.example")}),
		core.RequestModel.Of(obj("upstreamModelId", "m")), core.ObjectPayload.Of(payload))
}

func runOperation(t *testing.T, ctx context.Context, assertions pipeline.AssertionMode, p *pipeline.Pipeline, req pipeline.Record, services *core.UpstreamServices) (*pipeline.Host, core.OperationResult) {
	t.Helper()
	compiled, err := pipeline.Compile(p)
	if err != nil {
		t.Fatal(err)
	}
	host := pipeline.NewHost(ctx, pipeline.HostOptions{Assertions: assertions})
	call := host.Run(compiled, req, services)
	t.Cleanup(func() {
		if err := host.Cancel(call); err != nil {
			t.Error(err)
		}
		if err := host.Close(); err != nil {
			t.Error(err)
		}
		host.DrainBackground()
	})
	response, err := call.Wait()
	if err != nil {
		t.Fatal(err)
	}
	return host, core.Response.Get(response)
}

func operationStream(t *testing.T, result core.OperationResult) pipeline.Stream[*jsonx.Object] {
	t.Helper()
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	stream, ok := pipeline.AsStream[*jsonx.Object](result.Value.Body)
	if !ok {
		t.Fatalf("body: %T", result.Value.Body)
	}
	return stream
}

func openEvents(t *testing.T, host *pipeline.Host, result core.OperationResult) *pipeline.Reader[*jsonx.Object] {
	t.Helper()
	r, err := operationStream(t, result).Open(host)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.Discard(); err != nil {
			t.Error(err)
		}
	})
	return r
}

func mockHTTP(status int, mediaType, body string) *httpx.Response {
	return &httpx.Response{Status: status, Headers: httpx.NewHeaders([]httpx.HeaderLine{{Name: "content-type", Value: mediaType}}), Body: io.NopCloser(strings.NewReader(body))}
}

func runHTTP(t *testing.T, assertions pipeline.AssertionMode, action core.ResponsesAction, payload *jsonx.Object, store core.ResponsesSessionStore, fetch httpx.Fetcher) (*pipeline.Host, core.OperationResult) {
	t.Helper()
	name := "openaiResponses"
	if store != nil {
		name += ":session"
	}
	p, err := scenarioPipeline(name, obj("retentionSeconds", jsonx.Int(60)))
	if err != nil {
		t.Fatal(err)
	}
	req := operationRequest(payload).With(core.Action.Of(action), core.InboundHTTPHeaders.Of(pipeline.Headers{}))
	return runOperation(t, t.Context(), assertions, p, req, &core.UpstreamServices{
		ResponsesSession: store, Fetcher: func(*shared.UpstreamSnapshot) httpx.Fetcher { return fetch },
	})
}

func TestHTTPStreamCustody(t *testing.T) {
	for name, mode := range map[string]pipeline.AssertionMode{"checked": pipeline.AssertAlways, "unchecked": pipeline.AssertNever} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			host, result := runHTTP(t, mode, core.ActionGenerate, jsonx.NewObject(), nil, func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
				return mockHTTP(200, "text/event-stream", "data: {\"type\":\"response.created\"}\n\n"), nil
			})
			item, ok, err := openEvents(t, host, result).Next()
			if err != nil || !ok || item.Err != nil || item.Value.Field("type") != "response.created" {
				t.Fatalf("first read: %+v %v %v", item, ok, err)
			}
		})
	}
}

func TestCompactionReadError(t *testing.T) {
	for _, name := range []string{"read", "discard"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			host, result := runHTTP(t, pipeline.AssertAlways, core.ActionCompact, jsonx.NewObject(), nil, func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
				return mockHTTP(200, "application/json", "{}"), nil
			})
			if name == "discard" {
				if err := host.Discard(operationStream(t, result)); err != nil {
					t.Fatal(err)
				}
				return
			}
			_, _, err := openEvents(t, host, result).Next()
			if err == nil || err.Error() != "Cannot read properties of undefined (reading 'flatMap')" {
				t.Fatalf("first read: %v", err)
			}
		})
	}
}

func TestOpaqueTrailerShortMarker(t *testing.T) {
	t.Parallel()
	if _, _, ok := core.SplitOpaqueTrailer("AA==", -1); ok {
		t.Fatal("accepted short marker")
	}
}

func TestPlainHeaderErrors(t *testing.T) {
	t.Parallel()
	secret := pipeline.NewSecret("synthetic")
	head := core.ResponseHead{Status: 200, Headers: pipeline.Headers{pipeline.Hidden("Content-Type", secret)}}
	_, err := core.DecodeJSONObject(common.BufferedHTTPBody{Kind: common.BodyJSON, Value: jsonx.NewObject()}, head)
	if err == nil || err.Error() != `Header "Content-Type" holds a Secret value and cannot be read as plain text` {
		t.Errorf("decode: %v", err)
	}
	_, err = core.ShapeClaudeCodeRequest(context.Background(), core.ClaudeCodeProfileInput{Headers: pipeline.Headers{pipeline.Hidden("X-Other", secret)}, Payload: jsonx.NewObject()})
	if err == nil || err.Error() != `Header "X-Other" holds a Secret value and cannot be read as plain text` {
		t.Errorf("inbound: %v", err)
	}
}

type delayedCloseBody struct {
	lastReader
	release chan struct{}
}

func (b *delayedCloseBody) Close() error { <-b.release; return b.lastReader.Close() }

func TestHTTPAbortAfterFinalChunk(t *testing.T) {
	for _, cause := range []error{context.Canceled, pipeline.ErrAborted} {
		t.Run(cause.Error(), func(t *testing.T) { testHTTPAbortAfterFinalChunk(t, cause) })
	}
}

func testHTTPAbortAfterFinalChunk(t *testing.T, cause error) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancelCause(t.Context())
		defer cancel(nil)
		p, err := scenarioPipeline("raw", nil)
		if err != nil {
			t.Fatal(err)
		}
		compiled, err := pipeline.Compile(p)
		if err != nil {
			t.Fatal(err)
		}
		host := pipeline.NewHost(ctx, pipeline.HostOptions{})
		defer host.Close()
		body := &delayedCloseBody{release: make(chan struct{})}
		defer close(body.release)
		req := pipeline.NewRecord(core.Upstream.Of(&shared.UpstreamSnapshot{ID: "u"}), core.OutboundHTTPURL.Of("https://up.example"), core.OutboundHTTPMethod.Of("GET"), core.OutboundHTTPHeaders.Of(pipeline.Headers{}), core.OutboundHTTPBody.Of(common.HTTPRequestBody{Kind: common.BodyNone}))
		call := host.Run(compiled, req, &core.UpstreamServices{Fetcher: func(*shared.UpstreamSnapshot) httpx.Fetcher {
			return func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
				res := mockHTTP(200, "text/plain", "")
				res.Body = body
				return res, nil
			}
		}})
		defer host.Cancel(call)
		response, err := call.Wait()
		if err != nil {
			t.Fatal(err)
		}
		raw := core.OutboundHTTPRaw.Get(response)
		if raw.Err != nil {
			t.Fatal(raw.Err)
		}
		reader, err := raw.Value.Body.Open(host)
		if err != nil {
			t.Fatal(err)
		}
		item, ok, err := reader.Next()
		if err != nil || !ok || string(item.Value) != "last" {
			t.Fatalf("chunk: %v %v %v", item, ok, err)
		}
		cancel(cause)
		synctest.Wait()
		pending := reader.Start()
		synctest.Wait()
		select {
		case <-pending.Done():
		default:
			t.Fatal("read waiting for Close")
		}
		item, ok, err = pending.Wait()
		failure, isFailure := item.Err.(*core.TransportFailure)
		if err != nil || !ok || !isFailure || failure.Kind != core.FailureAborted {
			t.Fatalf("abort: %v %v %v", item, ok, err)
		}
	})
}
