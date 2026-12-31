package core_test

import (
	"context"
	"io"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type unendingHTML struct {
	reads  atomic.Int32
	closed atomic.Bool
}

func (b *unendingHTML) Read(p []byte) (int, error) {
	if b.reads.Add(1) > 64 {
		return 0, io.EOF
	}
	return copy(p, strings.Repeat(" ", 1024)), nil
}

func (b *unendingHTML) Close() error {
	b.closed.Store(true)
	return nil
}

func TestStreamingWrongMediaTypeUsesBoundedWireSnippet(t *testing.T) {
	body := new(unendingHTML)
	host, result := runHTTP(t, pipeline.AssertAlways, core.ActionGenerate, jsonx.NewObject(), nil, func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
		return &httpx.Response{Status: 200, Headers: httpx.NewHeaders([]httpx.HeaderLine{{Name: "content-type", Value: "text/html"}}), Body: body}, nil
	})
	if result.Err == nil || !strings.Contains(result.Err.Error(), "instead of text/event-stream") {
		t.Fatalf("expected media-type failure: %v", result.Err)
	}
	if !strings.Contains(result.Err.Error(), strings.Repeat(" ", 1024)+"...[truncated]") {
		t.Fatalf("unexpected diagnostic: %v", result.Err)
	}
	// The pipeline schedules transport disposal asynchronously. Wait for that
	// work before asserting both the total reads and actual closure.
	host.DrainBackground()
	if n := body.reads.Load(); n < 1 || n >= 10 {
		t.Fatalf("read %d chunks of an unending response", n)
	}
	if !body.closed.Load() {
		t.Fatal("wrong-media-type response was not closed")
	}
}

func TestStreamingWrongMediaTypePreservesWireJSONWhitespace(t *testing.T) {
	wire := "{ \"id\" : 9007199254740993 }"
	_, result := runHTTP(t, pipeline.AssertAlways, core.ActionGenerate, jsonx.NewObject(), nil, func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
		return mockHTTP(200, "application/json", wire), nil
	})
	if result.Err == nil || !strings.Contains(result.Err.Error(), "Body: "+wire) {
		t.Fatalf("expected original JSON wire snippet: %v", result.Err)
	}
}

// A bounded wrong-content-type diagnostic intentionally discards unread bytes.
// This isn't a transport error, so a real dump records only bytes read, marked
// incomplete and without an error attributed to the upstream transport.
func TestStreamingWrongMediaTypeCaptureIsIncompleteWithoutTransportError(t *testing.T) {
	body := new(unendingHTML)
	capture := dump.CreateHTTPCapture()
	p, err := scenarioPipeline("openaiResponses", obj("retentionSeconds", jsonx.Int(60)))
	if err != nil {
		t.Fatal(err)
	}
	req := operationRequest(jsonx.NewObject()).With(core.Action.Of(core.ActionGenerate), core.InboundHTTPHeaders.Of(pipeline.Headers{}))
	host, result := runOperation(t, t.Context(), pipeline.AssertAlways, p, req, &core.UpstreamServices{
		Capture: capture.Capture,
		Fetcher: func(*shared.UpstreamSnapshot) httpx.Fetcher {
			return func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
				return &httpx.Response{Status: 200, Headers: httpx.NewHeaders([]httpx.HeaderLine{{Name: "content-type", Value: "text/html"}}), Body: body}, nil
			}
		},
	})
	if result.Err == nil || !strings.Contains(result.Err.Error(), "instead of text/event-stream") {
		t.Fatalf("unexpected diagnostic %v", result.Err)
	}
	host.DrainBackground()
	if err := capture.Finalize(t.Context()); err != nil {
		t.Fatal(err)
	}
	exchanges := capture.Exchanges()
	if len(exchanges) != 1 || exchanges[0].Response == nil {
		t.Fatalf("expected one captured response: %#v", exchanges)
	}
	response := exchanges[0].Response
	if response.Complete || response.Error != nil || response.Body.Length() <= 0 || response.Body.Length() > int64(body.reads.Load())*1024 {
		t.Fatalf("unexpected capture: %#v", response)
	}
	if n := body.reads.Load(); n < 1 || n >= 10 || !body.closed.Load() {
		t.Fatalf("response not closed with bounded reads: %d", n)
	}
}
