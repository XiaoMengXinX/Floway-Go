package websearch

import (
	"context"
	"fmt"
	"sync"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// SearchOperation IDs are local to a single execution, not public call IDs.
type SearchOperation struct {
	ID                  int
	Kind                string
	Query, URL, Pattern string
	Domains             []string
	RecencyDays         *float64
}
type SearchLimits struct {
	MaxResults, MaxImageResults *int64
	MaxPageBytes                j.Value
}
type SearchRequestIR struct {
	Operations   []SearchOperation
	Filters      *j.Object
	Limits       SearchLimits
	OnDispatched func()
}
type SearchStatus string

const (
	SearchOK      SearchStatus = "ok"
	SearchSkipped SearchStatus = "skipped"
	SearchFailed  SearchStatus = "failed"
)

type SearchFailureScope string

const (
	ConfigurationFailure SearchFailureScope = "configuration"
	BatchFailure         SearchFailureScope = "batch"
	OperationFailure     SearchFailureScope = "operation"
)

type SearchError struct {
	Scope   SearchFailureScope
	Code    string
	Message *string
}

func (e SearchError) Detail() string {
	if e.Message != nil {
		return *e.Message
	}
	return e.Code
}

type SearchTextBlock struct{ Text string }
type SearchHit struct {
	URL, Title string
	Content    []SearchTextBlock
	PageAge    *string
}
type SearchImage struct {
	ImageURL                              string
	SourceURL, Title, Domain, Description *string
}
type SearchPage struct {
	RequestedURL, ReturnedURL, Content string
	Title                              *string
	Truncated                          bool
	FullContentBytes                   j.Value
}
type SearchMatch struct{ Before, Matched, After string }
type SearchOutcome struct {
	OperationID int
	Kind        string
	Status      SearchStatus
	Error       *SearchError
	Hits        []SearchHit
	Images      []SearchImage
	Page        *SearchPage
	Matches     []SearchMatch
}
type SearchResultIR struct{ Outcomes []SearchOutcome }

func (r SearchResultIR) Require(index, id int) (SearchOutcome, error) {
	if index >= 0 && index < len(r.Outcomes) && r.Outcomes[index].OperationID == id {
		return r.Outcomes[index], nil
	}
	return SearchOutcome{}, fmt.Errorf("expected search operation %d at index %d", id, index)
}
func (o SearchOutcome) Detail() string {
	if o.Status == SearchSkipped {
		return "Blocked by tool filters"
	}
	if o.Error == nil {
		return ""
	}
	if o.Error.Code == "missing_page" {
		return "No page returned"
	}
	return o.Error.Detail()
}
func optString(o *j.Object, key string) *string {
	if s, ok := o.String(key); ok {
		return &s
	}
	return nil
}
func backendFailure(scope SearchFailureScope, raw *j.Object) *SearchError {
	return &SearchError{Scope: scope, Code: stringField(raw, "errorCode"), Message: optString(raw, "message")}
}
func operationFailure(op SearchOperation, scope SearchFailureScope, code string, msg *string) SearchOutcome {
	return SearchOutcome{OperationID: op.ID, Kind: op.Kind, Status: SearchFailed, Error: &SearchError{Scope: scope, Code: code, Message: msg}}
}
func skippedOutcome(op SearchOperation) SearchOutcome {
	return SearchOutcome{OperationID: op.ID, Kind: op.Kind, Status: SearchSkipped}
}
func configFailure(op SearchOperation, b *ConfiguredBackend) SearchOutcome {
	msg := "Web search backend is not configured on this gateway."
	if b.Type == "missing-credential" {
		msg = fmt.Sprintf("Web search backend %s is missing its credential on this gateway.", b.Backend)
	}
	return operationFailure(op, ConfigurationFailure, "unavailable", &msg)
}
func queryRequest(op SearchOperation, req SearchRequestIR) *j.Object {
	q := j.NewObject(j.M("query", op.Query))
	for _, key := range []string{"allowedDomains", "blockedDomains", "userLocation", "language", "publishedAfter", "publishedBefore", "indexOnly"} {
		q.Set(key, req.Filters.Field(key))
	}
	if op.Domains != nil {
		q.Set("queryDomains", stringArray(op.Domains))
	}
	if op.RecencyDays != nil {
		q.Set("recencyDays", j.Float(*op.RecencyDays))
	}
	limit := req.Limits.MaxResults
	if op.Kind == "image-search" && req.Limits.MaxImageResults != nil {
		limit = req.Limits.MaxImageResults
	}
	if limit != nil {
		q.Set("maxResults", j.Int(*limit))
	}
	return q
}
func querySkipped(op SearchOperation, q *j.Object) bool {
	scope := readDomainScope(q, stringsOf(array(q.Field("queryDomains"))))
	allowed := intersectAllowedDomains(domainHints(scope.allowed, false), scope.query)
	n, ok := j.ReadSafeInteger(q.Field("maxResults"))
	return allowed != nil && len(allowed) == 0 || op.Kind == "image-search" && ok && n == 0
}
func SearchQuerySkipped(op SearchOperation, req SearchRequestIR) bool {
	return querySkipped(op, queryRequest(op, req))
}
func QueryOutcomeFromBackend(op SearchOperation, raw *j.Object) SearchOutcome {
	o := SearchOutcome{OperationID: op.ID, Kind: op.Kind, Status: SearchOK}
	if raw.Field("type") == "error" {
		o.Status = SearchFailed
		o.Error = backendFailure(OperationFailure, raw)
		return o
	}
	if op.Kind == "image-search" {
		for _, v := range array(raw.Field("images")).All() {
			x := object(v)
			o.Images = append(o.Images, SearchImage{ImageURL: stringField(x, "imageUrl"), SourceURL: optString(x, "sourceUrl"), Title: optString(x, "title"), Domain: optString(x, "domain"), Description: optString(x, "description")})
		}
	} else {
		for _, v := range array(raw.Field("results")).All() {
			x := object(v)
			hit := SearchHit{URL: stringField(x, "source"), Title: stringField(x, "title"), PageAge: optString(x, "pageAge")}
			for _, c := range array(x.Field("content")).All() {
				hit.Content = append(hit.Content, SearchTextBlock{Text: stringField(object(c), "text")})
			}
			o.Hits = append(o.Hits, hit)
		}
	}
	return o
}
func (h SearchHit) Object() *j.Object {
	o := j.NewObject(j.M("source", h.URL), j.M("title", h.Title))
	if h.PageAge != nil {
		o.Set("pageAge", *h.PageAge)
	}
	content := j.NewArray()
	for _, b := range h.Content {
		content.Append(j.NewObject(j.M("type", "text"), j.M("text", b.Text)))
	}
	o.Set("content", content)
	return o
}
func (i SearchImage) Object() *j.Object {
	o := j.NewObject(j.M("imageUrl", i.ImageURL))
	for _, v := range []struct {
		key   string
		value *string
	}{{"sourceUrl", i.SourceURL}, {"title", i.Title}, {"domain", i.Domain}, {"description", i.Description}} {
		if v.value != nil {
			o.Set(v.key, *v.value)
		}
	}
	return o
}
func readPage(url string, raw *j.Object) *SearchPage {
	return &SearchPage{RequestedURL: url, ReturnedURL: stringField(raw, "url"), Title: optString(raw, "title"), Content: stringField(raw, "content"), Truncated: raw.Field("truncated") == true, FullContentBytes: raw.Field("fullContentBytes")}
}
func findPageMatches(p *SearchPage, pattern string) []SearchMatch {
	matches := FindMatches(p.Content, pattern, 10, 200)
	out := make([]SearchMatch, 0, matches.Len())
	for _, v := range matches.All() {
		x := object(v)
		out = append(out, SearchMatch{stringField(x, "before"), stringField(x, "matched"), stringField(x, "after")})
	}
	return out
}

type executionCacheKey struct {
	indexed  bool
	maxBytes float64
	url      string
}
type executionPageCache struct {
	mu    sync.Mutex
	pages map[executionCacheKey]SearchPage
}

func (c *executionPageCache) get(key executionCacheKey) (SearchPage, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.pages[key]
	return p, ok
}
func (c *executionPageCache) set(key executionCacheKey, p SearchPage) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pages[key] = p
}
func requestCanceled(ctx context.Context) error {
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	return nil
}
func (s *Session) executeQuery(ctx context.Context, op SearchOperation, req SearchRequestIR) (SearchOutcome, error) {
	q := queryRequest(op, req)
	if querySkipped(op, q) {
		return skippedOutcome(op), nil
	}
	b, err := s.GetBackend(ctx)
	if err != nil {
		return SearchOutcome{}, err
	}
	if err = requestCanceled(ctx); err != nil {
		return SearchOutcome{}, err
	}
	if b.Type != "enabled" {
		return configFailure(op, b), nil
	}
	switch b.Impl.(type) {
	case *jina, *microsoft, *tavily:
	default:
		advanceDispatch(ctx)
	}
	run := s.service.Search
	if op.Kind == "image-search" {
		run = s.service.SearchImages
	}
	raw, err := run(ctx, b, s.APIKeyID, q)
	if err != nil {
		return SearchOutcome{}, err
	}
	return QueryOutcomeFromBackend(op, raw), nil
}
func ResolvePageOutcomes(ops []SearchOperation, raw *j.Object) []SearchOutcome {
	out := make([]SearchOutcome, len(ops))
	if raw.Field("type") == "error" {
		for i, op := range ops {
			out[i] = SearchOutcome{OperationID: op.ID, Kind: op.Kind, Status: SearchFailed, Error: backendFailure(BatchFailure, raw)}
		}
		return out
	}
	urls := make([]string, len(ops))
	for i, op := range ops {
		urls[i] = op.URL
	}
	matches := MatchPageResults(urls, raw)
	for i, op := range ops {
		m := matches[i]
		switch {
		case m.Failure != nil:
			out[i] = SearchOutcome{OperationID: op.ID, Kind: op.Kind, Status: SearchFailed, Error: backendFailure(OperationFailure, m.Failure)}
		case m.Page == nil:
			out[i] = operationFailure(op, OperationFailure, "missing_page", nil)
		default:
			out[i] = SearchOutcome{OperationID: op.ID, Kind: op.Kind, Status: SearchOK, Page: readPage(op.URL, m.Page)}
		}
	}
	return out
}
func (s *Session) executePages(ctx context.Context, ops []SearchOperation, req SearchRequestIR) (map[string]SearchOutcome, error) {
	out := make(map[string]SearchOutcome)
	size := req.Limits.MaxPageBytes
	if size == nil {
		size = j.Undefined
	}
	maxBytes, err := ResolveFetchPageMaxBytes(size)
	if err != nil {
		return nil, err
	}
	indexed := req.Filters.Field("indexOnly") == true
	domains := readDomainScope(req.Filters, nil)
	cache := s.executionCache
	if cache == nil {
		cache = &executionPageCache{pages: make(map[executionCacheKey]SearchPage)}
	}
	allows := func(url string) bool { return domains.allows(url, j.Undefined) }
	seen := map[string]bool{}
	var pending []SearchOperation
	for _, op := range ops {
		if seen[op.URL] {
			continue
		}
		seen[op.URL] = true
		if !isURL(op.URL) || !allows(op.URL) {
			out[op.URL] = skippedOutcome(op)
			continue
		}
		if p, ok := cache.get(executionCacheKey{indexed, maxBytes, op.URL}); ok {
			if p.ReturnedURL != op.URL && !allows(p.ReturnedURL) {
				out[op.URL] = skippedOutcome(op)
			} else {
				out[op.URL] = SearchOutcome{Status: SearchOK, Page: &p}
			}
			continue
		}
		pending = append(pending, op)
	}
	if len(pending) == 0 {
		return out, nil
	}
	b, err := s.GetBackend(ctx)
	if err != nil {
		return nil, err
	}
	if err = requestCanceled(ctx); err != nil {
		return nil, err
	}
	if b.Type != "enabled" {
		for _, op := range pending {
			out[op.URL] = configFailure(op, b)
		}
		return out, nil
	}
	fetch := s.service.FetchPage
	if indexed {
		if _, ok := b.Impl.(indexedPageBackend); !ok {
			msg := "The configured search backend cannot retrieve pages without live access."
			for _, op := range pending {
				out[op.URL] = operationFailure(op, BatchFailure, "unavailable", &msg)
			}
			return out, nil
		}
		fetch = s.service.fetchIndexedPages
	}
	urls := j.NewArray()
	for _, op := range pending {
		urls.Append(op.URL)
	}
	if req.OnDispatched != nil {
		req.OnDispatched()
	}
	raw, err := fetch(ctx, b, s.APIKeyID, j.NewObject(j.M("urls", urls), j.M("maxBytes", j.Float(maxBytes))))
	if err != nil {
		return nil, err
	}
	if err = requestCanceled(ctx); err != nil {
		return nil, err
	}
	for i, result := range ResolvePageOutcomes(pending, raw) {
		url := pending[i].URL
		if result.Status == SearchOK {
			if result.Page.ReturnedURL != url && !allows(result.Page.ReturnedURL) {
				result = skippedOutcome(pending[i])
			} else {
				cache.set(executionCacheKey{indexed, maxBytes, url}, *result.Page)
			}
		}
		out[url] = result
	}
	return out, nil
}

// Execute loads pages first, then starts independently attributed queries.
func (s *Session) Execute(ctx context.Context, req SearchRequestIR) (SearchResultIR, error) {
	original := req.OnDispatched
	notify := sync.OnceFunc(func() {
		if original != nil {
			original()
		}
	})
	req.OnDispatched = notify
	defer notify()
	if err := requestCanceled(ctx); err != nil {
		return SearchResultIR{}, err
	}
	out := SearchResultIR{Outcomes: make([]SearchOutcome, len(req.Operations))}
	var pageOps []SearchOperation
	for _, op := range req.Operations {
		switch op.Kind {
		case "open", "find":
			pageOps = append(pageOps, op)
		case "search", "image-search":
		default:
			return SearchResultIR{}, fmt.Errorf("invalid search operation %q", op.Kind)
		}
	}
	var pages map[string]SearchOutcome
	var err error
	if len(pageOps) > 0 {
		pages, err = s.executePages(ctx, pageOps, req)
		if err != nil {
			return SearchResultIR{}, err
		}
	}
	type completion struct {
		index int
		out   SearchOutcome
		err   error
	}
	done := make(chan completion, len(req.Operations))
	count := 0
	for i, op := range req.Operations {
		if op.Kind == "open" || op.Kind == "find" {
			item := pages[op.URL]
			item.OperationID = op.ID
			item.Kind = op.Kind
			if item.Status == SearchOK && op.Kind == "find" {
				item.Matches = findPageMatches(item.Page, op.Pattern)
				item.Page = nil
			}
			out.Outcomes[i] = item
		} else {
			count++
			startDispatch(ctx, func(ctx context.Context) { v, e := s.executeQuery(ctx, op, req); done <- completion{i, v, e} })
		}
	}
	notify()
	for range count {
		r := <-done
		if r.err != nil {
			return SearchResultIR{}, r.err
		}
		out.Outcomes[r.index] = r.out
	}
	if err = requestCanceled(ctx); err != nil {
		return SearchResultIR{}, err
	}
	return out, nil
}

func (s *Session) RequestForCommands(ops []Operation) SearchRequestIR {
	req := SearchRequestIR{Filters: s.Filters}
	if s.ResponseLength != "" {
		n := int64(MaxResultsForResponseLength(s.ResponseLength))
		req.Limits.MaxResults = &n
	} else if n, ok := j.ReadSafeInteger(s.Filters.Field("maxResults")); ok {
		req.Limits.MaxResults = &n
	}
	if n, ok := j.ReadSafeInteger(s.Filters.Field("maxImageResults")); ok {
		req.Limits.MaxImageResults = &n
	}
	req.Limits.MaxPageBytes = s.Filters.Field("maxPageBytes")
	for i, op := range ops {
		if op.Error == "" && (op.Kind == "search" || op.Kind == "image-search" || op.Kind == "open" || op.Kind == "find") {
			req.Operations = append(req.Operations, SearchOperation{ID: i, Kind: op.Kind, Query: op.Query, URL: op.URL, Pattern: op.Pattern, Domains: op.Domains, RecencyDays: op.RecencyDays})
		}
	}
	return req
}
