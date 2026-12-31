package websearch

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type executionBackend struct {
	Backend
	queries, pages atomic.Int64
	page           func(*j.Object) *j.Object
}

func (b *executionBackend) Search(_ context.Context, q *j.Object) (*j.Object, error) {
	b.queries.Add(1)
	if q.Field("query") == "failed" {
		return failure("too_many_requests", "slow down"), nil
	}
	return success("results", j.NewArray(j.NewObject(j.M("source", "https://allowed.test/"), j.M("title", q.Field("query")), j.M("content", ToWebSearchTextBlocks("content"))))), nil
}
func (b *executionBackend) FetchPage(_ context.Context, q *j.Object) (*j.Object, error) {
	b.pages.Add(1)
	return b.page(q), nil
}
func executionFixture(t *testing.T, b *executionBackend) (*Session, *mockStore) {
	t.Helper()
	store := newMockStore(j.NewObject())
	s := store.service().CreateSession(SessionOptions{APIKeyID: "key"})
	s.GetBackend = func(context.Context) (*ConfiguredBackend, error) {
		return &ConfiguredBackend{Type: "enabled", Backend: contracts.Jina, Impl: b}, nil
	}
	return s, store
}
func TestTypedSearchSkippedBeforeConfigurationOrBilling(t *testing.T) {
	b := &executionBackend{}
	s, store := executionFixture(t, b)
	var resolves int
	s.GetBackend = func(context.Context) (*ConfiguredBackend, error) {
		resolves++
		return nil, errors.New("must not resolve")
	}
	zero := int64(0)
	request := SearchRequestIR{Operations: []SearchOperation{{ID: 42, Kind: "search", Query: "q"}, {ID: 5, Kind: "open", URL: "https://allowed.test/"}, {ID: 9, Kind: "image-search", Query: "q"}}, Filters: j.NewObject(j.M("allowedDomains", j.NewArray())), Limits: SearchLimits{MaxImageResults: &zero}}
	result, err := s.Execute(t.Context(), request)
	if err != nil || len(result.Outcomes) != 3 || resolves != 0 || store.calls.Len() != 0 {
		t.Fatal(result, err, resolves, store.calls.Len())
	}
	for i, o := range result.Outcomes {
		if o.OperationID != request.Operations[i].ID || o.Status != SearchSkipped || o.Error != nil {
			t.Fatal(o)
		}
	}
}
func TestTypedSearchOutcomeScopesAndCache(t *testing.T) {
	const first = "https://allowed.test/start"
	const missing = "https://allowed.test/missing"
	const forbidden = "https://allowed.test/redirect"
	b := &executionBackend{page: func(q *j.Object) *j.Object {
		pages := j.NewArray()
		for _, v := range array(q.Field("urls")).All() {
			switch v {
			case first:
				pages.Append(j.NewObject(j.M("requestedUrl", first), j.M("url", "https://allowed.test/result"), j.M("title", "Title"), j.M("content", "Before needle after"), j.M("truncated", false), j.M("fullContentBytes", j.Int(19))))
			case forbidden:
				pages.Append(j.NewObject(j.M("requestedUrl", forbidden), j.M("url", "https://blocked.test/"), j.M("content", "never expose")))
			}
		}
		return pageResults(pages, j.NewArray())
	}}
	s, store := executionFixture(t, b)
	filters := j.NewObject(j.M("allowedDomains", j.NewArray("allowed.test")))
	req := SearchRequestIR{Filters: filters, Operations: []SearchOperation{{ID: 12, Kind: "open", URL: first}, {ID: 7, Kind: "search", Query: "ok"}, {ID: 5, Kind: "find", URL: first, Pattern: "needle"}, {ID: 3, Kind: "open", URL: missing}, {ID: 8, Kind: "open", URL: forbidden}, {ID: 6, Kind: "search", Query: "failed"}}}
	result, err := s.Execute(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	o := result.Outcomes
	for i, v := range o {
		if v.OperationID != req.Operations[i].ID {
			t.Fatal("operation identity", v)
		}
	}
	if o[0].Status != SearchOK || o[0].Page.ReturnedURL != "https://allowed.test/result" || o[0].Page.RequestedURL != first {
		t.Fatal(o[0])
	}
	if o[1].Status != SearchOK || len(o[1].Hits) != 1 || o[1].Hits[0].Title != "ok" {
		t.Fatal(o[1])
	}
	if o[2].Status != SearchOK || len(o[2].Matches) != 1 || o[2].Matches[0].Matched != "needle" {
		t.Fatal(o[2])
	}
	if o[3].Status != SearchFailed || o[3].Error.Scope != OperationFailure || o[3].Error.Code != "missing_page" {
		t.Fatal(o[3])
	}
	if o[4].Status != SearchSkipped || o[4].Page != nil {
		t.Fatal(o[4])
	}
	if o[5].Status != SearchFailed || o[5].Error.Scope != OperationFailure || o[5].Error.Code != "too_many_requests" {
		t.Fatal(o[5])
	}
	if b.pages.Load() != 1 || b.queries.Load() != 2 || store.calls.Len() != 3 {
		t.Fatal("usage", b.pages.Load(), b.queries.Load(), store.calls.Len())
	}
	// The cached original URL is still allowed, but its redirect is not.
	pageReq := SearchRequestIR{Operations: []SearchOperation{{ID: 20, Kind: "open", URL: first}}, Filters: j.NewObject(j.M("allowedDomains", j.NewArray("allowed.test/start")))}
	r, err := s.Execute(t.Context(), pageReq)
	if err != nil || r.Outcomes[0].Status != SearchSkipped || b.pages.Load() != 1 {
		t.Fatal(r, err)
	}
	pageReq.Filters = filters
	pageReq.Limits.MaxPageBytes = j.Int(100)
	r, err = s.Execute(t.Context(), pageReq)
	if err != nil || r.Outcomes[0].Status != SearchOK || b.pages.Load() != 2 {
		t.Fatal(r, err)
	}
	pageReq.Filters = j.NewObject(j.M("indexOnly", true))
	r, err = s.Execute(t.Context(), pageReq)
	if err != nil || r.Outcomes[0].Status != SearchFailed || r.Outcomes[0].Error.Scope != BatchFailure || b.pages.Load() != 2 {
		t.Fatal(r, err)
	}
}
func TestTypedSearchConfigurationAndCancellation(t *testing.T) {
	b := &executionBackend{}
	s, store := executionFixture(t, b)
	s.GetBackend = func(context.Context) (*ConfiguredBackend, error) { return &ConfiguredBackend{Type: "disabled"}, nil }
	req := SearchRequestIR{Operations: []SearchOperation{{ID: 1, Kind: "open", URL: "https://allowed.test/"}, {ID: 9, Kind: "search", Query: "q"}}}
	r, err := s.Execute(t.Context(), req)
	if err != nil || len(r.Outcomes) != 2 {
		t.Fatal(r, err)
	}
	for _, o := range r.Outcomes {
		if o.Status != SearchFailed || o.Error.Scope != ConfigurationFailure {
			t.Fatal(o)
		}
	}
	ctx, cancel := context.WithCancelCause(t.Context())
	cause := errors.New("client left")
	cancel(cause)
	if _, err = s.Execute(ctx, req); !errors.Is(err, cause) || store.calls.Len() != 0 {
		t.Fatal(err, store.calls.Len())
	}
}
func TestTypedPageBatchErrorScope(t *testing.T) {
	b := &executionBackend{page: func(*j.Object) *j.Object { return failure("unavailable", "batch down") }}
	s, _ := executionFixture(t, b)
	req := SearchRequestIR{Operations: []SearchOperation{{ID: 1, Kind: "open", URL: "https://allowed.test/"}, {ID: 2, Kind: "find", URL: "https://allowed.test/", Pattern: "q"}}}
	r, err := s.Execute(t.Context(), req)
	if err != nil || len(r.Outcomes) != 2 || b.pages.Load() != 1 {
		t.Fatal(r, err, b.pages.Load())
	}
	for _, o := range r.Outcomes {
		if o.Status != SearchFailed || o.Error.Scope != BatchFailure || o.Error.Detail() != "batch down" {
			t.Fatal(o)
		}
	}
}
