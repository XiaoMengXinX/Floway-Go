package websearch

import (
	"fmt"
	"strings"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func textResult(url, title, snippet string) *j.Object {
	return j.NewObject(j.M("type", "text_result"), j.M("url", url), j.M("title", title), j.M("snippet", snippet))
}

func errorSnippet(title, snippet string) *j.Object { return textResult("", title, snippet) }

func callIR(action *j.Object, results *j.Array) *j.Object {
	return j.NewObject(j.M("action", action), j.M("results", results))
}

func searchIRFromQueries(queries []string, results, sources *j.Array) *j.Object {
	action := j.NewObject(j.M("type", "search"), j.M("query", strings.Join(queries, " | ")), j.M("queries", stringArray(queries)))
	if sources != nil {
		action.Set("sources", sources)
	}
	return callIR(action, results)
}

func searchIR(query string, results, sources *j.Array) *j.Object {
	return searchIRFromQueries([]string{query}, results, sources)
}

func openPageIR(url string, result *j.Object) *j.Object {
	action := j.NewObject(j.M("type", "open_page"))
	setText(action, "url", url)
	return callIR(action, j.NewArray(result))
}

func findInPageIR(url, pattern string, result *j.Object) *j.Object {
	return callIR(j.NewObject(j.M("type", "find_in_page"), j.M("url", url), j.M("pattern", pattern)), j.NewArray(result))
}

func SchemaErrorIR(label, title, snippet string) *j.Object {
	return searchIR(label, j.NewArray(errorSnippet(title, snippet)), nil)
}

func UnsupportedLocalWebSearchFeatureIR(action *j.Object, message string) *j.Object {
	out := callIR(action, j.NewArray(errorSnippet("Unsupported search feature", message)))
	out.Set("outputText", message)
	return out
}

func searchFailedText(message string) string { return "Search failed: " + message }

func openFailedText(url, message string) string {
	return "Error fetching URL `" + url + "`: " + message
}

func wrongTypeOperationText(p, t string) string {
	return "Error: the `" + p + "` sub-property must be an array of objects; got " + t + "."
}

func ActionSearchQueries(action *j.Object) []string {
	if a, ok := action.Array("queries"); ok {
		return stringsOf(a)
	}
	if query, ok := action.String("query"); ok {
		return []string{query}
	}
	return []string{}
}

func formatSearchResultsText(label string, results *j.Array) string {
	var buf strings.Builder
	fmt.Fprintf(&buf, "Search results for \"%s\":\n\n", label)
	if results.Len() == 0 {
		buf.WriteString("(no results)")
	}
	for i, v := range results.All() {
		if i > 0 {
			buf.WriteString("\n\n")
		}
		row := object(v)
		fmt.Fprintf(&buf, "[%d] %s\n%s\n%s", i+1, stringField(row, "title"), stringField(row, "url"), stringField(row, "snippet"))
	}
	return buf.String()
}

func renderOperationOutputText(action *j.Object, results *j.Array) string {
	switch action.Field("type") {
	case "search":
		return formatSearchResultsText(strings.Join(ActionSearchQueries(action), " | "), results)
	case "open_page":
		if results.Len() == 0 {
			return "Open " + stringOr(action, "url", "(no url)") + ": (no body returned)"
		}
	}
	if results.Len() == 0 {
		return ""
	}
	return stringField(object(results.At(0)), "snippet")
}

func RenderWebSearchCallOutput(ir *j.Object) string {
	if text, ok := ir.String("outputText"); ok {
		return text
	}
	return renderOperationOutputText(object(ir.Field("action")), array(ir.Field("results")))
}
