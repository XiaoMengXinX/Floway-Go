package azure

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type responseBody struct{ closed bool }

func (*responseBody) Read([]byte) (int, error) { return 0, io.EOF }
func (b *responseBody) Close() error           { b.closed = true; return nil }

// Two calls share the snapshot, but each owns its response stream.
func TestCancelUnopenedStreams(t *testing.T) {
	compiled, err := pipeline.Compile(Pipelines[core.OpenAIChatCompletions])
	if err != nil {
		t.Fatal(err)
	}
	snapshot := &shared.UpstreamSnapshot{Kind: "azure", Config: jsonx.NewObject(jsonx.M("apiKey", "test"), jsonx.M("endpoint", "https://test.openai.azure.com"))}
	req := pipeline.NewRecord(core.Upstream.Of(snapshot), core.RequestModel.Of(jsonx.NewObject(jsonx.M("upstreamModelId", "dep"))), core.ObjectPayload.Of(jsonx.NewObject(jsonx.M("messages", jsonx.NewArray()))))
	for _, name := range []string{"first", "second"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			reader := new(responseBody)
			fetch := func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
				return &httpx.Response{Status: 200, Headers: httpx.NewHeaders([]httpx.HeaderLine{{Name: "content-type", Value: "text/event-stream"}}), Body: reader}, nil
			}
			host := pipeline.NewHost(t.Context(), pipeline.HostOptions{})
			call := host.Run(compiled, req, &core.UpstreamServices{Fetcher: func(*shared.UpstreamSnapshot) httpx.Fetcher { return fetch }})
			response, err := call.Wait()
			cleanup := errors.Join(host.Cancel(call), host.Close())
			host.DrainBackground()
			if err != nil || cleanup != nil {
				t.Fatal(errors.Join(err, cleanup))
			}
			result := core.Response.Get(response)
			if !pipeline.IsResource(result.Value.Body) {
				t.Fatalf("expected streaming response, got %v", result.Err)
			}
			if !reader.closed {
				t.Fatal("body still open")
			}
		})
	}
}
