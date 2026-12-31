package websearch

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestSearchPageFinalDestinationAndIndexedOnly(t *testing.T) {
	const requested = "https://allowed.test/page"
	store := newMockStore(j.NewObject())
	s := store.service().CreateSession(SessionOptions{
		APIKeyID: "key", Filters: j.NewObject(j.M("allowedDomains", j.NewArray("allowed.test"))),
	})
	pages := j.NewArray(j.NewObject(j.M("url", "https://other.test/page"), j.M("content", "must not leak")))
	backend := &mockBackend{calls: j.NewArray(), spec: j.NewObject(j.M("backendResult", pageResults(pages, j.NewArray())))}
	s.GetBackend = func(context.Context) (*ConfiguredBackend, error) {
		return &ConfiguredBackend{Type: "enabled", Backend: contracts.Jina, Impl: backend}, nil
	}
	parsed := ParsedOperations{Ops: []Operation{{Kind: "open", URL: requested}}}
	batch, err := StartBatchFetch(t.Context(), parsed, s)
	if err != nil || !strings.Contains(stringField(object(batch.Field(requested)), "output"), "Blocked by tool filters") || s.PageCache.Len() != 0 {
		t.Fatalf("redirect not rejected: %v, %v", batch, err)
	}

	s.Filters.Set("indexOnly", true)
	batch, err = StartBatchFetch(t.Context(), parsed, s)
	if err != nil || !strings.Contains(stringField(object(batch.Field(requested)), "output"), "cannot retrieve pages without live access") {
		t.Fatalf("unexpected indexed result: %v, %v", batch, err)
	}
	if backend.calls.Len() != 1 || store.calls.Len() != 1 {
		t.Errorf("unsupported indexed lookup used the live backend or recorded usage: %v, %v", backend.calls, store.calls)
	}
}

func TestSearchHostIntersectionRetainsNarrowerDomains(t *testing.T) {
	got := intersectAllowedDomains([]string{"EXAMPLE.test", "deep.other.test"}, []string{"docs.example.test", "other.test", "unrelated.test"})
	if !slices.Equal(got, []string{"docs.example.test", "deep.other.test"}) {
		t.Errorf("unexpected scoped hosts: %v", got)
	}
	got = intersectAllowedDomains([]string{}, []string{"example.test"})
	if got == nil || len(got) != 0 {
		t.Errorf("explicit empty allow-list must remain deny-all: %v", got)
	}
}

func TestDomainPathAndRedirectScope(t *testing.T) {
	filters := j.NewObject(j.M("allowedDomains", j.NewArray("example.test/docs/*/guide", "example.test/資料", "public.test")), j.M("blockedDomains", j.NewArray("example.test/docs/private")))
	rules := readDomainScope(filters, nil)
	tests := []struct {
		url     string
		dest    j.Value
		allowed bool
	}{
		{"https://sub.example.test/docs/go/guide", j.Undefined, true},
		{"https://example.test/docs/go/guide/more", j.Undefined, true},
		{"https://example.test/docs/go/guidebook", j.Undefined, false},
		{"https://example.test/docs/private/guide", j.Undefined, false},
		{"https://example.test/%E8%B3%87%E6%96%99/item", j.Undefined, true},
		{"https://example.test/docs%2Fgo/guide", j.Undefined, false},
		{"https://redirect.test/click", "public.test", true},
		{"https://redirect.test/click", "example.test", false},
		{"https://redirect.test/click", nil, false},
	}
	for _, tc := range tests {
		if got := rules.allows(tc.url, tc.dest); got != tc.allowed {
			t.Errorf("%s (%v) = %v, want %v", tc.url, tc.dest, got, tc.allowed)
		}
	}
}

func TestSharedSearchFiltersApplyBeforeReturningHits(t *testing.T) {
	store := newMockStore(j.NewObject())
	hits := j.NewArray(
		j.NewObject(j.M("source", "https://example.test/docs/allowed")),
		j.NewObject(j.M("source", "https://example.test/other")),
		j.NewObject(j.M("source", "https://redirect.test/click"), j.M("destinationHost", "example.test")),
	)
	impl := &mockBackend{calls: j.NewArray(), spec: j.NewObject(j.M("backendResult", success("results", hits)))}
	backend := &ConfiguredBackend{Type: "enabled", Backend: contracts.MicrosoftWebIQ, Impl: impl}
	result, err := store.service().Search(t.Context(), backend, "key", j.NewObject(j.M("query", "query"), j.M("allowedDomains", j.NewArray("example.test/docs"))))
	if err != nil || array(result.Field("results")).Len() != 1 || object(array(result.Field("results")).At(0)).Field("source") != "https://example.test/docs/allowed" {
		t.Fatal(result, err)
	}
	if impl.calls.Len() != 1 || store.calls.Len() != 1 {
		t.Fatal(impl.calls, store.calls)
	}
}

func TestMultipleRedirectsUseOriginalRequestIdentity(t *testing.T) {
	req := []string{"https://a.test/", "https://b.test/"}
	result := pageResults(j.NewArray(j.NewObject(j.M("url", "https://b-final.test/"), j.M("requestedUrl", req[1])), j.NewObject(j.M("url", "https://a-final.test/"), j.M("requestedUrl", req[0]))), j.NewArray())
	matches := matchPages(req, result)
	if matches[0] == nil || matches[1] == nil || matches[0].row.Field("url") != "https://a-final.test/" || matches[1].row.Field("url") != "https://b-final.test/" {
		t.Fatal(matches)
	}
}

func TestPageMatchReusesOnlyEquivalentRequest(t *testing.T) {
	requested := []string{"https://a.test/#x", "https://a.test/#y", "https://b.test/"}
	page := j.NewObject(j.M("url", "https://b.test/"), j.M("requestedUrl", requested[0]))
	matched := MatchPageResults(requested, pageResults(j.NewArray(page), j.NewArray()))
	if matched[0].Page != page || matched[1].Page != page || matched[2].Page != nil {
		t.Fatalf("unexpected alias/redirect attribution: %#v", matched)
	}
}
