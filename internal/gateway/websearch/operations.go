package websearch

import (
	"context"
	"fmt"
	"slices"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func resolveActiveBackend(ctx context.Context, s *Session) (*ConfiguredBackend, string, error) {
	b, err := s.GetBackend(ctx)
	if err != nil {
		return nil, "", err
	}
	switch b.Type {
	case "disabled":
		return nil, "Web search backend is not configured on this gateway.", nil
	case "missing-credential":
		return nil, fmt.Sprintf("Web search backend %s is missing its credential on this gateway.", b.Backend), nil
	}
	return b, "", nil
}

func intersectAllowedDomains(filters, query []string) []string {
	if query == nil {
		return slices.Clone(filters)
	}
	if filters == nil {
		return slices.Clone(query)
	}
	out := make([]string, 0, len(query))
	for _, d := range query {
		if slices.Contains(filters, d) {
			out = append(out, d)
		}
	}
	return out
}

func (op Operation) errorTitle() string {
	if op.ErrorKind == "invalid-ref" {
		return "Invalid ref_id"
	}
	return "Missing argument"
}

func backendMessage(row *j.Object) string {
	return stringOr(row, "message", stringField(row, "errorCode"))
}

func searchError(message string) *j.Array {
	return j.NewArray(errorSnippet("Search error", searchFailedText(message)))
}

type queryResult struct{ results, sources *j.Array }

func searchRequest(op Operation, s *Session) *j.Object {
	allowed := intersectAllowedDomains(stringsOf(array(s.Filters.Field("allowedDomains"))), op.Domains)
	if allowed != nil && len(allowed) == 0 {
		return nil
	}
	r := j.NewObject(j.M("query", op.Query))
	if s.ResponseLength != "" {
		r.Set("maxResults", j.Int(int64(MaxResultsForResponseLength(s.ResponseLength))))
	} else {
		r.Define("maxResults", s.Filters.Field("maxResults"))
	}
	if allowed != nil {
		r.Set("allowedDomains", stringArray(allowed))
	} else {
		r.Define("allowedDomains", j.Undefined)
	}
	r.Define("blockedDomains", s.Filters.Field("blockedDomains"))
	r.Define("userLocation", s.Filters.Field("userLocation"))
	if op.RecencyDays != nil {
		r.Set("recencyDays", j.Float(*op.RecencyDays))
	}
	return r
}

func runOneSearchQuery(ctx context.Context, r *j.Object, s *Session, b *ConfiguredBackend) (queryResult, error) {
	if r == nil {
		return queryResult{results: j.NewArray()}, nil
	}
	result, err := s.service.Search(ctx, b, s.APIKeyID, r)
	if err != nil {
		if ctx.Err() != nil {
			return queryResult{}, err
		}
		msg, err := errorText(err)
		return queryResult{results: searchError(msg)}, err
	}
	if result.Field("type") == "error" {
		return queryResult{results: searchError(backendMessage(result))}, nil
	}
	out := queryResult{results: j.NewArray()}
	if s.IncludeSearchActionSources {
		out.sources = j.NewArray()
	}
	for _, v := range array(result.Field("results")).All() {
		row := object(v)
		url := stringField(row, "source")
		snippet := truncateString(contentText(array(row.Field("content"))), maxSearchSnippetChars)
		out.results.Append(textResult(url, stringField(row, "title"), snippet))
		if out.sources != nil {
			out.sources.Append(j.NewObject(j.M("type", "url"), j.M("url", url)))
		}
	}
	return out, nil
}

func runBackendSearch(ctx context.Context, op Operation, s *Session) (*j.Object, error) {
	if op.Error != "" {
		return SchemaErrorIR(op.Query, op.errorTitle(), op.Error), nil
	}
	b, reason, err := resolveActiveBackend(ctx, s)
	if err != nil {
		return nil, err
	}
	if reason != "" {
		return searchIR(op.Query, searchError(reason), nil), nil
	}
	r, err := runOneSearchQuery(ctx, searchRequest(op, s), s, b)
	if err != nil {
		return nil, err
	}
	return searchIR(op.Query, r.results, r.sources), nil
}

func RunBackendSearchMulti(ctx context.Context, ops []Operation, s *Session) (*j.Object, error) {
	b, reason, err := resolveActiveBackend(ctx, s)
	if err != nil {
		return nil, err
	}
	queries := make([]string, len(ops))
	for i, op := range ops {
		queries[i] = op.Query
	}
	if reason != "" {
		return searchIRFromQueries(queries, searchError(reason), nil), nil
	}
	type completion struct {
		index int
		row   queryResult
		err   error
	}
	// Pending queries finish and record usage even after the first rejection.
	done := make(chan completion, len(ops))
	// Start queries in command order without waiting for their responses.
	for i, op := range ops {
		request := searchRequest(op, s)
		startDispatch(ctx, func(ctx context.Context) {
			switch b.Impl.(type) {
			case *jina, *microsoft, *tavily:
			default:
				advanceDispatch(ctx)
			}
			row, err := runOneSearchQuery(ctx, request, s, b)
			done <- completion{i, row, err}
		})
	}
	rows := make([]queryResult, len(ops))
	for range ops {
		item := <-done
		if item.err != nil {
			return nil, item.err
		}
		rows[item.index] = item.row
	}
	results := j.NewArray()
	var sources *j.Array
	if s.IncludeSearchActionSources {
		sources = j.NewArray()
	}
	for _, row := range rows {
		results.Append(row.results.Items()...)
		if sources != nil {
			sources.Append(row.sources.Items()...)
		}
	}
	return searchIRFromQueries(queries, results, sources), nil
}

func openPageSuccessIR(url string, cached *j.Object) *j.Object {
	snippet := stringField(cached, "content")
	if cached.Field("truncated") == true {
		snippet += fmt.Sprintf("\n\n[Content truncated; full page is %v bytes. Use the `find` sub-property with a pattern to locate specific content.]", cached.Field("fullContentBytes"))
	}
	return openPageIR(url, textResult(url, stringField(cached, "title"), snippet))
}

func runBackendOpenPage(op Operation, batch *j.Object) *j.Object {
	if op.Error != "" {
		return SchemaErrorIR(op.URL, op.errorTitle(), op.Error)
	}
	outcome := object(batch.Field(op.URL))
	if outcome.Field("ok") == false {
		return openPageIR(op.URL, errorSnippet("Open page error", stringField(outcome, "output")))
	}
	return openPageSuccessIR(op.URL, object(outcome.Field("cached")))
}

func runBackendFind(op Operation, batch *j.Object) *j.Object {
	if op.Error != "" {
		return findInPageIR(op.URL, op.Pattern, errorSnippet(op.errorTitle(), op.Error))
	}
	outcome := object(batch.Field(op.URL))
	if outcome.Field("ok") == false {
		return findInPageIR(op.URL, op.Pattern, errorSnippet("Find error", stringField(outcome, "output")))
	}
	matches := FindMatches(stringField(object(outcome.Field("cached")), "content"), op.Pattern, 10, 200)
	title := "Matches"
	if matches.Len() == 0 {
		title = "No match"
	}
	return findInPageIR(op.URL, op.Pattern, textResult(op.URL, title, FormatMatches(op.Pattern, op.URL, matches)))
}

func ExecuteOperationToIR(ctx context.Context, op Operation, s *Session, batch *j.Object) (*j.Object, error) {
	switch op.Kind {
	case "search":
		return runBackendSearch(ctx, op, s)
	case "open", "find":
		if op.Error == "" && !batch.Has(op.URL) {
			return nil, j.TypeErrorf("Cannot read properties of undefined (reading 'ok')")
		}
		if op.Kind == "open" {
			return runBackendOpenPage(op, batch), nil
		}
		return runBackendFind(op, batch), nil
	case "unsupported":
		return nil, unsupportedOperationError(op.SubProperty)
	case "wrong-type":
		return SchemaErrorIR("wrong-type sub-property: "+op.SubProperty, "Malformed sub-property", wrongTypeOperationText(op.SubProperty, op.ActualType)), nil
	}
	panic("invalid search operation")
}

func ExecuteOperationToText(ctx context.Context, op Operation, s *Session, batch *j.Object) (string, error) {
	if op.Kind == "wrong-type" {
		return wrongTypeOperationText(op.SubProperty, op.ActualType), nil
	}
	ir, err := ExecuteOperationToIR(ctx, op, s, batch)
	if err != nil {
		return "", err
	}
	return RenderWebSearchCallOutput(ir), nil
}
