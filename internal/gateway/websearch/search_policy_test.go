package websearch

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestSearchProviderRequests(t *testing.T) {
	var rows []string
	for i := range 35 {
		rows = append(rows, fmt.Sprintf(`{"url":"https://a.com/%d"}`, i))
	}
	images := "[" + strings.Join(rows, ",") + "]"
	for _, tc := range []struct {
		name                 string
		backend              func(string, BackendOptions) Backend
		kind, body, response string
		count                int
	}{
		{"Tavily text", NewTavily, "search", `{"query":"x","max_results":40,"max_age_hours":-1,"include_domains":["a.com","a.com"]}`, `{"results":[]}`, 0},
		{"Tavily images", NewTavily, "image-search", `{"query":"x","max_results":20,"max_age_hours":-1,"include_images":true,"include_image_descriptions":true}`, `{"results":[],"images":` + images + "}", 20},
		{"Microsoft images", NewMicrosoftWebIQ, "image-search", `{"query":"x","maxResults":30}`, `{"imageResults":` + images + "}", 30},
		{"Microsoft text", NewMicrosoftWebIQ, "search", `{"query":"x","count":40,"contentFormat":"passage"}`, `{"webResults":[]}`, 0},
		{"Microsoft indexed", NewMicrosoftWebIQ, "open", `{"url":"https://a.com/","maxLength":50000,"liveCrawl":"none","contentFormat":"markdown"}`, `{"url":"https://a.com/","content":"ok"}`, 0},
		{"Microsoft live", NewMicrosoftWebIQ, "open", `{"url":"https://a.com/","maxLength":50000,"liveCrawl":"fallback","contentFormat":"markdown","renderDynamicPages":true}`, `{"url":"https://a.com/","content":"ok"}`, 0},
		{"Jina text", NewJina, "search", "", `{"code":200,"data":[{"title":"t","url":"https://a.com/","content":"","description":" d "},{"title":"t","url":"https://a.com/","content":"  ","description":" d "}]}`, 0},
		{"Jina images", NewJina, "image-search", "", `{"code":200,"data":[]}`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := tc.backend("key", BackendOptions{Fetch: func(ctx context.Context, _ string, init httpx.FetchInit) (*httpx.Response, error) {
				if tc.body != "" {
					data, err := httpx.ReadReplayableBody(ctx, init.Body)
					if err != nil || string(data) != tc.body {
						t.Errorf("body = %s, %v, want %s", data, err, tc.body)
					}
				} else {
					want := []httpx.HeaderLine{{Name: "authorization", Value: "Bearer key"}, {Name: "accept", Value: "application/json"}, {Name: "x-max-tokens", Value: "500"}, {Name: "x-respond-with", Value: "no-content"}, {Name: "x-site", Value: "a.com"}}
					if !slices.Equal(init.Headers, want) {
						t.Errorf("headers = %#v", init.Headers)
					}
				}
				return vectorResponse(j.NewObject(j.M("status", j.Int(200)), j.M("body", tc.response)))
			}})
			session := newMockStore(j.NewObject()).service().CreateSession(SessionOptions{})
			session.GetBackend = func(context.Context) (*ConfiguredBackend, error) {
				return &ConfiguredBackend{Type: "enabled", Impl: b}, nil
			}
			op := SearchOperation{ID: 1, Kind: tc.kind, Query: "x", URL: "https://a.com/"}
			if tc.name == "Tavily text" {
				op.Domains = []string{"a.com", "A.com"}
			}
			filters := j.NewObject(j.M("indexOnly", tc.name != "Microsoft live"))
			if strings.HasPrefix(tc.name, "Jina") {
				filters.Set("allowedDomains", j.NewArray("a.com"))
			}
			limit := int64(40)
			got, err := session.Execute(t.Context(), SearchRequestIR{Operations: []SearchOperation{op}, Filters: filters, Limits: SearchLimits{MaxResults: &limit}})
			if err != nil || len(got.Outcomes) != 1 || got.Outcomes[0].Status != SearchOK {
				t.Fatal(got, err)
			}
			result := got.Outcomes[0]
			if len(result.Images) != tc.count {
				t.Errorf("got %d images, want %d", len(result.Images), tc.count)
			}
			if tc.name == "Jina text" {
				if len(result.Hits) != 2 {
					t.Fatal(result.Hits)
				}
				for _, hit := range result.Hits {
					if !slices.Equal(hit.Content, []SearchTextBlock{{Text: "d"}}) {
						t.Error(hit)
					}
				}
			}
		})
	}
}

func TestSearchCommandPriority(t *testing.T) {
	for _, tc := range []struct{ raw, path string }{
		{`{"open":[{"ref_id":"https://a.com","lineno":1}],"click":[]}`, "commands.click"},
		{`{"open":[{"ref_id":"https://a.com","lineno":1}],"search_query":[{"q":"x","foo":1}]}`, "commands.search_query[0].foo"},
		{`{"search_query":[{"q":"x","foo":1}],"response_length":"huge"}`, "commands.response_length"},
	} {
		v, err := j.Parse(tc.raw)
		if err != nil {
			t.Fatal(err)
		}
		e, ok := AssertLocalWebSearchSupport(object(v)).(*UnsupportedLocalWebSearchFeatureError)
		if !ok || e.Path != tc.path {
			t.Errorf("%s: %v, want %s", tc.raw, e, tc.path)
		}
	}
}

func TestSearchFragmentAliases(t *testing.T) {
	const base = "https://a.com/"
	row := func(fragment string) *j.Object { return j.NewObject(j.M("url", base+fragment)) }
	first, second := row("#1"), row("#2")
	got := MatchPageResults([]string{base + "#3", base + "#1", base}, pageResults(j.NewArray(first, second), j.NewArray()))
	if got[0].Page != second || got[1].Page != first || got[2].Page != second {
		t.Fatal(got)
	}
	second = row("")
	got = MatchPageResults([]string{base + "#1", base + "#2", base + "#3"}, pageResults(j.NewArray(), j.NewArray(first, second)))
	if got[0].Failure != first || got[1].Failure != second || got[2].Failure != second {
		t.Fatal(got)
	}
	got = MatchPageResults([]string{base + "#1", base + "#2", base + "#3"}, pageResults(j.NewArray(second), j.NewArray(first)))
	if got[2].Failure != first {
		t.Fatal(got)
	}
}

func TestSearchReturnedURLPolicy(t *testing.T) {
	b := &executionBackend{page: func(*j.Object) *j.Object {
		return pageResults(j.NewArray(j.NewObject(j.M("url", "ftp://a.com/x"), j.M("content", "ok"))), j.NewArray())
	}}
	s, _ := executionFixture(t, b)
	for range 2 {
		got, err := s.Execute(t.Context(), SearchRequestIR{Operations: []SearchOperation{{ID: 1, Kind: "open", URL: "https://a.com/"}}})
		if err != nil || got.Outcomes[0].Status != SearchOK || got.Outcomes[0].Page.ReturnedURL != "ftp://a.com/x" {
			t.Fatal(got, err)
		}
	}
	if b.pages.Load() != 1 {
		t.Fatal(b.pages.Load())
	}
	if got := intersectAllowedDomains([]string{"a.com"}, []string{"a.com", "A.com"}); !slices.Equal(got, []string{"a.com"}) {
		t.Fatal(got)
	}
}
