package websearch

import (
	"context"
	"fmt"
	"strings"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func imageQueryHeader(query string) string {
	return "Image search results for \"" + query + "\":\n\n"
}

func imageQueryFailure(query, reason string) queryResult {
	return queryResult{imageOutput: imageQueryHeader(query) + searchFailedText(reason), images: searchError(reason)}
}

func runOneImageQuery(ctx context.Context, op Operation, req *j.Object, s *Session, b *ConfiguredBackend) (queryResult, error) {
	out := queryResult{imageOutput: imageQueryHeader(op.Query)}
	if s.IncludeSearchActionSources {
		out.sources = j.NewArray()
	}
	if req == nil {
		out.imageOutput += "(no results)"
		return out, nil
	}
	result, err := s.service.SearchImages(ctx, b, s.APIKeyID, req)
	if err != nil {
		if ctx.Err() != nil {
			return queryResult{}, err
		}
		message, unhandled := errorText(err)
		return imageQueryFailure(op.Query, message), unhandled
	}
	if result.Field("type") == "error" {
		return imageQueryFailure(op.Query, backendMessage(result)), nil
	}

	return renderImageRows(op.Query, array(result.Field("images")), s), nil
}
func renderImageRows(query string, images *j.Array, s *Session) queryResult {
	var sections []string
	out := queryResult{imageOutput: imageQueryHeader(query), images: j.NewArray()}
	if s.IncludeSearchActionSources {
		out.sources = j.NewArray()
	}
	for _, v := range images.All() {
		row := object(v)
		asset := stringField(row, "imageUrl")
		page := stringField(row, "sourceUrl")
		if !isURL(asset) {
			continue
		}
		section := fmt.Sprintf("[%d] Image: %s", len(sections)+1, asset)
		caption := ""
		if s.Filters.Field("imageCaption") == true {
			caption = truncateString(stringField(row, "description"), maxSearchSnippetChars)
		}
		if isURL(page) && comparablePageURL(page) != comparablePageURL(asset) {
			section += "\nSource: " + page
			item := j.NewObject(j.M("type", "image_result"), j.M("image_url", asset), j.M("source_website_url", page))
			setText(item, "caption", caption)
			out.images.Append(item)
			if out.sources != nil {
				out.sources.Append(j.NewObject(j.M("type", "url"), j.M("url", page)))
			}
		}
		if caption != "" {
			section += "\nCaption: " + caption
		}
		sections = append(sections, section)
	}
	if len(sections) == 0 {
		out.imageOutput += "(no results)"
	} else {
		out.imageOutput += strings.Join(sections, "\n\n")
	}
	return out
}

// Keep exact model feedback in replay, separately from structured public
// results (which cannot contain a direct image without its publishing page).
func renderQueryBatch(ops []Operation, rows []queryResult, sources *j.Array) *j.Object {
	var queries, textQueries, imageSections []string
	text, images := j.NewArray(), j.NewArray()
	for i, op := range ops {
		row := rows[i]
		queries = append(queries, op.Query)
		if op.Kind == "image-search" {
			if row.imageOutput != "" {
				imageSections = append(imageSections, row.imageOutput)
			}
			images.Append(row.images.Items()...)
		} else {
			textQueries = append(textQueries, op.Query)
			text.Append(row.results.Items()...)
		}
	}
	ir := searchIRFromQueries(queries, text, sources)
	if len(imageSections) == 0 {
		return ir
	}
	if len(textQueries) != 0 {
		imageSections = append([]string{formatSearchResultsText(strings.Join(textQueries, " | "), text)}, imageSections...)
	}
	text.Append(images.Items()...)
	ir.Set("publicResults", text)
	ir.Set("results", j.NewArray())
	ir.Set("outputText", strings.Join(imageSections, "\n\n"))
	return ir
}
