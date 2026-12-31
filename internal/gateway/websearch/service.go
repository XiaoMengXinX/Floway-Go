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
	return s.runSearch(ctx, b, keyID, request, "results", Backend.Search)
}

func (s *Service) SearchImages(ctx context.Context, b *ConfiguredBackend, keyID string, request *j.Object) (*j.Object, error) {
	return s.runSearch(ctx, b, keyID, request, "images", Backend.SearchImages)
}

func (s *Service) runSearch(ctx context.Context, b *ConfiguredBackend, keyID string, request *j.Object, resultField string, execute func(Backend, context.Context, *j.Object) (*j.Object, error)) (*j.Object, error) {
	if _, invalid := validateWebSearchQuery(stringField(request, "query")); invalid != nil {
		return invalid, nil
	}
	scope := readDomainScope(request, stringsOf(array(request.Field("queryDomains"))))
	allowed := intersectAllowedDomains(domainHints(scope.allowed, false), scope.query)
	if allowed != nil && len(allowed) == 0 {
		return success(resultField, j.NewArray()), nil
	}
	backendRequest := request.ShallowCopy()
	backendRequest.Delete("queryDomains")
	if allowed != nil {
		backendRequest.Set("allowedDomains", stringArray(allowed))
	}
	if blocked := domainHints(scope.blocked, true); len(blocked) > 0 {
		backendRequest.Set("blockedDomains", stringArray(blocked))
	} else if scope.blocked != nil {
		backendRequest.Delete("blockedDomains")
	}
	defer s.recordUsage(ctx, b, keyID, "search", nil)
	result, err := execute(b.Impl, ctx, backendRequest)
	if err != nil || result.Field("type") != "ok" {
		return result, err
	}
	rows := j.NewArray()
	changed := false
	for _, value := range array(result.Field(resultField)).All() {
		row := object(value)
		url := stringField(row, "source")
		if resultField == "images" {
			url = stringField(row, "imageUrl")
		}
		if scope.restricted() {
			if !scope.allows(url, row.Field("destinationHost")) {
				changed = true
				continue
			}
			if resultField == "images" {
				if source, ok := row.String("sourceUrl"); ok && !scope.allows(source, j.Undefined) {
					changed = true
					continue
				}
			}
		}
		if row.Has("destinationHost") {
			changed = true
			row = row.ShallowCopy()
			row.Delete("destinationHost")
		}
		rows.Append(row)
	}
	if !changed {
		return result, nil
	}
	out := result.ShallowCopy()
	out.Set(resultField, rows)
	return out, nil
}

type indexedPageBackend interface {
	FetchIndexedPage(context.Context, *j.Object) (*j.Object, error)
}

func (s *Service) FetchPage(ctx context.Context, b *ConfiguredBackend, keyID string, request *j.Object) (*j.Object, error) {
	return s.fetchPages(ctx, b, keyID, request, b.Impl.FetchPage)
}

func (s *Service) fetchIndexedPages(ctx context.Context, b *ConfiguredBackend, keyID string, request *j.Object) (*j.Object, error) {
	indexed, ok := b.Impl.(indexedPageBackend)
	if !ok {
		return unavailable("The configured search backend cannot retrieve pages without live access."), nil
	}
	return s.fetchPages(ctx, b, keyID, request, indexed.FetchIndexedPage)
}

func (s *Service) fetchPages(ctx context.Context, b *ConfiguredBackend, keyID string, request *j.Object, fetch func(context.Context, *j.Object) (*j.Object, error)) (*j.Object, error) {
	count := int64(array(request.Field("urls")).Len())
	defer s.recordUsage(ctx, b, keyID, "fetch_page", &count)
	return fetch(ctx, request)
}

type SessionOptions struct {
	APIKeyID                   string
	Filters                    *j.Object
	IncludeSearchActionSources bool
	ResponseLength             string
}

type Session struct {
	SessionOptions
	GetBackend     func(context.Context) (*ConfiguredBackend, error)
	PageCache      *j.Object
	service        *Service
	executionCache *executionPageCache
}

func (s *Service) CreateSession(options SessionOptions) *Session {
	return &Session{SessionOptions: options, GetBackend: s.ResolveBackend, PageCache: j.NewInsertionOrderedObject(), service: s, executionCache: &executionPageCache{pages: make(map[executionCacheKey]SearchPage)}}
}
