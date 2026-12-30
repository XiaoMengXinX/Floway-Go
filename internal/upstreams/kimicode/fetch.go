package kimicode

import (
	"context"
	"fmt"
	"io"

	"golang.org/x/text/encoding/unicode"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

var baseURLs = map[string]string{"china": "https://api.kimi.com/coding/v1", "overseas": "https://api.kimi.ai/coding/v1"}

func URL(config *j.Object, path string) string {
	region, _ := config.String("region")
	return s.JoinBaseAndPath(baseURLs[region], path)
}

func Fetch(ctx context.Context, config *j.Object, path string, init httpx.FetchInit, f httpx.Fetcher) (*httpx.Response, error) {
	headers := httpx.NewHeaders(init.Headers)
	key, _ := config.String("apiKey")
	if err := core.SetBearerToken(headers, key); err != nil {
		return nil, err
	}
	if init.Stream != nil || init.Body != nil && init.Body != httpx.TextBody("") {
		headers.Set("content-type", "application/json")
	}
	init.Headers = headers.Lines()
	return f(ctx, URL(config, path), init)
}

func ReadJSON(r *httpx.Response, path string) (any, error) {
	var text string
	if r.Body != nil {
		defer r.Body.Close()
		data, err := io.ReadAll(unicode.UTF8BOM.NewDecoder().Reader(r.Body))
		if err != nil {
			return nil, err
		}
		text = string(data)
	}
	if r.Status < 200 || r.Status >= 300 {
		return nil, fmt.Errorf("Kimi Code %s returned %d: %s", path, r.Status, text)
	}
	return zodx.ParseJSON(text)
}
