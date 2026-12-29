package rerank

import (
	"errors"
	"fmt"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/rerank"
)

// Response is a response in terms of all protocols. Nil fields are missing.
type Response struct {
	Raw         *jsonx.Object
	ID          *string
	Model       string // empty if missing
	Results     []Result
	TotalTokens *float64
	SearchUnits *float64
}

// Result is the score of one document.
type Result struct {
	Index          int64
	RelevanceScore jsonx.Number
	Document       jsonx.Value  // string, *jsonx.Object, or nil if missing
	Embedding      *jsonx.Array // numbers
}

// ParseResponse reads the body of an upstream response.
func ParseResponse(protocol Protocol, body jsonx.Value) (*Response, error) {
	object, ok := body.(*jsonx.Object)
	if !ok {
		return nil, errors.New("Rerank response body must be an object")
	}
	totalTokens, searchUnits, err := parseUsage(protocol, object)
	if err != nil {
		return nil, err
	}
	response := &Response{Raw: object, TotalTokens: totalTokens, SearchUnits: searchUnits}
	f := &fields{object: object}
	switch protocol {
	case rerank.CohereV1, rerank.CohereV2:
		if id, ok := object.String("id"); ok {
			response.ID = &id
		}
		response.Results = f.results("results")
	case rerank.JinaV1:
		response.Model = f.listEnvelopeModel()
		response.Results = f.results("results")
	case rerank.VoyageV1:
		response.Model = f.listEnvelopeModel()
		response.Results = f.results("data")
	case rerank.DashscopeCompatible:
		response.Model = f.listEnvelopeModel()
		id := f.requiredString("id")
		response.ID = &id
		response.Results = f.results("results")
	case rerank.DashscopeNative:
		output, ok := object.Object("output")
		if !ok {
			return nil, errors.New("output must be an object")
		}
		id := f.requiredString("request_id")
		response.ID = &id
		outputFields := &fields{object: output, prefix: "output.", err: f.err}
		response.Results = outputFields.results("results")
		f.err = outputFields.err
	}
	if f.err != nil {
		return nil, f.err
	}
	return response, nil
}

// parseUsage reads the usage from the body of an upstream response. Nil results
// are missing.
func parseUsage(protocol Protocol, object *jsonx.Object) (totalTokens, searchUnits *float64, err error) {
	f := &fields{object: object}
	if protocol == rerank.CohereV1 || protocol == rerank.CohereV2 {
		return f.cohereUsage()
	}
	if object.Field("usage") == jsonx.Undefined {
		return nil, nil, nil
	}
	usage, _ := object.Object("usage")
	total, ok := jsonx.ReadFinite(usage.Field("total_tokens"))
	if !ok {
		return nil, nil, errors.New("usage.total_tokens must be a finite number")
	}
	if total < 0 {
		return nil, nil, errors.New("usage.total_tokens must not be negative")
	}
	return &total, nil, nil
}

func (f *fields) cohereUsage() (inputTokens, searchUnits *float64, err error) {
	meta := f.optionalRecord("meta")
	billed := meta.optionalRecord("billed_units")
	tokens := meta.optionalRecord("tokens")
	searchUnits = billed.optionalNullableNumber("search_units")
	inputTokens = tokens.optionalNullableNumber("input_tokens")
	// Both are read before the sign of either matters.
	if err := firstError(f, meta, billed, tokens); err != nil {
		return nil, nil, err
	}
	billed.requireNonNegative("search_units", searchUnits)
	tokens.requireNonNegative("input_tokens", inputTokens)
	if err := firstError(billed, tokens); err != nil {
		return nil, nil, err
	}
	return inputTokens, searchUnits, nil
}

func firstError(readers ...*fields) error {
	for _, reader := range readers {
		if reader.err != nil {
			return reader.err
		}
	}
	return nil
}

func (f *fields) listEnvelopeModel() string {
	if object, _ := f.object.String("object"); object != "list" {
		f.fail(`object must be "list"`)
	}
	return f.requiredString("model")
}

func (f *fields) results(name string) []Result {
	if f.err != nil {
		return nil
	}
	array, ok := f.object.Array(name)
	if !ok {
		f.fail("%s%s must be an array", f.prefix, name)
		return nil
	}
	results := make([]Result, array.Len())
	for i, item := range array.All() {
		results[i] = f.result(item, fmt.Sprintf("%s%s[%d]", f.prefix, name, i))
		if f.err != nil {
			return nil
		}
	}
	return results
}

func (f *fields) result(item jsonx.Value, label string) (result Result) {
	object, ok := item.(*jsonx.Object)
	if !ok {
		f.fail("%s must be an object", label)
		return result
	}
	result.Index, ok = jsonx.ReadSafeInteger(object.Field("index"))
	if !ok || result.Index < 0 {
		f.fail("%s.index must be a non-negative integer", label)
		return result
	}
	result.RelevanceScore, _ = object.Number("relevance_score")
	if !isFinite(object.Field("relevance_score")) {
		f.fail("%s.relevance_score must be a finite number", label)
		return result
	}
	if embedding := object.Field("embedding"); embedding != jsonx.Undefined && embedding != nil {
		values, ok := embedding.(*jsonx.Array)
		if !ok || slices.ContainsFunc(values.Items(), func(v jsonx.Value) bool { return !isFinite(v) }) {
			f.fail("%s.embedding must be an array of finite numbers", label)
			return result
		}
		result.Embedding = values.ShallowCopy()
	}
	if document := object.Field("document"); document != jsonx.Undefined && document != nil {
		if !isString(document) && !jsonx.IsObject(document) {
			f.fail("%s.document must be a string or an object", label)
			return result
		}
		result.Document = document
	}
	return result
}

func isFinite(v jsonx.Value) bool {
	_, ok := jsonx.ReadFinite(v)
	return ok
}

// RenderResponse builds the response for a client from that of the upstream. It
// is the raw response if both use the same protocol. Documents come from the
// request, whatever the upstream returned.
func RenderResponse(source, target Protocol, response *Response, request *Request) (*jsonx.Object, error) {
	if source == target {
		return response.Raw, nil
	}
	results := jsonx.NewArray()
	for _, result := range response.Results {
		rendered := jsonx.NewObject(
			jsonx.M("index", jsonx.Int(result.Index)), jsonx.M("relevance_score", result.RelevanceScore))
		if source != rerank.CohereV2 && request.ReturnDocuments != nil && *request.ReturnDocuments {
			document, err := sourceDocument(request, result)
			if err != nil {
				return nil, err
			}
			rendered.Set("document", renderDocument(source, document))
		}
		if source == rerank.JinaV1 && result.Embedding != nil {
			rendered.Set("embedding", result.Embedding)
		}
		results.Append(rendered)
	}

	body := jsonx.NewObject()
	switch source {
	case rerank.CohereV1, rerank.CohereV2:
		if response.ID != nil {
			body.Set("id", *response.ID)
		}
		body.Set("results", results)
		if meta := renderCohereMeta(response); meta.Len() > 0 {
			body.Set("meta", meta)
		}
	case rerank.JinaV1:
		body.Set("model", response.modelOr(request))
		body.Set("object", "list")
		setTotalTokens(body, response)
		body.Set("results", results)
	case rerank.VoyageV1:
		body.Set("object", "list")
		body.Set("model", response.modelOr(request))
		setTotalTokens(body, response)
		body.Set("data", results)
	}
	return body, nil
}

func (r *Response) modelOr(request *Request) jsonx.Value {
	if r.Model != "" {
		return r.Model
	}
	return request.Raw.Field("model")
}

func setTotalTokens(body *jsonx.Object, response *Response) {
	if response.TotalTokens != nil {
		body.Set("usage", jsonx.NewObject(jsonx.M("total_tokens", jsonx.Float(*response.TotalTokens))))
	}
}

func sourceDocument(request *Request, result Result) (Input, error) {
	if result.Index < 0 || result.Index >= int64(len(request.Documents)) {
		return nil, fmt.Errorf("Rerank response result index %d is outside the request documents array", result.Index)
	}
	return request.Documents[result.Index], nil
}

func renderDocument(source Protocol, document Input) jsonx.Value {
	switch source {
	case rerank.CohereV1:
		if isString(document) {
			return jsonx.NewObject(jsonx.M("text", document))
		}
	case rerank.VoyageV1:
		return inputText(document)
	}
	return document
}

func renderCohereMeta(response *Response) *jsonx.Object {
	meta := jsonx.NewObject()
	if response.SearchUnits != nil {
		meta.Set("billed_units", jsonx.NewObject(jsonx.M("search_units", jsonx.Float(*response.SearchUnits))))
	}
	if response.TotalTokens != nil {
		meta.Set("tokens", jsonx.NewObject(jsonx.M("input_tokens", jsonx.Float(*response.TotalTokens))))
	}
	return meta
}
