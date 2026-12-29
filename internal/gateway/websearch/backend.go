package websearch

import (
	"context"
	"fmt"
	"io"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
	"golang.org/x/text/encoding/unicode"
)

const (
	DefaultWebSearchResultCount = 10
	DefaultFetchPageMaxBytes    = 10240
	maxWebSearchQueryLength     = 1000
	maxProviderErrorBodyBytes   = 8192
)

type Backend interface {
	Search(context.Context, *j.Object) (*j.Object, error)
	SearchImages(context.Context, *j.Object) (*j.Object, error)
	FetchPage(context.Context, *j.Object) (*j.Object, error)
}

type BackendOptions struct {
	Fetch httpx.Fetcher
	Sleep func(context.Context, time.Duration) error
}

type provider struct {
	key string
	BackendOptions
}

var retryDelays = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second}

func retryableHTTPStatus(status int) bool {
	switch status {
	case 429, 500, 502, 503, 504:
		return true
	}
	return false
}

func discardResponseBody(res *httpx.Response) {
	if res.Body != nil {
		_ = res.Body.Close()
	}
}

type dispatchKey struct{}

// Advance the batch at the first fetch, or on return for local validation failures.
func startDispatch(ctx context.Context, run func(context.Context)) {
	ready := make(chan struct{})
	advance := sync.OnceFunc(func() { close(ready) })
	go func() {
		defer advance()
		run(context.WithValue(ctx, dispatchKey{}, advance))
	}()
	<-ready
}

func advanceDispatch(ctx context.Context) {
	if advance, ok := ctx.Value(dispatchKey{}).(func()); ok {
		advance()
	}
}

func (p provider) fetchWithRetry(ctx context.Context, url string, init httpx.FetchInit, retry bool) (*httpx.Response, error) {
	fetch := p.Fetch
	if fetch == nil {
		fetch = platform.Fetcher()
	}
	sleep := p.Sleep
	if sleep == nil {
		sleep = platform.Sleep
	}
	advanceDispatch(ctx)
	for i := 0; ; i++ {
		res, err := fetch(ctx, url, init)
		if err != nil || !retry || !retryableHTTPStatus(res.Status) || i == len(retryDelays) {
			return res, err
		}
		discardResponseBody(res)
		if err := sleep(ctx, retryDelays[i]); err != nil {
			return nil, err
		}
	}
}

func (p provider) post(ctx context.Context, url string, headers []httpx.HeaderLine, body *j.Object, retry bool) (*httpx.Response, error) {
	data, err := j.Encode(body)
	if err != nil {
		return nil, err
	}
	return p.fetchWithRetry(ctx, url, httpx.FetchInit{Method: "POST", Headers: headers, Body: httpx.BytesBody(data)}, retry)
}

func HTTPStatusToErrorCode(status int) string {
	switch status {
	case 429:
		return "too_many_requests"
	case 413:
		return "request_too_large"
	case 400:
		return "invalid_tool_input"
	}
	return "unavailable"
}

func failure(code, message string) *j.Object {
	return j.NewObject(j.M("type", "error"), j.M("errorCode", code), j.M("message", message))
}

func unavailable(message string) *j.Object { return failure("unavailable", message) }

func success(key string, values *j.Array) *j.Object {
	return j.NewObject(j.M("type", "ok"), j.M(key, values))
}

func caught(err error, fallback string) *j.Object {
	if _, ok := err.(*pipeline.Thrown); ok {
		return unavailable(fallback)
	}
	return unavailable(err.Error())
}

func errorText(err error) (string, error) {
	if thrown, ok := err.(*pipeline.Thrown); ok {
		return common.ToString(thrown.Value)
	}
	return err.Error(), nil
}

func validateWebSearchQuery(query string) (string, *j.Object) {
	query = j.Trim(query)
	if query == "" {
		return "", failure("invalid_tool_input", "Search query must not be empty.")
	}
	if j.UTF16Len(query) > maxWebSearchQueryLength {
		return "", failure("query_too_long", "Search query must be at most 1000 characters.")
	}
	return query, nil
}

func resultLimit(request *j.Object) float64 {
	if n, ok := request.Number("maxResults"); ok {
		return n.Float64()
	}
	return DefaultWebSearchResultCount
}

func ResolveFetchPageMaxBytes(v j.Value) (float64, error) {
	if v == j.Undefined {
		return DefaultFetchPageMaxBytes, nil
	}
	fail := func() (float64, error) {
		text, err := jsString(v)
		if err != nil {
			return 0, err
		}
		return 0, j.RangeErrorf("maxBytes must be a positive finite number: %s.", text)
	}
	n, ok := v.(j.Number)
	if !ok {
		return fail()
	}
	size := math.Floor(n.Float64())
	if size <= 0 || math.IsNaN(size) || math.IsInf(size, 0) {
		return fail()
	}
	return size, nil
}

// jsString converts a parsed JSON value as JavaScript's String() does.
func jsString(v j.Value) (string, error) {
	switch v := v.(type) {
	case j.Number:
		return j.FormatFloat(v.Float64()), nil
	case *j.Array:
		items := make([]string, 0, v.Len())
		for _, item := range v.All() {
			if item == nil || item == j.Undefined {
				items = append(items, "")
				continue
			}
			text, err := jsString(item)
			if err != nil {
				return "", err
			}
			items = append(items, text)
		}
		return strings.Join(items, ","), nil
	case *j.Object:
		if v != nil && v.Has("toString") {
			return "", j.TypeErrorf("Cannot convert object to primitive value")
		}
		return "[object Object]", nil
	}
	if text, ok := v.(string); ok {
		return text, nil
	}
	text, err := common.ToString(v)
	if err != nil {
		return "", err
	}
	return text, nil
}

func readBodyCapped(res *httpx.Response, maxBytes int64) (string, error) {
	if res.Body == nil {
		return "", nil
	}
	defer discardResponseBody(res)
	r := io.LimitReader(res.Body, maxBytes)
	data, err := io.ReadAll(unicode.UTF8BOM.NewDecoder().Reader(r))
	return string(data), err
}

func readJSON(res *httpx.Response) (*j.Object, error) {
	text, err := readBodyCapped(res, math.MaxInt64)
	if err != nil {
		return nil, err
	}
	v, err := zodx.ParseJSON(text)
	return object(v), err
}

func extractWebSearchBackendErrorMessage(res *httpx.Response, fallback string) (string, error) {
	text, err := readBodyCapped(res, maxProviderErrorBodyBytes)
	if err != nil {
		return "", err
	}
	if text == "" {
		return fallback, nil
	}
	value, _ := zodx.ParseJSON(text)
	o := object(value)
	for _, key := range []string{"detail", "error", "message", "userMessage", "technicalDetails"} {
		if s, ok := o.String(key); ok {
			return s, nil
		}
		if key == "error" {
			if s, ok := object(o.Field(key)).String("message"); ok {
				return s, nil
			}
		}
	}
	return text, nil
}

func statusOK(status int) bool { return status >= 200 && status < 300 }

func httpFailure(res *httpx.Response, fallback, thrown string) *j.Object {
	message, err := extractWebSearchBackendErrorMessage(res, fallback)
	if err != nil {
		return caught(err, thrown)
	}
	return failure(HTTPStatusToErrorCode(res.Status), message)
}

func searchFailure(res *httpx.Response, name string) *j.Object {
	fallback := name + " search failed."
	msg := fallback
	switch res.Status {
	case 429:
		msg = name + " rate limited the request."
	case 400:
		msg = name + " rejected the search query."
	case 413:
		msg = name + " rejected the request as too large."
	}
	return httpFailure(res, msg, fallback)
}

func unexpectedShape(name string) *j.Object {
	return unavailable(name + " returned an unexpected payload shape; check provider status.")
}

func ToWebSearchTextBlocks(content j.Value) *j.Array {
	a := j.NewArray()
	s, _ := content.(string)
	if s = j.Trim(s); s != "" {
		a.Append(j.NewObject(j.M("type", "text"), j.M("text", s)))
	}
	return a
}

func normalizeResult(o *j.Object, content j.Value, ages ...string) *j.Object {
	title, okTitle := o.String("title")
	url, okURL := o.String("url")
	if !okURL || !okTitle {
		return nil
	}
	item := j.NewObject(j.M("source", url), j.M("title", title))
	for _, key := range ages {
		if age := stringField(o, key); j.Trim(age) != "" {
			item.Set("pageAge", age)
			break
		}
	}
	item.Set("content", ToWebSearchTextBlocks(content))
	return item
}

func imageResult(url, source, title, domain, description string) *j.Object {
	url = j.Trim(url)
	if url == "" {
		return nil
	}
	source = j.Trim(source)
	if domain = j.Trim(domain); domain == "" {
		domain, _ = ExtractURLHostname(firstNonempty(source, url))
	}
	item := j.NewObject(j.M("imageUrl", url))
	setText(item, "sourceUrl", source)
	setText(item, "title", j.Trim(title))
	setText(item, "domain", domain)
	setText(item, "description", j.Trim(description))
	return item
}

func firstNonempty(s, fallback string) string {
	if s != "" {
		return s
	}
	return fallback
}

func normalizedResults(key string, items *j.Array, limit float64, normalize func(*j.Object) *j.Object) *j.Object {
	out := j.NewArray()
	for _, v := range items.All() {
		if row := normalize(object(v)); row != nil {
			out.Append(row)
		}
	}
	end := math.Trunc(limit)
	if math.IsNaN(end) {
		end = 0
	}
	if end < 0 {
		end = max(0, float64(out.Len())+end)
	}
	if end < float64(out.Len()) {
		out = j.NewArray(out.Items()[:int(end)]...)
	}
	return success(key, out)
}

func country(request *j.Object) string {
	return j.Trim(stringField(object(request.Field("userLocation")), "country"))
}

func languageTag(request *j.Object) string {
	return lower(strings.ReplaceAll(j.Trim(stringField(request, "language")), "_", "-"))
}

func twoLetters(s string) bool {
	return len(s) == 2 && s[0] >= 'a' && s[0] <= 'z' && s[1] >= 'a' && s[1] <= 'z'
}

func chineseTag(tag string) string {
	switch {
	case tag == "zh" || tag == "zh-hans" || strings.HasPrefix(tag, "zh-hans-") || tag == "zh-cn" || tag == "zh-sg":
		return "zh-cn"
	case tag == "zh-hant" || strings.HasPrefix(tag, "zh-hant-") || tag == "zh-tw" || tag == "zh-hk" || tag == "zh-mo":
		return "zh-tw"
	}
	return ""
}

func pageResult(url string, title j.Value, content string, maxBytes float64) *j.Object {
	o := j.NewObject(j.M("url", url))
	if s, ok := title.(string); ok {
		o.Set("title", s)
	}
	o.Assign(TruncateUTF8(content, maxBytes))
	return o
}

func pageFailure(url, code string) *j.Object {
	return j.NewObject(j.M("url", url), j.M("errorCode", code))
}

func pageResults(pages, failures *j.Array) *j.Object {
	out := success("pages", pages)
	out.Set("failures", failures)
	return out
}

type pageOutcome struct {
	status  int
	page    *j.Object
	message string
}

func failedPage(res *httpx.Response) (pageOutcome, error) {
	msg, err := extractWebSearchBackendErrorMessage(res, fmt.Sprintf("HTTP %d", res.Status))
	return pageOutcome{status: res.Status, message: msg}, err
}
