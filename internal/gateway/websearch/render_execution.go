package websearch

import (
	"context"
	"fmt"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"strings"
)

// Render after execution establishes status and operation identity. Signing
// and replay remain the responsibility of the calling protocol.
func renderTypedQuery(op Operation, out SearchOutcome, s *Session) queryResult {
	if op.Kind == "image-search" {
		if out.Status == SearchFailed {
			return imageQueryFailure(op.Query, out.Detail())
		}
		images := j.NewArray()
		for _, im := range out.Images {
			images.Append(im.Object())
		}
		return renderImageRows(op.Query, images, s)
	}
	row := queryResult{results: j.NewArray()}
	if out.Status == SearchFailed {
		row.results = searchError(out.Detail())
		return row
	}
	if s.IncludeSearchActionSources {
		row.sources = j.NewArray()
	}
	for _, hit := range out.Hits {
		var parts []string
		for _, block := range hit.Content {
			parts = append(parts, block.Text)
		}
		row.results.Append(textResult(hit.URL, hit.Title, truncateString(strings.Join(parts, "\n"), maxSearchSnippetChars)))
		if row.sources != nil {
			row.sources.Append(j.NewObject(j.M("type", "url"), j.M("url", hit.URL)))
		}
	}
	return row
}
func renderTypedPage(op Operation, out SearchOutcome) *j.Object {
	if out.Status != SearchOK {
		msg := openFailedText(op.URL, out.Detail())
		if op.Kind == "open" {
			return openPageIR(op.URL, errorSnippet("Open page error", msg))
		}
		return findInPageIR(op.URL, op.Pattern, errorSnippet("Find error", msg))
	}
	if op.Kind == "open" {
		page := out.Page
		snippet := page.Content
		if page.Truncated {
			snippet += fmt.Sprintf("\n\n[Content truncated; full page is %v bytes. Use the `find` sub-property with a pattern to locate specific content.]", page.FullContentBytes)
		}
		title := ""
		if page.Title != nil {
			title = *page.Title
		}
		return openPageIR(op.URL, textResult(op.URL, title, snippet))
	}
	matches := j.NewArray()
	for _, m := range out.Matches {
		matches.Append(j.NewObject(j.M("before", m.Before), j.M("matched", m.Matched), j.M("after", m.After)))
	}
	title := "Matches"
	if matches.Len() == 0 {
		title = "No match"
	}
	return findInPageIR(op.URL, op.Pattern, textResult(op.URL, title, FormatMatches(op.Pattern, op.URL, matches)))
}

// ExecuteAlphaCommands combines diagnostics and executed outcomes in their
// original order without consuming IDs for malformed arguments.
func (s *Session) ExecuteAlphaCommands(ctx context.Context, ops []Operation) (string, error) {
	for _, op := range ops {
		if op.Kind == "unsupported" {
			return "", unsupportedOperationError(op.SubProperty)
		}
	}
	result, err := s.Execute(ctx, s.RequestForCommands(ops))
	if err != nil {
		return "", err
	}
	parts := make([]string, 0, len(ops))
	cursor := 0
	for i, op := range ops {
		switch {
		case op.Kind == "wrong-type":
			parts = append(parts, wrongTypeOperationText(op.SubProperty, op.ActualType))
		case op.Error != "":
			if op.Kind == "find" {
				parts = append(parts, op.Error)
			} else {
				label := op.Query
				if op.Kind == "open" {
					label = op.URL
				}
				parts = append(parts, formatSearchResultsText(label, j.NewArray(errorSnippet(op.errorTitle(), op.Error))))
			}
		default:
			out, err := result.Require(cursor, i)
			if err != nil {
				return "", err
			}
			cursor++
			if op.Kind == "open" || op.Kind == "find" {
				parts = append(parts, RenderWebSearchCallOutput(renderTypedPage(op, out)))
				continue
			}
			row := renderTypedQuery(op, out, s)
			if op.Kind == "image-search" {
				parts = append(parts, row.imageOutput)
			} else {
				parts = append(parts, formatSearchResultsText(op.Query, row.results))
			}
		}
	}
	return strings.Join(parts, "\n\n"), nil
}

// ExecuteHostedCommands groups configuration failures once per hosted call;
// sources are present only when a query has a nonfailed outcome and the
// entire batch has no configuration failure.
func (s *Session) ExecuteHostedCommands(ctx context.Context, ops []Operation) (*j.Object, error) {
	if len(ops) == 1 && ops[0].Error != "" {
		op := ops[0]
		if op.Kind == "find" {
			return findInPageIR(op.URL, op.Pattern, errorSnippet(op.errorTitle(), op.Error)), nil
		}
		label := op.Query
		if op.Kind == "open" {
			label = op.URL
		}
		return SchemaErrorIR(label, op.errorTitle(), op.Error), nil
	}
	if len(ops) == 1 && ops[0].Kind == "unsupported" {
		return nil, unsupportedOperationError(ops[0].SubProperty)
	}
	if len(ops) == 1 && ops[0].Kind == "wrong-type" {
		return SchemaErrorIR("wrong-type sub-property: "+ops[0].SubProperty, "Malformed sub-property", wrongTypeOperationText(ops[0].SubProperty, ops[0].ActualType)), nil
	}
	result, err := s.Execute(ctx, s.RequestForCommands(ops))
	if err != nil {
		return nil, err
	}
	if len(ops) == 1 && (ops[0].Kind == "open" || ops[0].Kind == "find") {
		out, err := result.Require(0, 0)
		if err != nil {
			return nil, err
		}
		return renderTypedPage(ops[0], out), nil
	}
	rows := make([]queryResult, len(ops))
	configFailed, hasSourceOutcome := false, false
	for i, op := range ops {
		out, err := result.Require(i, i)
		if err != nil {
			return nil, err
		}
		if out.Status == SearchFailed && out.Error.Scope == ConfigurationFailure {
			if configFailed {
				continue
			}
			configFailed = true
		}
		if out.Status != SearchFailed && s.IncludeSearchActionSources {
			hasSourceOutcome = true
		}
		rows[i] = renderTypedQuery(op, out, s)
	}
	var sources *j.Array
	if hasSourceOutcome && !configFailed {
		sources = j.NewArray()
		for _, row := range rows {
			sources.Append(row.sources.Items()...)
		}
	}
	return renderQueryBatch(ops, rows, sources), nil
}
