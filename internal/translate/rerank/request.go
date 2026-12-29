// Package rerank converts requests and responses between the rerank protocols.
//
// A gateway parses the request of a client, serializes it for the protocol of
// the upstream, parses the response and renders it for the client:
//
//	model, request, err := rerank.ParseRequest(source, body)
//	payload, err := rerank.SerializeRequest(target, upstreamModel, request)
//	response, err := rerank.ParseResponse(target, upstreamBody)
//	result, err := rerank.RenderResponse(source, target, response, request)
//
// No function modifies its arguments, and results share values with them.
package rerank

import (
	"errors"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/rerank"
)

// Protocol is the format of requests and responses. Clients cannot use the
// Dashscope ones.
type Protocol = rerank.Protocol

// Input is a query or document: a string or a *jsonx.Object.
type Input = jsonx.Value

// Request is a request in terms of all protocols. Nil fields are missing.
type Request struct {
	SourceProtocol Protocol
	Raw            *jsonx.Object
	Query          Input
	Documents      []Input

	TopN                 *int64
	ReturnDocuments      *bool
	RankFields           []jsonx.Value // strings
	MaxChunksPerDocument *int64
	MaxTokensPerDocument *int64
	Priority             *int64
	Truncation           *bool
	MaxDocumentLength    *int64
	ReturnEmbeddings     *bool
}

// ParseRequest reads the body of a client request and the model it names.
func ParseRequest(protocol Protocol, body jsonx.Value) (model string, request *Request, err error) {
	object, ok := body.(*jsonx.Object)
	if !ok {
		return "", nil, errors.New("Rerank request body must be an object")
	}
	f := &fields{object: object}
	model = f.requiredString("model")
	request = &Request{SourceProtocol: protocol, Raw: object, Query: object.Field("query")}
	switch protocol {
	case rerank.CohereV1:
		f.reject(protocol, "max_tokens_per_doc", "priority", "top_k")
		if object.Field("rank_fields") != jsonx.Undefined {
			request.RankFields = f.stringArray("rank_fields")
		}
		request.TopN = f.optionalPositiveInteger("top_n")
		request.ReturnDocuments = f.optionalBool("return_documents")
		request.MaxChunksPerDocument = f.optionalPositiveInteger("max_chunks_per_doc")
		f.requiredString("query")
		request.Documents = f.cohereV1Documents()
	case rerank.CohereV2:
		f.reject(protocol, "rank_fields", "return_documents", "max_chunks_per_doc", "top_k")
		request.TopN = f.optionalPositiveInteger("top_n")
		request.MaxTokensPerDocument = f.optionalPositiveInteger("max_tokens_per_doc")
		request.Priority = f.optionalInteger("priority")
		f.requiredString("query")
		request.Documents = f.stringArray("documents")
	case rerank.JinaV1:
		f.reject(protocol, "top_k", "rank_fields", "max_chunks_per_doc", "max_tokens_per_doc", "priority")
		request.ReturnDocuments = orDefault(f.optionalNullableBool("return_documents"), true)
		request.TopN = f.optionalNullablePositiveInteger("top_n")
		request.Truncation = f.optionalNullableBool("truncation")
		request.MaxDocumentLength = f.optionalPositiveInteger("max_doc_length")
		request.ReturnEmbeddings = f.optionalNullableBool("return_embeddings")
		f.checkJinaInput(request.Query, "query", "image")
		request.Documents = f.jinaDocuments()
	case rerank.VoyageV1:
		f.reject(protocol, "top_n", "rank_fields", "max_chunks_per_doc", "max_tokens_per_doc", "priority",
			"max_doc_length", "return_embeddings")
		request.ReturnDocuments = orDefault(f.optionalBool("return_documents"), false)
		request.Truncation = orDefault(f.optionalBool("truncation"), true)
		request.TopN = f.optionalNullablePositiveInteger("top_k")
		f.requiredString("query")
		request.Documents = f.stringArray("documents")
	}
	if f.err != nil {
		return "", nil, f.err
	}
	return model, request, nil
}

func orDefault(value *bool, missing bool) *bool {
	if value == nil {
		return &missing
	}
	return value
}

func (r *Request) hasImage() bool {
	isImage := func(input Input) bool {
		object, _ := input.(*jsonx.Object)
		return isString(object.Field("image"))
	}
	return isImage(r.Query) || slices.ContainsFunc(r.Documents, isImage)
}

// Incompatibility describes the first feature of the request that a target
// protocol cannot express. It is empty if there is none.
func Incompatibility(target Protocol, r *Request) string {
	jina := target == rerank.JinaV1
	switch {
	case r.SourceProtocol == rerank.JinaV1 && !jina && target != rerank.DashscopeNative && r.hasImage():
		return "image query/documents require a Jina or DashScope native target"
	case target != rerank.CohereV1 && (r.RankFields != nil || r.MaxChunksPerDocument != nil):
		return "rank_fields and max_chunks_per_doc require a Cohere v1 target"
	case target != rerank.CohereV2 && (r.MaxTokensPerDocument != nil || r.Priority != nil):
		return "max_tokens_per_doc and priority require a Cohere v2 target"
	case !jina && r.MaxDocumentLength != nil:
		return "max_doc_length requires a Jina target"
	case !jina && r.ReturnEmbeddings != nil && *r.ReturnEmbeddings:
		return "return_embeddings=true requires a Jina target"
	case !jina && target != rerank.VoyageV1 && r.Truncation != nil && !*r.Truncation:
		return "truncation=false requires a Jina or Voyage target"
	}
	return ""
}

// SerializeRequest builds the body of an upstream request for model. It fails
// with the text of [Incompatibility].
func SerializeRequest(target Protocol, model string, r *Request) (*jsonx.Object, error) {
	if incompatibility := Incompatibility(target, r); incompatibility != "" {
		return nil, errors.New(incompatibility)
	}
	if target == r.SourceProtocol {
		body := r.Raw.ShallowCopy()
		body.Set("model", model)
		return body, nil
	}

	body := jsonx.NewObject(jsonx.M("model", model))
	switch target {
	case rerank.JinaV1:
		body.Set("query", r.Query)
		body.Set("documents", jsonx.NewArray(r.Documents...))
		setInteger(body, "top_n", r.TopN)
		setBool(body, "return_documents", r.ReturnDocuments)
		setBool(body, "truncation", r.Truncation)
		setInteger(body, "max_doc_length", r.MaxDocumentLength)
		setBool(body, "return_embeddings", r.ReturnEmbeddings)
		return body, nil
	case rerank.DashscopeNative:
		body.Set("input", jsonx.NewObject(
			jsonx.M("query", r.Query), jsonx.M("documents", jsonx.NewArray(r.Documents...))))
		parameters := jsonx.NewObject()
		setInteger(parameters, "top_n", r.TopN)
		setBool(parameters, "return_documents", r.ReturnDocuments)
		if parameters.Len() > 0 {
			body.Set("parameters", parameters)
		}
		return body, nil
	}

	body.Set("query", inputText(r.Query))
	if target == rerank.CohereV1 && !slices.ContainsFunc(r.Documents, func(document Input) bool {
		return !isString(document) && !isStringRecord(document)
	}) {
		body.Set("documents", jsonx.NewArray(r.Documents...))
	} else {
		documents := jsonx.NewArray()
		for _, document := range r.Documents {
			documents.Append(inputText(document))
		}
		body.Set("documents", documents)
	}
	switch target {
	case rerank.CohereV1:
		setInteger(body, "top_n", r.TopN)
		if r.RankFields != nil {
			body.Set("rank_fields", jsonx.NewArray(r.RankFields...))
		}
		setBool(body, "return_documents", r.ReturnDocuments)
		setInteger(body, "max_chunks_per_doc", r.MaxChunksPerDocument)
	case rerank.CohereV2:
		setInteger(body, "top_n", r.TopN)
		setInteger(body, "max_tokens_per_doc", r.MaxTokensPerDocument)
		setInteger(body, "priority", r.Priority)
	case rerank.VoyageV1:
		setInteger(body, "top_k", r.TopN)
		setBool(body, "return_documents", r.ReturnDocuments)
		setBool(body, "truncation", r.Truncation)
	case rerank.DashscopeCompatible:
		setInteger(body, "top_n", r.TopN)
	}
	return body, nil
}

// inputText flattens an input for protocols that accept only strings.
func inputText(input Input) string {
	switch input := input.(type) {
	case string:
		return input
	case *jsonx.Object:
		if text, ok := input.String("text"); ok {
			return text
		}
	}
	return common.JSONText(input)
}

func setInteger(object *jsonx.Object, key string, value *int64) {
	if value != nil {
		object.Set(key, jsonx.Int(*value))
	}
}

func setNumber(object *jsonx.Object, key string, value *float64) {
	if value != nil {
		object.Set(key, jsonx.Float(*value))
	}
}

func setBool(object *jsonx.Object, key string, value *bool) {
	if value != nil {
		object.Set(key, *value)
	}
}
