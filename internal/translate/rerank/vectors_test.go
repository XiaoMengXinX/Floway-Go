package rerank_test

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/rerank"
)

func integer(object *jsonx.Object, key string) *int64 {
	if value, ok := jsonx.ReadSafeInteger(object.Field(key)); ok {
		return &value
	}
	return nil
}

func number(object *jsonx.Object, key string) *float64 {
	if value, ok := jsonx.ReadFinite(object.Field(key)); ok {
		return &value
	}
	return nil
}

func boolean(object *jsonx.Object, key string) *bool {
	if value, ok := object.Bool(key); ok {
		return &value
	}
	return nil
}

func request(v *jsonx.Object) *rerank.Request {
	source, _ := v.String("sourceProtocol")
	raw, _ := v.Object("raw")
	documents, _ := v.Array("documents")
	rankFields, _ := v.Array("rankFields")
	return &rerank.Request{
		SourceProtocol: rerank.Protocol(source), Raw: raw, Query: v.Field("query"), Documents: documents.Items(),
		TopN: integer(v, "topN"), ReturnDocuments: boolean(v, "returnDocuments"), RankFields: rankFields.Items(),
		MaxChunksPerDocument: integer(v, "maxChunksPerDocument"),
		MaxTokensPerDocument: integer(v, "maxTokensPerDocument"),
		Priority:             integer(v, "priority"), Truncation: boolean(v, "truncation"),
		MaxDocumentLength: integer(v, "maxDocumentLength"), ReturnEmbeddings: boolean(v, "returnEmbeddings"),
	}
}

func set[T any](object *jsonx.Object, key string, value *T) {
	if value != nil {
		object.Set(key, testvec.Normalize(*value))
	}
}

func requestValue(r *rerank.Request) *jsonx.Object {
	v := jsonx.NewObject(jsonx.M("sourceProtocol", string(r.SourceProtocol)), jsonx.M("raw", r.Raw),
		jsonx.M("query", r.Query), jsonx.M("documents", jsonx.NewArray(r.Documents...)))
	set(v, "topN", r.TopN)
	if r.RankFields != nil {
		v.Set("rankFields", jsonx.NewArray(r.RankFields...))
	}
	set(v, "returnDocuments", r.ReturnDocuments)
	set(v, "maxChunksPerDocument", r.MaxChunksPerDocument)
	set(v, "maxTokensPerDocument", r.MaxTokensPerDocument)
	set(v, "priority", r.Priority)
	set(v, "truncation", r.Truncation)
	set(v, "maxDocumentLength", r.MaxDocumentLength)
	set(v, "returnEmbeddings", r.ReturnEmbeddings)
	return v
}

func response(v *jsonx.Object) *rerank.Response {
	response := &rerank.Response{TotalTokens: number(v, "totalTokens"), SearchUnits: number(v, "searchUnits")}
	response.Raw, _ = v.Object("raw")
	response.Model, _ = v.String("model")
	if id, ok := v.String("id"); ok {
		response.ID = &id
	}
	results, _ := v.Array("results")
	for _, item := range results.All() {
		item := item.(*jsonx.Object)
		var result rerank.Result
		result.Index = *integer(item, "index")
		result.RelevanceScore, _ = item.Number("relevanceScore")
		result.Document, _ = item.Get("document")
		result.Embedding, _ = item.Array("embedding")
		response.Results = append(response.Results, result)
	}
	return response
}

func responseValue(r *rerank.Response) *jsonx.Object {
	v := jsonx.NewObject(jsonx.M("raw", r.Raw))
	set(v, "id", r.ID)
	if r.Model != "" {
		v.Set("model", r.Model)
	}
	results := jsonx.NewArray()
	for _, result := range r.Results {
		item := jsonx.NewObject(jsonx.M("index", jsonx.Int(result.Index)), jsonx.M("relevanceScore", result.RelevanceScore))
		if result.Document != nil {
			item.Set("document", result.Document)
		}
		if result.Embedding != nil {
			item.Set("embedding", result.Embedding)
		}
		results.Append(item)
	}
	v.Set("results", results)
	set(v, "totalTokens", r.TotalTokens)
	set(v, "searchUnits", r.SearchUnits)
	return v
}

func protocol(c *testvec.Case, i int) rerank.Protocol {
	return rerank.Protocol(testvec.Arg[string](c, i))
}

func TestVectors(t *testing.T) {
	t.Parallel()
	testvec.RunWith(t, testvec.Options{Parallel: true}, testvec.Handlers{
		"parseRerankRequest": func(c *testvec.Case) {
			model, parsed, err := rerank.ParseRequest(protocol(c, 0), c.Arg(1))
			if err != nil {
				c.Check(nil, err)
				return
			}
			c.Check(jsonx.NewObject(jsonx.M("model", model), jsonx.M("request", requestValue(parsed))), nil)
		},
		"rerankRequestIncompatibility": func(c *testvec.Case) {
			text := rerank.Incompatibility(protocol(c, 0), request(testvec.Arg[*jsonx.Object](c, 1)))
			if text == "" {
				c.Check(nil, nil)
				return
			}
			c.Check(text, nil)
		},
		"serializeRerankRequest": func(c *testvec.Case) {
			c.Check(rerank.SerializeRequest(protocol(c, 0), testvec.Arg[string](c, 1), request(testvec.Arg[*jsonx.Object](c, 2))))
		},
		"parseRerankResponse": func(c *testvec.Case) {
			parsed, err := rerank.ParseResponse(protocol(c, 0), c.Arg(1))
			if err != nil {
				c.Check(nil, err)
				return
			}
			c.Check(responseValue(parsed), nil)
		},
		"renderRerankResponse": func(c *testvec.Case) {
			c.Check(rerank.RenderResponse(protocol(c, 0), protocol(c, 1),
				response(testvec.Arg[*jsonx.Object](c, 2)), request(testvec.Arg[*jsonx.Object](c, 3))))
		},
	})
}
