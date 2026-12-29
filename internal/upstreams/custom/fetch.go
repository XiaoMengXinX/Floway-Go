package custom

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	proxy "github.com/XiaoMengXinX/Floway-Go/internal/proxy/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

const AnthropicVersion = "2023-06-01"

func PathOverrideFor(config *jsonx.Object, key string) string {
	paths, _ := config.Object("pathOverrides")
	if value, ok := paths.String(key); ok {
		return value
	}
	return defaultPaths[key]
}

func trimTrailingSlashes(path string) string { return strings.TrimRight(path, "/") }
func DerivedPathFor(config *jsonx.Object, key, suffix string) string {
	return trimTrailingSlashes(PathOverrideFor(config, key)) + suffix
}

func GeminiModelIDOf(id string) (string, error) {
	model := strings.TrimPrefix(id, "models/")
	if jsonx.Trim(model) == "" {
		return "", fmt.Errorf("Invalid Gemini upstream model id: %s", jsonx.Quote(id))
	}
	return model, nil
}

type uriError struct{}

func (uriError) Error() string     { return "URI malformed" }
func (uriError) ErrorName() string { return "URIError" }

var componentMarks = strings.NewReplacer("+", "%20", "%21", "!", "%27", "'", "%28", "(", "%29", ")", "%2A", "*")

func encodeComponent(s string) (string, error) {
	if !utf8.ValidString(s) {
		return "", uriError{}
	}
	return componentMarks.Replace(url.QueryEscape(s)), nil
}

func GeminiGenerateContentPath(config *jsonx.Object, id, action string) (string, error) {
	model, err := encodeComponent(id)
	if err != nil {
		return "", err
	}
	path := DerivedPathFor(config, "/v1beta/models", "/"+model+":"+action)
	if action == "streamGenerateContent" {
		path += "?alt=sse"
	}
	return path, nil
}

func replaceHeaderLine(lines []httpx.HeaderLine, name, value string) []httpx.HeaderLine {
	out := lines[:0]
	for _, line := range lines {
		if !strings.EqualFold(line.Name, name) {
			out = append(out, line)
		}
	}
	return append(out, httpx.HeaderLine{Name: name, Value: value})
}

// FetchModelsPage sends one catalog request. A nil token denotes the first page.
func FetchModelsPage(ctx context.Context, config *jsonx.Object, init httpx.FetchInit, fetch httpx.Fetcher, token *string) (*httpx.Response, error) {
	var cursor modelsCursor
	if token != nil {
		cursor = modelsCursor{"pageToken", *token}
	}
	return fetchModelsPage(ctx, config, init, fetch, cursor)
}

func DefaultModelsEndpoint(authStyle string) string {
	if authStyle == "x-goog-api-key" {
		return "/v1beta/models"
	}
	return "/v1/models"
}

func fetchModelsPage(ctx context.Context, config *jsonx.Object, init httpx.FetchInit, fetch httpx.Fetcher, cursor modelsCursor) (*httpx.Response, error) {
	settings, _ := config.Object("modelsFetch")
	style, _ := settings.String("authStyle")
	path, ok := settings.String("endpoint")
	if !ok {
		path = DefaultModelsEndpoint(style)
	}
	if cursor.name != "" {
		if prefix, query, hasQuery := strings.Cut(path, "?"); hasQuery {
			path = prefix + "?" + proxy.SetQueryParam(strings.TrimPrefix(query, "?"), cursor.name, cursor.value)
		} else {
			encoded, err := encodeComponent(cursor.value)
			if err != nil {
				return nil, err
			}
			path += "?" + cursor.name + "=" + encoded
		}
	}
	if err := httpx.ValidateRequestHeaders(init.Headers); err != nil {
		return nil, err
	}
	headers := httpx.NewHeaders(nil)
	for _, line := range init.Headers {
		headers.Append(line.Name, strings.Trim(line.Value, " \t\r\n"))
	}
	lines := headers.Lines()
	if key, _ := config.String("apiKey"); key != "" {
		switch style {
		case "x-api-key":
			lines = replaceHeaderLine(lines, "x-api-key", key)
			if !headers.Has("anthropic-version") {
				lines = append(lines, httpx.HeaderLine{Name: "anthropic-version", Value: AnthropicVersion})
			}
		case "x-goog-api-key":
			lines = replaceHeaderLine(lines, "x-goog-api-key", key)
		case "bearer":
			lines = replaceHeaderLine(lines, "Authorization", "Bearer "+key)
		}
	}
	init.Headers = lines
	base, _ := config.String("baseUrl")
	return fetch(ctx, shared.JoinBaseAndPath(base, path), init)
}
