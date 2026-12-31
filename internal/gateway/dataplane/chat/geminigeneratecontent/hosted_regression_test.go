package geminigeneratecontent

import (
	"context"
	"errors"
	"strings"
	"testing"

	c "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/websearch"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestGroundingSharedIndex(t *testing.T) {
	old := fields("groundingChunks", j.NewArray(fields("web", fields("uri", "w"), "image", fields("imageUri", "i"))))
	image := fields("image", fields("imageUri", "i", "title", "I"))
	got := mergeGrounding(old, fields("groundingChunks", j.NewArray(webChunk("w", "W"), image)))
	if quoted(got) != quoted(fields("groundingChunks", j.NewArray(image))) {
		t.Fatal(quoted(got))
	}
}

func TestFinishedSignatureAndOrder(t *testing.T) {
	a, b := fields(signature, "s", "text", "a"), fields("text", "b", signature, "t")
	current := fields("content", content("model", j.NewArray(a)), "finishReason", "STOP")
	next := fields("content", content("model", j.NewArray(b)))
	if err := normalizeSignatures(current); err != nil {
		t.Fatal(err)
	}
	relocateContinuation(current, next)
	if quoted(a) != `{"text":"a","thoughtSignature":"s"}` || b.Field(signature) != "t" {
		t.Fatal(quoted(a), quoted(b))
	}
}

func TestForwardEmptySignature(t *testing.T) {
	a := fields("content", content("model", j.NewArray(fields(signature, ""))), "x", j.Int(1))
	part := fields("text", "b")
	b := fields("content", content("model", j.NewArray(part)), "y", j.Int(2))
	removed := map[object]bool{}
	if err := relocateOnly(a, b, true, removed); err != nil {
		t.Fatal(err)
	}
	if !removed[a] || part.Field(signature) != "" || !strings.HasSuffix(quoted(b), `"x":1,"y":2}`) {
		t.Fatal(quoted(b))
	}
}

func TestHostedFrameOrder(t *testing.T) {
	f := modelFrame(fields("modelVersion", "m", "responseId", "r"), j.NewArray())
	if !strings.HasPrefix(quoted(f), `{"responseId":"r","modelVersion":"m","candidates":`) {
		t.Fatal(quoted(f))
	}
}

func TestSettledSlotAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	close(done)
	cancel()
	for _, err := range []error{nil, errors.New("failed")} {
		s := slot{done: done, err: err}
		if got := s.wait(ctx); got != err {
			t.Fatal(got)
		}
	}
}

func TestEmptyHistoryID(t *testing.T) {
	req := prepared{tools: []*helper{{toolSpec: registrations[0], name: webName}}}
	call := fields("toolCall", fields("toolType", webType, "id", "", "args", fields()))
	response := fields("x", j.Int(1))
	reply := fields("toolResponse", fields("toolType", webType, "id", "", "response", response))
	got, err := req.expandHistory(j.NewArray(content("model", j.NewArray(call, reply))))
	if err != nil {
		t.Fatal(err)
	}
	if !j.Equal(field(field(as(arr(as(got.At(1)), "parts").At(0)), "functionResponse"), "response"), response) {
		t.Fatal(quoted(got))
	}
}

func TestEmptyURLMessages(t *testing.T) {
	const url = "https://a/"
	batch := fields("type", "error", "message", "", "errorCode", "E")
	single := fields("type", "ok", "failures", j.NewArray(fields("url", url, "message", "", "errorCode", "E")))
	ctx, f := newFixture(t, fields("search", fields("pages", j.NewArray(batch, single))))
	r := toolRunner{search: f}
	for i := range 2 {
		out, err := r.runURLs(ctx, &backend{Type: "enabled"}, j.NewArray(url), 1, 0, make(chan struct{}))
		if err != nil {
			t.Fatal(err)
		}
		res := field(out.result, "response")
		if i == 0 && res.Field("error") != "" || i == 1 && !strings.Contains(str(res, "result"), "().") {
			t.Fatal(quoted(res))
		}
	}
}

func TestSearchOptionOrder(t *testing.T) {
	config := fields("timeRangeFilter", fields("startTime", "2025-01-01T00:00:00Z"), "excludeDomains", j.NewArray("example.org"))
	_, options, msg := searchConfig(j.NewArray(fields("googleSearch", config)), fields())
	if msg != "" || strings.Join(options.Keys(), ",") != "blockedDomains,publishedAfter" {
		t.Fatal(msg, quoted(options))
	}
}

func TestGoogleSearchTypeSelectors(t *testing.T) {
	for _, tc := range []struct {
		name       string
		config     object
		web, image bool
		badField   string
	}{
		{"missing defaults to text", fields(), true, false, ""},
		{"null selector container", fields("searchTypes", nil), true, false, ""},
		{"both fields null", fields("searchTypes", fields("webSearch", nil, "imageSearch", nil)), true, false, ""},
		{"only image", fields("searchTypes", fields("webSearch", nil, "imageSearch", fields())), false, true, ""},
		{"only web", fields("searchTypes", fields("webSearch", fields(), "imageSearch", nil)), true, false, ""},
		{"explicit both", fields("searchTypes", fields("webSearch", fields(), "imageSearch", fields())), true, true, ""},
		{"boolean web", fields("searchTypes", fields("webSearch", false)), false, false, ".webSearch"},
		{"array image", fields("searchTypes", fields("imageSearch", j.NewArray())), false, false, ".imageSearch"},
		{"string container", fields("searchTypes", "web"), false, false, "container"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			enabled, _, msg := searchConfig(j.NewArray(fields("googleSearch", tc.config)), nil)
			if tc.badField != "" {
				path := "tools[0].googleSearch.searchTypes"
				if tc.badField != "container" {
					path += tc.badField
				}
				if msg != path+" must be an object." {
					t.Fatalf("unexpected validation: %q", msg)
				}
			} else if msg != "" || enabled[webType] != tc.web || enabled[imageType] != tc.image {
				t.Fatalf("enabled=%v, msg=%q", enabled, msg)
			}
		})
	}
}

func TestBlockedImageRedirectNeverEntersGroundingFallback(t *testing.T) {
	r := toolRunner{fetch: func() c.ExternalImageFetcher {
		return func(_ context.Context, url string) (c.ExternalImageFetchResult, error) {
			if strings.Contains(url, "blocked") {
				return c.ExternalImageFetchResult{Type: "invalid-redirect", Reason: "blocked-location"}, nil
			}
			return c.ExternalImageFetchResult{Type: "http-error", Status: 404}, nil
		}
	}}
	data := []websearch.SearchOutcome{{OperationID: 0, Kind: "image-search", Status: websearch.SearchOK, Images: []websearch.SearchImage{{ImageURL: "https://allowed.test/blocked"}, {ImageURL: "https://allowed.test/fallback"}}}}
	chunks := j.NewArray()
	response, parts, err := r.imageResults(t.Context(), j.NewArray("q"), data, chunks)
	if err != nil || parts.Len() != 0 || chunks.Len() != 1 || arr(response, "retrieved_images").Len() != 1 {
		t.Fatal(response, parts, chunks, err)
	}
	if strings.Contains(quoted(response), "blocked") || !strings.Contains(quoted(response), "fallback") {
		t.Fatal(quoted(response))
	}
}
