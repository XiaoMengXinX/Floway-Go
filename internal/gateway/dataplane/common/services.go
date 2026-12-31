package common

import (
	"context"
	"sync"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dial"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/websearch"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

type GatewayAuth struct {
	User           *repo.User
	APIKey         *repo.APIKey
	UpstreamIDs    []string
	ClientSettings *contracts.ClientSettings

	mu                     sync.Mutex
	responsesContentHasher repo.OpenAIResponsesContentHasher
}

func ResponsesContentHasherFor(auth *GatewayAuth) (repo.OpenAIResponsesContentHasher, error) {
	auth.mu.Lock()
	defer auth.mu.Unlock()
	if auth.responsesContentHasher == nil {
		h, err := repo.NewOpenAIResponsesContentHasher(auth.APIKey.ServerSecret)
		if err != nil {
			return nil, err
		}
		auth.responsesContentHasher = h
	}
	return auth.responsesContentHasher, nil
}

type scopedResponsesSessionStore struct {
	backend         repo.UpstreamResponsesStateBackend
	apiKeyID        string
	getPrefixHasher func() openairesponses.Hasher
}

func (s scopedResponsesSessionStore) PrefixHasher() openairesponses.Hasher {
	return s.getPrefixHasher()
}

func (s scopedResponsesSessionStore) LookupLongestPrefix(ctx context.Context, upstreamID string, hashes []string, nowMs float64) (*core.ResponsesSessionRecord, error) {
	match, err := s.backend.LookupLongestPrefix(ctx, upstreamID, s.apiKeyID, hashes, int64(nowMs))
	if err != nil || match == nil {
		return nil, err
	}
	return &core.ResponsesSessionRecord{
		UpstreamID: upstreamID, PrefixHash: match.PrefixHash,
		ResponseID: match.ResponseID, ExpiresAt: float64(match.ExpiresAt),
	}, nil
}

func (s scopedResponsesSessionStore) Upsert(ctx context.Context, r core.ResponsesSessionRecord) error {
	return s.backend.Upsert(ctx, repo.StoredUpstreamResponsesState{
		APIKeyID: s.apiKeyID, UpstreamID: r.UpstreamID, PrefixHash: r.PrefixHash,
		ResponseID: r.ResponseID, ExpiresAt: int64(r.ExpiresAt), ParentPrefixHash: r.ParentPrefixHash,
	})
}

func (s scopedResponsesSessionStore) DeleteAncestors(ctx context.Context, upstreamID, prefixHash string) (int, error) {
	n, err := s.backend.DeleteAncestors(ctx, upstreamID, s.apiKeyID, prefixHash)
	return int(n), err
}

type GatewayServices struct {
	ReadInboundBody func(*pipeline.StepScope, pipeline.Record) (pipeline.Record, error)
	core.UpstreamServices
	ClientSignal                     context.Context
	OnRetained                       func() func()
	OnAfterDrain                     func(func(context.Context))
	attempts                         *attemptSet
	Now                              func() time.Time
	Auth                             *GatewayAuth
	StartedAt                        time.Time
	RuntimeLocation                  string
	GatewayRepo                      *repo.Repo
	FileStore                        platform.FileStore
	ImageProcessor                   platform.ImageProcessor
	Dump                             *dump.DumpAccumulator
	EvictMismatchedOutboundWebSocket func(OutboundWebSocketDispatchTarget) error
	ExternalResourceFetcher          platform.ExternalResourceFetcher
	LocalWebSearch                   *websearch.Service
	WithUpstreamKind                 catalog.WithUpstreamKind
	SubRequestServices               func() *GatewayServices
}

func RequestTime(now func() time.Time) time.Time {
	if now != nil {
		return now()
	}
	return time.Now()
}

type GatewayServicesOptions struct {
	ClientSignal            context.Context
	OnRetained              func() func()
	OnAfterDrain            func(func(context.Context))
	Now                     func() time.Time
	Auth                    *GatewayAuth
	StartedAt               time.Time
	RuntimeLocation         string
	Bindings                *gwruntime.Bindings
	Dump                    *dump.DumpAccumulator
	HTTPCapture             core.Capture
	SharedProxyCatalog      *dial.SharedProxyCatalog
	OutboundWebSocket       *OutboundWebSocketSlot
	GracefulInterrupt       core.GracefulInterruptControl
	ExternalResourceFetcher platform.ExternalResourceFetcher
	LocalWebSearch          *websearch.Service
	WithUpstreamKind        catalog.WithUpstreamKind
}

type GatewayWebSocketServices struct {
	ClientSignal   context.Context
	Reauthenticate func(context.Context) (*GatewayAuth, *gwruntime.AuthFailure, error)
	BeginJSONTurn  func(TurnOptions) (JSONTurn, error)
}

type JSONTurn struct {
	Value           jsonx.Value
	ParseError      error
	Services        *GatewayServices
	HasExpiredBlobs func(jsonx.Value) bool
	Finish          func(status *int, referenced func() map[string]bool)
}

type TurnOptions struct {
	Host              *pipeline.Host
	Auth              *GatewayAuth
	Message           httpx.Message
	Schema            *jsonx.SpillSchema
	StartedAt         time.Time
	GracefulInterrupt core.GracefulInterruptControl
}

func NewGatewayServices(o GatewayServicesOptions) *GatewayServices {
	db := o.Bindings.Repo
	if o.HTTPCapture == nil && o.Dump != nil {
		o.HTTPCapture = o.Dump.HTTPCapture
	}
	factory := dial.NewOnDemandDialFactory(dial.Stores{Proxies: db.Proxies, Backoffs: db.ProxyBackoffs}, &o.RuntimeLocation, o.SharedProxyCatalog)
	if o.ExternalResourceFetcher == nil {
		o.ExternalResourceFetcher = o.Bindings.ExternalResourceFetcher
	}
	if o.LocalWebSearch == nil {
		o.LocalWebSearch = websearch.CreateLocalWebSearchService(websearch.ServiceOptions{Store: websearch.RepoStore{Repo: db}})
	}
	auth := o.Auth
	session := scopedResponsesSessionStore{
		backend: db.UpstreamResponsesState, apiKeyID: auth.APIKey.ID,
		getPrefixHasher: func() openairesponses.Hasher {
			// PrefixHasher has no error result. A malformed stored secret fails the stage on first use.
			h, err := ResponsesContentHasherFor(auth)
			if err != nil {
				panic(err)
			}
			return h
		},
	}
	s := &GatewayServices{
		ClientSignal: o.ClientSignal, OnRetained: o.OnRetained, OnAfterDrain: o.OnAfterDrain, attempts: new(attemptSet),
		UpstreamServices: core.UpstreamServices{
			Fetcher: factory.Fetcher, Capture: o.HTTPCapture,
			GracefulInterrupt: o.GracefulInterrupt,
			Repo:              catalog.NewRefresher(db).Runtime, ResponsesSession: session,
			FileStore: o.Bindings.FileStore, ImageProcessor: o.Bindings.ImageProcessor,
		},
		Auth: auth, Now: o.Now, StartedAt: o.StartedAt, RuntimeLocation: o.RuntimeLocation,
		GatewayRepo: db, FileStore: o.Bindings.FileStore,
		ImageProcessor: o.Bindings.ImageProcessor, Dump: o.Dump,
		ExternalResourceFetcher: o.ExternalResourceFetcher,
		LocalWebSearch:          o.LocalWebSearch, WithUpstreamKind: o.WithUpstreamKind,
	}
	if o.OutboundWebSocket != nil {
		s.WebSocket = o.OutboundWebSocket
		s.EvictMismatchedOutboundWebSocket = o.OutboundWebSocket.EvictMismatched
	}
	o.Dump = nil
	o.OnRetained = nil
	o.OutboundWebSocket = nil
	o.GracefulInterrupt = nil
	o.SharedProxyCatalog = factory.SharedProxyCatalog
	s.SubRequestServices = func() *GatewayServices {
		child := o
		child.StartedAt = RequestTime(o.Now)
		return NewGatewayServices(child)
	}
	return s
}

func (s *GatewayServices) WithInboundFiles(files platform.FileStore) *GatewayServices {
	next := *s
	next.FileStore = files
	next.UpstreamServices.FileStore = files
	next.SubRequestServices = func() *GatewayServices { return s.SubRequestServices().WithInboundFiles(files) }
	return &next
}

func CollectBlobFileKeys(v jsonx.Value, keys map[string]bool) {
	switch x := v.(type) {
	case jsonx.LazyText:
		for _, chunk := range x.Chunks() {
			if chunk.Blob != nil {
				keys[chunk.Blob.FileKey] = true
			}
		}
	case *jsonx.Array:
		for _, item := range x.All() {
			CollectBlobFileKeys(item, keys)
		}
	case *jsonx.Object:
		for _, item := range x.All() {
			CollectBlobFileKeys(item, keys)
		}
	}
}
