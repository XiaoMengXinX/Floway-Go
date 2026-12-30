package websearch

import (
	"context"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type ServiceOptions struct {
	Store          Store
	BackendOptions BackendOptions
	Now            func() time.Time
	LogError       func(string, error)
}

type configLoad struct {
	done   chan struct{}
	config contracts.WebSearchConfig
	err    error
}

// Service shares config and backend resolution within a gateway request.
type Service struct {
	options ServiceOptions
	mu      sync.Mutex
	load    *configLoad
	backend *ConfiguredBackend
}

func CreateLocalWebSearchService(options ServiceOptions) *Service {
	if options.Now == nil {
		options.Now = time.Now
	}
	if options.LogError == nil {
		options.LogError = func(message string, err error) { fmt.Fprintln(os.Stderr, message, err) }
	}
	return &Service{options: options}
}

func (s *Service) LoadConfig(ctx context.Context) (contracts.WebSearchConfig, error) {
	s.mu.Lock()
	if load := s.load; load != nil {
		s.mu.Unlock()
		<-load.done
		return load.config, load.err
	}
	load := &configLoad{done: make(chan struct{})}
	s.load = load
	s.mu.Unlock()
	load.config, load.err = LoadWebSearchConfig(ctx, s.options.Store)
	s.mu.Lock()
	if load.err != nil {
		s.load = nil
	}
	close(load.done)
	s.mu.Unlock()
	return load.config, load.err
}

func (s *Service) ResolveBackend(ctx context.Context) (*ConfiguredBackend, error) {
	config, err := s.LoadConfig(ctx)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.backend == nil {
		s.backend = ResolveConfiguredWebSearchBackend(config, s.options.BackendOptions)
	}
	return s.backend, nil
}

func (s *Service) RecordWebSearchUsage(ctx context.Context, backend contracts.WebSearchBackendName, keyID, action string, requests *int64) error {
	store, err := resolveStore(s.options.Store)
	if err != nil {
		return err
	}
	count := int64(1)
	if requests != nil {
		count = *requests
	}
	return store.Record(context.WithoutCancel(ctx), contracts.WebSearchUsageRecord{Backend: backend, KeyID: keyID, Action: action, Hour: contracts.HourOf(s.options.Now()), Requests: count})
}

func (s *Service) recordUsage(ctx context.Context, b *ConfiguredBackend, keyID, action string, count *int64) {
	if err := s.RecordWebSearchUsage(ctx, b.Backend, keyID, action, count); err != nil {
		s.options.LogError("Web search usage record error:", err)
	}
}

func (s *Service) Search(ctx context.Context, b *ConfiguredBackend, keyID string, request *j.Object) (*j.Object, error) {
	return s.runSearch(ctx, b, keyID, request, Backend.Search)
}

func (s *Service) SearchImages(ctx context.Context, b *ConfiguredBackend, keyID string, request *j.Object) (*j.Object, error) {
	return s.runSearch(ctx, b, keyID, request, Backend.SearchImages)
}

func (s *Service) runSearch(ctx context.Context, b *ConfiguredBackend, keyID string, request *j.Object, execute func(Backend, context.Context, *j.Object) (*j.Object, error)) (*j.Object, error) {
	if _, invalid := validateWebSearchQuery(stringField(request, "query")); invalid != nil {
		return invalid, nil
	}
	defer s.recordUsage(ctx, b, keyID, "search", nil)
	return execute(b.Impl, ctx, request)
}

func (s *Service) FetchPage(ctx context.Context, b *ConfiguredBackend, keyID string, request *j.Object) (*j.Object, error) {
	count := int64(array(request.Field("urls")).Len())
	defer s.recordUsage(ctx, b, keyID, "fetch_page", &count)
	return b.Impl.FetchPage(ctx, request)
}

type SessionOptions struct {
	APIKeyID                   string
	Filters                    *j.Object
	IncludeSearchActionSources bool
	ResponseLength             string
}

type Session struct {
	SessionOptions
	GetBackend func(context.Context) (*ConfiguredBackend, error)
	PageCache  *j.Object
	service    *Service
}

func (s *Service) CreateSession(options SessionOptions) *Session {
	return &Session{SessionOptions: options, GetBackend: s.ResolveBackend, PageCache: j.NewInsertionOrderedObject(), service: s}
}
