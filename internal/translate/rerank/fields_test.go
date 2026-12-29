package rerank_test

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/rerank"
)

func TestUndefinedMembers(t *testing.T) {
	t.Parallel()
	body := jsonx.NewObject(jsonx.M("model", "m"), jsonx.M("query", "q"), jsonx.M("documents", jsonx.NewArray("d")))
	for _, key := range []string{"priority", "rank_fields", "return_documents", "top_n"} {
		body.Define(key, jsonx.Undefined)
	}
	_, req, err := rerank.ParseRequest("cohere-v1", body)
	if err != nil || req.RankFields != nil || req.ReturnDocuments != nil || req.TopN != nil {
		t.Fatalf("request: %+v, %v", req, err)
	}
	item := jsonx.NewObject(jsonx.M("index", jsonx.Int(0)), jsonx.M("relevance_score", jsonx.Float(0.5)))
	item.Define("embedding", jsonx.Undefined)
	item.Define("document", jsonx.Undefined)
	response := jsonx.NewObject(jsonx.M("results", jsonx.NewArray(item)), jsonx.M("model", "m"), jsonx.M("object", "list"))
	response.Define("meta", jsonx.Undefined)
	response.Define("usage", jsonx.Undefined)
	for _, protocol := range []rerank.Protocol{"cohere-v1", "jina-v1"} {
		result, err := rerank.ParseResponse(protocol, response)
		if err != nil || result.TotalTokens != nil || result.Results[0].Embedding != nil || result.Results[0].Document != nil {
			t.Errorf("%s: %+v, %v", protocol, result, err)
		}
	}
}

func TestRenderNegativeIndex(t *testing.T) {
	t.Parallel()
	include := true
	req := &rerank.Request{ReturnDocuments: &include, Documents: []rerank.Input{"d"}}
	response := &rerank.Response{Results: []rerank.Result{{Index: -1}}}
	_, err := rerank.RenderResponse("cohere-v1", "jina-v1", response, req)
	if err == nil || err.Error() != "Rerank response result index -1 is outside the request documents array" {
		t.Fatalf("unexpected error: %v", err)
	}
	include = false
	if _, err := rerank.RenderResponse("cohere-v1", "jina-v1", response, req); err != nil {
		t.Fatal(err)
	}
}

func TestFirstInvalidResultStopsParsing(t *testing.T) {
	items := jsonx.NewArray(nil)
	item := jsonx.NewObject(jsonx.M("index", jsonx.Int(0)), jsonx.M("relevance_score", jsonx.Float(1)),
		jsonx.M("embedding", jsonx.NewArray(jsonx.Float(0.5))))
	for range 256 {
		items.Append(item)
	}
	response := jsonx.NewObject(jsonx.M("results", items))
	allocations := testing.AllocsPerRun(10, func() {
		_, err := rerank.ParseResponse("cohere-v1", response)
		if err == nil || err.Error() != "results[0] must be an object" {
			t.Fatalf("unexpected error: %v", err)
		}
	})
	if allocations >= float64(items.Len()) {
		t.Errorf("allocated per result after the first error: %v allocations for %d results", allocations, items.Len())
	}
}

func TestCanonicalDocumentsStorage(t *testing.T) {
	t.Parallel()
	for protocol, want := range map[rerank.Protocol]string{
		"cohere-v1": "X", "jina-v1": "X", "cohere-v2": "Y", "voyage-v1": "Y",
	} {
		documents := jsonx.NewArray("X")
		body := jsonx.NewObject(jsonx.M("model", "m"), jsonx.M("query", "q"), jsonx.M("documents", documents))
		_, req, err := rerank.ParseRequest(protocol, body)
		if err != nil {
			t.Fatal(err)
		}
		documents.Set(0, "Y")
		if req.Raw != body || req.Documents[0] != want {
			t.Errorf("%s: got %v, want %s", protocol, req.Documents[0], want)
		}
	}
}

func TestCanonicalEmbeddingStorage(t *testing.T) {
	t.Parallel()
	embedding := jsonx.NewArray(jsonx.Int(1))
	item := jsonx.NewObject(jsonx.M("index", jsonx.Int(0)), jsonx.M("relevance_score", jsonx.Int(1)), jsonx.M("embedding", embedding))
	body := jsonx.NewObject(jsonx.M("results", jsonx.NewArray(item)))
	response, err := rerank.ParseResponse("cohere-v1", body)
	if err != nil {
		t.Fatal(err)
	}
	embedding.Set(0, jsonx.Int(9))
	if response.Raw != body || response.Results[0].Embedding.At(0) != jsonx.Int(1) {
		t.Fatalf("unexpected response: %+v", response)
	}
}

func TestFirstInvalidDocumentStopsParsing(t *testing.T) {
	for protocol, want := range map[rerank.Protocol]string{
		"cohere-v1": "documents[0] must be a string or an object whose values are strings",
		"jina-v1":   "documents[0] must be a string or an object with a string text or image field",
	} {
		documents := jsonx.NewArray(nil)
		body := jsonx.NewObject(jsonx.M("model", "m"), jsonx.M("query", "q"), jsonx.M("documents", documents))
		parse := func() {
			_, _, err := rerank.ParseRequest(protocol, body)
			if err == nil || err.Error() != want {
				t.Fatalf("%s: unexpected error: %v", protocol, err)
			}
		}
		short := testing.AllocsPerRun(10, parse)
		// Jina formats every label. Cohere formats only invalid entries.
		var tail jsonx.Value
		if protocol == "jina-v1" {
			tail = "X"
		}
		for range 512 {
			documents.Append(tail)
		}
		if long := testing.AllocsPerRun(10, parse); long > 2*short {
			t.Errorf("%s: allocations grew from %v to %v after the first error", protocol, short, long)
		}
	}
}
