package openairesponses

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	gemini "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chat/geminigeneratecontent"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/image"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/search"
	ws "github.com/XiaoMengXinX/Floway-Go/internal/gateway/websearch"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

type hostedMock struct {
	platform.FileStore
	requests             atomic.Int64
	files, fetch, search *j.Object
	trace                func(*j.Array)
}

func (m *hostedMock) GetConfig(context.Context) (any, error) {
	config := ws.ParseWebSearchConfigDefault().Object()
	config.Assign(obj(m.search, "config"))
	return config, nil
}
func (*hostedMock) SaveConfig(context.Context, contracts.WebSearchConfig) error {
	return errors.New("unexpected search config write")
}
func (m *hostedMock) Record(_ context.Context, usage contracts.WebSearchUsageRecord) error {
	m.requests.Add(usage.Requests)
	return nil
}
func (m *hostedMock) reply(ctx context.Context, key, kind string, req *j.Object) (*j.Object, error) {
	// The trace is a JSON snapshot. A backend still sees own undefined fields.
	snapshot := j.NewObject()
	for key, value := range req.All() {
		snapshot.Set(key, value)
	}
	m.trace(j.NewArray(kind, snapshot))
	reply := obj(m.search, key)
	if key != "pages" {
		reply = obj(reply, str(req, "query"))
	}
	if reply.Field("wait") == "abort" {
		<-ctx.Done()
		return nil, context.Cause(ctx)
	}
	if ms, ok := j.ReadSafeInteger(reply.Field("sleepMs")); ok {
		select {
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		case <-time.After(time.Duration(ms) * time.Millisecond):
		}
	}
	if message, ok := reply.String("error"); ok {
		return nil, errors.New(message)
	}
	return obj(reply, "result"), nil
}
func (m *hostedMock) Search(ctx context.Context, req *j.Object) (*j.Object, error) {
	return m.reply(ctx, "queries", "search", req)
}
func (m *hostedMock) SearchImages(ctx context.Context, req *j.Object) (*j.Object, error) {
	return m.reply(ctx, "images", "searchImages", req)
}
func (m *hostedMock) FetchPage(ctx context.Context, req *j.Object) (*j.Object, error) {
	return m.reply(ctx, "pages", "fetchPage", req)
}
func (m *hostedMock) external(_ context.Context, url *weburl.URL) (*httpx.Response, error) {
	m.trace(j.NewArray("fetch", url.String()))
	response := obj(m.fetch, url.String())
	if message, ok := response.String("error"); ok {
		return nil, errors.New(message)
	}
	status, ok := j.ReadSafeInteger(response.Field("status"))
	if !ok {
		status = 200
	}
	var headers []httpx.HeaderLine
	for name, value := range obj(response, "headers").All() {
		headers = append(headers, httpx.HeaderLine{Name: name, Value: value.(string)})
	}
	data, err := base64.StdEncoding.DecodeString(str(response, "bodyBase64"))
	if err != nil {
		return nil, err
	}
	return &httpx.Response{Status: int(status), Headers: httpx.NewHeaders(headers), Body: io.NopCloser(bytes.NewReader(data))}, nil
}
func (m *hostedMock) file(key string) ([]byte, error) {
	text, ok := m.files.String(key)
	if !ok {
		return nil, nil
	}
	return base64.StdEncoding.DecodeString(text)
}
func (m *hostedMock) Get(_ context.Context, key string) ([]byte, error) {
	m.trace(j.NewArray("file.get", key))
	return m.file(key)
}
func (m *hostedMock) GetRange(_ context.Context, key string, offset, length int64) ([]byte, error) {
	m.trace(j.NewArray("file.get", key, j.NewObject(j.M("offset", j.Int(offset)), j.M("length", j.Int(length)))))
	data, err := m.file(key)
	if err != nil || data == nil {
		return nil, err
	}
	return data[offset:min(int64(len(data)), offset+length)], nil
}
func (m *hostedMock) GetStream(_ context.Context, key string) (io.ReadCloser, error) {
	m.trace(j.NewArray("file.getStream", key))
	data, err := m.file(key)
	if data == nil || err != nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}
func (m *hostedMock) CompressToWebP(_ context.Context, data []byte, _ *platform.ImageSize) ([]byte, error) {
	m.trace(j.NewArray("image.compressToWebp", data, nil))
	return fmt.Appendf(nil, "webp:%d", len(data)), nil
}

var configureHostedGraph = sync.OnceValue(func() error {
	routes := image.NewRoutes(gemini.Target)
	entries := make(map[core.ProtocolOp]*p.Compiled)
	for op, definition := range map[core.ProtocolOp]*p.Pipeline{core.AlphaSearch: search.AlphaSearchSubRequestPipeline, core.OpenAIImagesGenerations: routes.GenerationsSubRequest, core.OpenAIImagesEdits: routes.EditsSubRequest} {
		entry, err := p.Compile(definition)
		if err != nil {
			return err
		}
		entries[op] = entry
	}
	SetHostedSubRequestResolver(func(op core.ProtocolOp) (*p.Compiled, error) { return entries[op], nil })
	return nil
})

func configureHostedScenario(t *testing.T, args *j.Object, services *common.GatewayServices, trace func(*j.Array)) *hostedMock {
	t.Helper()
	if err := configureHostedGraph(); err != nil {
		t.Fatal(err)
	}
	mock := &hostedMock{search: obj(args, "search"), fetch: obj(args, "fetch"), files: obj(args, "files"), trace: trace}
	local := ws.CreateLocalWebSearchService(ws.ServiceOptions{Store: mock})
	backend, err := local.ResolveBackend(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if mock.search != nil && mock.search.Field("disabled") != true {
		*backend = ws.ConfiguredBackend{Type: "enabled", Backend: "tavily", Impl: mock}
	}
	configure := func(s *common.GatewayServices) {
		s.LocalWebSearch = local
		s.ExternalResourceFetcher = mock.external
		s.ImageProcessor = mock
		if mock.files != nil {
			s.FileStore = mock
			s.UpstreamServices.FileStore = mock
		}
	}
	configure(services)
	sub := services.SubRequestServices
	services.SubRequestServices = func() *common.GatewayServices {
		s := sub()
		configure(s)
		return s
	}
	return mock
}
