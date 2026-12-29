package host

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/rerank"
)

func intField(object *jsonx.Object, key string) *int64 {
	if value, ok := jsonx.ReadSafeInteger(object.Field(key)); ok {
		return &value
	}
	return nil
}

func numberField(object *jsonx.Object, key string) *float64 {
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

func rerankRequest(v *jsonx.Object) *rerank.Request {
	source, _ := v.String("sourceProtocol")
	raw, _ := v.Object("raw")
	documents, _ := v.Array("documents")
	rankFields, _ := v.Array("rankFields")
	return &rerank.Request{
		SourceProtocol: rerank.Protocol(source), Raw: raw, Query: v.Field("query"), Documents: documents.Items(),
		TopN: intField(v, "topN"), ReturnDocuments: boolean(v, "returnDocuments"), RankFields: rankFields.Items(),
		MaxChunksPerDocument: intField(v, "maxChunksPerDocument"),
		MaxTokensPerDocument: intField(v, "maxTokensPerDocument"),
		Priority:             intField(v, "priority"), Truncation: boolean(v, "truncation"),
		MaxDocumentLength: intField(v, "maxDocumentLength"), ReturnEmbeddings: boolean(v, "returnEmbeddings"),
	}
}

func set[T any](object *jsonx.Object, key string, value *T) {
	if value != nil {
		object.Set(key, *value)
	}
}

func rerankRequestValue(r *rerank.Request) *jsonx.Object {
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

func rerankResponse(v *jsonx.Object) *rerank.Response {
	response := &rerank.Response{TotalTokens: numberField(v, "totalTokens"), SearchUnits: numberField(v, "searchUnits")}
	response.Raw, _ = v.Object("raw")
	response.Model, _ = v.String("model")
	if id, ok := v.String("id"); ok {
		response.ID = &id
	}
	results, _ := v.Array("results")
	for _, item := range results.All() {
		item := item.(*jsonx.Object)
		var result rerank.Result
		result.Index = *intField(item, "index")
		result.RelevanceScore, _ = item.Number("relevanceScore")
		result.Document, _ = item.Get("document")
		result.Embedding, _ = item.Array("embedding")
		response.Results = append(response.Results, result)
	}
	return response
}

func rerankResponseValue(r *rerank.Response) *jsonx.Object {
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
