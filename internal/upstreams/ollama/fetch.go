package ollama

import (
	"context"
	"fmt"
	"io"
	"strings"

	"golang.org/x/text/encoding/unicode"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func fetch(ctx context.Context, config *j.Object, path string, init httpx.FetchInit, f httpx.Fetcher) (*httpx.Response, error) {
	headers := httpx.NewHeaders(init.Headers)
	if key, ok := config.String("apiKey"); ok && key != "" {
		value := strings.Trim("Bearer "+key, " \t\r\n")
		if err := httpx.ValidateRequestHeaders([]httpx.HeaderLine{{Name: "authorization", Value: value}}); err != nil {
			return nil, j.TypeErrorf("%s", strings.Replace(err.Error(), "Headers.append:", "Headers.set:", 1))
		}
		headers.Set("authorization", value)
	}
	if init.Body != nil && init.Body.ContentLength() != 0 {
		headers.Set("content-type", "application/json")
	}
	init.Headers = headers.Lines()
	base, _ := config.String("baseUrl")
	return f(context.WithoutCancel(ctx), s.JoinBaseAndPath(base, path), init)
}

func FetchTags(ctx context.Context, c *j.Object, f httpx.Fetcher) (*httpx.Response, error) {
	return fetch(ctx, c, "/api/tags", httpx.FetchInit{Method: "GET"}, f)
}

func FetchShow(ctx context.Context, c *j.Object, name string, f httpx.Fetcher) (*httpx.Response, error) {
	return fetch(ctx, c, "/api/show", httpx.FetchInit{Method: "POST", Body: httpx.BytesBody(`{"name":` + j.Quote(name) + `}`)}, f)
}

func observationInit() httpx.FetchInit {
	return httpx.FetchInit{Method: "GET", Headers: []httpx.HeaderLine{{Name: "accept", Value: "application/json"}}}
}

func FetchUsage(ctx context.Context, c *j.Object, f httpx.Fetcher) (*httpx.Response, error) {
	return fetch(ctx, c, "/api/usage", observationInit(), f)
}

func FetchBalance(ctx context.Context, c *j.Object, f httpx.Fetcher) (*httpx.Response, error) {
	return fetch(ctx, c, "/api/balance", observationInit(), f)
}

func FetchMe(ctx context.Context, c *j.Object, f httpx.Fetcher) (*httpx.Response, error) {
	init := observationInit()
	init.Method = "POST"
	init.Body = httpx.BytesBody("{}")
	return fetch(ctx, c, "/api/me", init, f)
}

func readObservation(response *httpx.Response, path string) (*j.Object, error) {
	var text string
	if response.Body != nil {
		defer response.Body.Close()
		data, err := io.ReadAll(unicode.UTF8BOM.NewDecoder().Reader(response.Body))
		if err != nil {
			return nil, err
		}
		text = string(data)
	}
	status := response.Status
	if status < 200 || status >= 300 {
		snippet := j.Slice(j.Trim(text), 0, 256)
		return nil, fmt.Errorf("Ollama %s returned %d: %s", path, status, snippet)
	}
	value, err := zodx.ParseJSON(text)
	if err != nil {
		return nil, j.WithCause(fmt.Errorf("Ollama %s returned a non-JSON body (%d)", path, status), err)
	}
	o, ok := value.(*j.Object)
	if !ok {
		return nil, fmt.Errorf("Ollama %s returned a non-object body (%d)", path, status)
	}
	return o, nil
}
