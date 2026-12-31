package search

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/completions/routetest"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/websearch"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

type localMock struct {
	websearch.Store
	websearch.Backend
	raw, backend           *j.Object
	abort                  func()
	mu                     sync.Mutex
	calls, usage, sessions *j.Array
}

func (m *localMock) GetConfig(context.Context) (j.Value, error) {
	if msg, ok := m.raw.String("configError"); ok {
		return nil, errors.New(msg)
	}
	config, _ := m.raw.Get("config")
	return config, nil
}

func (m *localMock) Record(_ context.Context, r contracts.WebSearchUsageRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.usage.Append(j.NewObject(j.M("backend", string(r.Backend)), j.M("keyId", r.KeyID), j.M("action", r.Action), j.M("hour", r.Hour), j.M("requests", j.Int(r.Requests))))
	return nil
}

func (m *localMock) reply(method string, req, result *j.Object) (*j.Object, error) {
	m.mu.Lock()
	m.calls.Append(j.NewArray(method, req))
	m.mu.Unlock()
	if result.Field("abort") == true {
		m.abort()
		return nil, errors.New("client gone")
	}
	if msg, ok := result.String("throw"); ok {
		return nil, errors.New(msg)
	}
	return result, nil
}

func (m *localMock) Search(_ context.Context, req *j.Object) (*j.Object, error) {
	search, _ := m.backend.Object("search")
	q, _ := req.String("query")
	reply, _ := search.Object(q)
	return m.reply("search", req, reply)
}

func (m *localMock) SearchImages(_ context.Context, req *j.Object) (*j.Object, error) {
	search, _ := m.backend.Object("searchImages")
	q, _ := req.String("query")
	reply, _ := search.Object(q)
	return m.reply("searchImages", req, reply)
}

func (m *localMock) FetchPage(_ context.Context, req *j.Object) (*j.Object, error) {
	reply, _ := m.backend.Object("fetchPage")
	return m.reply("fetchPage", req, reply)
}

func (m *localMock) session(ctx context.Context, service *websearch.Service, options websearch.SessionOptions) *websearch.Session {
	input := j.NewObject(j.M("filters", options.Filters), j.M("apiKeyId", options.APIKeyID), j.M("includeSearchActionSources", options.IncludeSearchActionSources), j.M("signal", ctx.Done() != nil))
	if options.ResponseLength != "" {
		input.Set("responseLength", options.ResponseLength)
	}
	m.sessions.Append(input)
	session := service.CreateSession(options)
	if m.backend != nil {
		session.GetBackend = func(context.Context) (*websearch.ConfiguredBackend, error) {
			return &websearch.ConfiguredBackend{Type: "enabled", Backend: "tavily", Impl: m}, nil
		}
	}
	return session
}

func TestVectors(t *testing.T) {
	var mock *localMock
	execute := localStage(func(ctx context.Context, s *websearch.Service, o websearch.SessionOptions) *websearch.Session {
		return mock.session(ctx, s, o)
	})
	suite := routetest.Suite{
		Op:         core.AlphaSearch,
		Routes:     map[string]common.GatewayHTTPRoute{"alphaSearch": newRoute(execute)},
		SubRequest: AlphaSearchSubRequestPipeline,
		Search: func(raw *j.Object, abort func()) (*websearch.Service, func() *j.Object) {
			backend, _ := raw.Object("backend")
			mock = &localMock{raw: raw, backend: backend, abort: abort, calls: j.NewArray(), usage: j.NewArray(), sessions: j.NewArray()}
			return websearch.CreateLocalWebSearchService(websearch.ServiceOptions{Store: mock}), func() *j.Object {
				return j.NewObject(j.M("sessions", mock.sessions), j.M("calls", mock.calls), j.M("usage", mock.usage))
			}
		},
	}
	scenario := suite.Scenario(t)
	testvec.RunWith(t, routetest.Options, testvec.Handlers{"scenario-local": scenario, "scenario-parse": scenario, "scenario-passthrough": scenario, "scenario-subRequest": scenario})
}
