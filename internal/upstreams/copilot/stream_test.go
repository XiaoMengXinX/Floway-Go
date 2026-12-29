package copilot

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/copilot/fixture"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type guardedResponse struct {
	reads  int
	closed chan struct{}
}

func (b *guardedResponse) Read(buf []byte) (int, error) {
	b.reads++
	if b.reads > 1 {
		return 0, errors.New("read after whitespace overflow")
	}
	event := "data: " + `{"id":"r","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"` + strings.Repeat(`\n`, 21) + `"}}]}}]}` + "\n\n"
	return copy(buf, event), nil
}

func (b *guardedResponse) Close() error { close(b.closed); return nil }

func TestWhitespaceOverflowClosesStream(t *testing.T) {
	defer ClearInProcessTokenCache()
	compiled, err := pipeline.Compile(Pipelines[core.OpenAIChatCompletions])
	if err != nil {
		t.Fatal(err)
	}
	user := j.NewObject(j.M("login", "synthetic"), j.M("avatar_url", ""), j.M("name", nil), j.M("id", j.Int(1)))
	cfg := j.NewObject(j.M("githubHost", "github.com"), j.M("githubToken", "synthetic"), j.M("user", user))
	up := &shared.UpstreamSnapshot{Kind: "copilot", ID: "stream", Version: 1, Config: cfg}
	token := j.NewObject(j.M("token", "synthetic"), j.M("expiresAt", j.Int(4102444800)), j.M("baseUrl", "https://test.example"))
	state := j.NewObject(j.M("copilotToken", token))
	mock := &fixture.Mock{Row: j.NewObject(j.M("state", state), j.M("version", j.Int(1))), Trace: j.NewArray()}
	raw := j.NewObject(j.M("id", "wire"), j.M("supported_endpoints", j.NewArray("/chat/completions")))
	model := j.NewObject(j.M("upstreamModelId", "wire"), j.M("upstreamData", j.NewObject(j.M("rawModels", j.NewArray(raw)))))
	req := pipeline.NewRecord(core.Upstream.Of(up), core.RequestModel.Of(model), core.ObjectPayload.Of(j.NewObject(j.M("messages", j.NewArray()))))
	body := &guardedResponse{closed: make(chan struct{})}
	fetch := func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
		return &httpx.Response{Status: 200, Headers: httpx.NewHeaders([]httpx.HeaderLine{{Name: "content-type", Value: "text/event-stream"}}), Body: body}, nil
	}
	host := pipeline.NewHost(t.Context(), pipeline.HostOptions{Assertions: pipeline.AssertAlways})
	call := host.Run(compiled, req, &core.UpstreamServices{Repo: mock.Repo(), Fetcher: func(*shared.UpstreamSnapshot) httpx.Fetcher { return fetch }})
	defer func() {
		if err := errors.Join(host.Cancel(call), host.Close()); err != nil {
			t.Error(err)
		}
		host.DrainBackground()
	}()
	res, err := call.Wait()
	if err != nil {
		t.Fatal(err)
	}
	response := core.Response.Get(res)
	if !response.OK() {
		t.Fatal(response.Err)
	}
	reader, err := response.Value.Body.(pipeline.Stream[*j.Object]).Open(host)
	if err != nil {
		t.Fatal(err)
	}
	item, ok, err := reader.Next()
	var failure *common.StreamError
	if err != nil || !ok || !errors.As(item.Err, &failure) || failure.Kind != common.StreamIncomplete {
		t.Fatalf("overflow: %+v, ok=%v, err=%v", item, ok, err)
	}
	if _, ok, err := reader.Next(); ok || err != nil {
		t.Fatalf("end of stream: ok=%v, err=%v", ok, err)
	}
	<-body.closed
	if body.reads != 1 {
		t.Fatalf("reads=%d", body.reads)
	}
}
