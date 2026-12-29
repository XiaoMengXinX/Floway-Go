package custom_test

import (
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/custom"
)

func lines(raw any) []httpx.HeaderLine {
	var out []httpx.HeaderLine
	switch v := raw.(type) {
	case *jsonx.Object:
		for k, s := range v.All() {
			out = append(out, httpx.HeaderLine{Name: k, Value: s.(string)})
		}
	case *jsonx.Array:
		for _, item := range v.All() {
			pair := item.(*jsonx.Array)
			out = append(out, httpx.HeaderLine{Name: pair.At(0).(string), Value: pair.At(1).(string)})
		}
	}
	return out
}

func checkFetch(c *testvec.Case) {
	mode := c.Raw.Field("symbol")
	var exchanges *jsonx.Array
	requests := jsonx.NewArray()
	fetch := func(_ context.Context, url string, init httpx.FetchInit) (*httpx.Response, error) {
		if init.Body != nil || init.Stream != nil {
			c.Fatal("unexpected request body")
		}
		index := requests.Len()
		requests.Append(jsonx.NewObject(jsonx.M("url", url), jsonx.M("method", init.Method), jsonx.M("headers", coretest.Value(init.Headers))))
		if exchanges == nil {
			return &httpx.Response{Status: 200}, nil
		}
		if index >= exchanges.Len() {
			c.Fatal("unexpected request")
		}
		x := exchanges.At(index).(*jsonx.Object)
		if msg, ok := x.String("error"); ok {
			return nil, errors.New(msg)
		}
		status := 200
		if n, ok := jsonx.ReadSafeInteger(x.Field("status")); ok {
			status = int(n)
		}
		body, ok := x.String("body")
		if !ok {
			b, err := jsonx.Encode(x.Field("body"))
			if err != nil {
				c.Fatal(err)
			}
			body = string(b)
		}
		return &httpx.Response{Status: status, Headers: httpx.NewHeaders(lines(x.Field("headers"))), Body: io.NopCloser(strings.NewReader(body))}, nil
	}
	var result any
	var err error
	switch mode {
	case "customFetchModels":
		args := c.Arg(1).(*jsonx.Object)
		method, _ := args.String("method")
		var token *string
		if s, ok := c.Arg(2).(string); ok {
			token = &s
		}
		_, err = custom.FetchModelsPage(c.Context(), c.Arg(0).(*jsonx.Object), httpx.FetchInit{Method: method, Headers: lines(args.Field("headers"))}, fetch, token)
		c.Check(requests, err)
		return
	case "fetchCustomModels":
		exchanges = c.Arg(1).(*jsonx.Array)
		result, err = custom.FetchModels(c.Context(), c.Arg(0).(*jsonx.Object), fetch)
	case "customUpstreamRegistration.getModels":
		exchanges = c.Arg(2).(*jsonx.Array)
		result, err = custom.Registration.GetModels(c.Context(), record(c.Arg(0)), core.ModelsRequest{ManualModels: manual(c.Arg(1)), Fetcher: fetch})
	}
	if requests.Len() != exchanges.Len() {
		c.Errorf("used %d of %d exchanges", requests.Len(), exchanges.Len())
	}
	c.Diff("requests", c.Raw.Field("requests"), requests)
	if err != nil {
		coretest.Check(c, nil, err)
	} else {
		c.Check(result, nil)
	}
}

func TestCancelCatalogFetch(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancelCause(t.Context())
	stop := errors.New("cancel listing")
	config := jsonx.NewObject(jsonx.M("baseUrl", "https://example.com"), jsonx.M("apiKey", ""))
	fetch := func(ctx context.Context, _ string, _ httpx.FetchInit) (*httpx.Response, error) {
		cancel(stop)
		return nil, context.Cause(ctx)
	}
	if _, err := custom.FetchModels(ctx, config, fetch); !errors.Is(err, stop) {
		t.Fatalf("lost cancellation cause: %v", err)
	}
}

func TestModelsHeaders(t *testing.T) {
	calls := 0
	fetch := func(_ context.Context, _ string, init httpx.FetchInit) (*httpx.Response, error) {
		calls++
		if len(init.Headers) != 1 || init.Headers[0].Value != "abc" {
			t.Fatal(init.Headers)
		}
		return &httpx.Response{}, nil
	}
	for _, name := range []string{"X-Test", "bad name"} {
		_, err := custom.FetchModelsPage(t.Context(), jsonx.NewObject(jsonx.M("baseUrl", "https://example.com")), httpx.FetchInit{Headers: []httpx.HeaderLine{{Name: name, Value: "  abc\t"}}}, fetch, nil)
		if (err == nil) != (name == "X-Test") || calls != 1 {
			t.Fatal(name, err, calls)
		}
	}
}

func TestModelsPaginationBounds(t *testing.T) {
	for _, tc := range []struct {
		name     string
		requests int
		cause    string
	}{
		{"constant", 2, "Upstream /models pagination repeated cursor pageToken=1"},
		{"cycle", 3, "Upstream /models pagination repeated cursor pageToken=1"},
		{"endless", 100, "Upstream /models pagination exceeded 100 pages"},
		{"terminal", 100, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			fetch := func(_ context.Context, _ string, _ httpx.FetchInit) (*httpx.Response, error) {
				calls++
				if calls > tc.requests {
					t.Fatal("followed extra cursor")
				}
				token := strconv.Itoa(calls)
				switch tc.name {
				case "constant", "cycle":
					if calls == tc.requests {
						token = "1"
					}
				case "terminal":
					if calls == tc.requests {
						token = ""
					}
				}
				body := `{"models":[{"name":"models/a"}],"nextPageToken":"` + token + `"}`
				return &httpx.Response{Status: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
			}
			config := jsonx.NewObject(jsonx.M("baseUrl", "https://example.com"))
			got, err := custom.FetchModels(t.Context(), config, fetch)
			if calls != tc.requests {
				t.Fatalf("requests = %d, want %d", calls, tc.requests)
			}
			if tc.cause == "" {
				data, _ := got.Array("data")
				if err != nil || data.Len() != 1 {
					t.Fatalf("catalog = %v, err = %v", got, err)
				}
				return
			}
			var failed *core.ModelsUnavailableError
			if got != nil || !errors.As(err, &failed) || failed.HTTPResponse != nil || failed.Cause == nil || failed.Cause.Error() != tc.cause {
				t.Fatalf("catalog = %v, failure = %#v", got, err)
			}
		})
	}
}

func TestModelsCursorQuery(t *testing.T) {
	config := jsonx.NewObject(jsonx.M("baseUrl", "https://example.com"),
		jsonx.M("modelsFetch", jsonx.NewObject(jsonx.M("endpoint", "/m??after=z&x=1"))))
	var urls []string
	fetch := func(_ context.Context, url string, _ httpx.FetchInit) (*httpx.Response, error) {
		urls = append(urls, url)
		body := `{"data":[{"id":"a"}],"has_more":true,"last_id":null}`
		return &httpx.Response{Status: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	}
	_, err := custom.FetchModels(t.Context(), config, fetch)
	if len(urls) != 2 || urls[0] != "https://example.com/m??after=z&x=1" || urls[1] != "https://example.com/m?after=z&x=1&after_id=a" {
		t.Fatal(urls)
	}
	if cause := errors.Unwrap(err); cause == nil || cause.Error() != "Upstream /models pagination repeated cursor after_id=a" {
		t.Fatalf("unexpected failure: %v", cause)
	}
}
