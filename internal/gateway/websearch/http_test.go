package websearch

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	v "github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

type vectorError struct{ name, message string }

func (e vectorError) Error() string { return e.message }

func (e vectorError) ErrorName() string { return e.name }

func vectorReason(value any) error {
	switch e := value.(type) {
	case *v.Error:
		return vectorError{e.Name, e.Message}
	case *j.Object:
		if raw, ok := e.Get("thrown"); ok {
			return &pipeline.Thrown{Value: raw}
		}
		return vectorError{stringField(e, "name"), stringField(e, "message")}
	case error:
		return e
	}
	if value == j.Undefined {
		return nil
	}
	return &pipeline.Thrown{Value: value}
}

type errorReader struct{ err error }

func (r errorReader) Read([]byte) (int, error) { return 0, r.err }

func vectorResponse(o *j.Object) (*httpx.Response, error) {
	if e, ok := o.Get("error"); ok {
		return nil, vectorReason(e)
	}
	var readers []io.Reader
	if raw, ok := o.Get("body"); ok {
		switch data := raw.(type) {
		case string:
			readers = append(readers, strings.NewReader(j.ToWellFormed(data)))
		case []byte:
			readers = append(readers, bytes.NewReader(data))
		}
	}
	for _, chunk := range array(o.Field("chunks")).All() {
		readers = append(readers, strings.NewReader(chunk.(string)))
	}
	if e, ok := o.Get("bodyError"); ok {
		readers = append(readers, errorReader{vectorReason(e)})
	}
	res := &httpx.Response{Status: intField(o, "status")}
	if len(readers) > 0 {
		res.Body = io.NopCloser(io.MultiReader(readers...))
	}
	return res, nil
}

func httpVector(c *v.Case) {
	symbol := stringField(c.Raw, "symbol")
	name, method, _ := strings.Cut(symbol, ".")
	ctx := context.Background()
	signal := object(c.Field("signal"))
	var cancel context.CancelCauseFunc
	if signal != nil {
		ctx, cancel = context.WithCancelCause(ctx)
		defer cancel(nil)
		if signal.Field("state") == "aborted" {
			cancel(vectorReason(signal.Field("reason")))
		}
	}
	exchanges := array(c.Field("exchanges"))
	pending := slices.Clone(exchanges.Items())
	var mu sync.Mutex
	var sleeps []int
	var options BackendOptions
	options.Sleep = func(ctx context.Context, delay time.Duration) error {
		mu.Lock()
		defer mu.Unlock()
		sleeps = append(sleeps, int(delay.Milliseconds()))
		if len(sleeps) == intField(signal, "abortAtSleep") {
			cancel(vectorReason(signal.Field("reason")))
		}
		return httpx.AbortReason(ctx)
	}
	// Exercise the shared fetcher's preflight checks with a dialer that cannot connect.
	preflight := httpx.NewClient(httpx.ClientOptions{Dial: func(context.Context, string, string) (net.Conn, error) {
		c.Errorf("unexpected dial")
		return nil, errors.New("unexpected dial")
	}})
	options.Fetch = func(ctx context.Context, url string, init httpx.FetchInit) (*httpx.Response, error) {
		if exchanges.Len() == 0 {
			return preflight.Fetch(ctx, url, init)
		}
		headers := j.NewArray()
		for _, h := range init.Headers {
			headers.Append(j.NewArray(h.Name, h.Value))
		}
		req := j.NewObject(j.M("method", init.Method), j.M("url", url), j.M("headers", headers))
		if init.Body != nil {
			data, err := httpx.ReadReplayableBody(ctx, init.Body)
			if err != nil {
				return nil, err
			}
			req.Set("body", string(data))
		}
		req.Set("signal", ctx.Done() != nil)
		mu.Lock()
		defer mu.Unlock()
		idx := 0
		if method == "fetchPage" && name != "tavily" {
			idx = slices.IndexFunc(pending, func(v any) bool { return object(object(v).Field("request")).Field("body") == req.Field("body") })
		}
		if idx < 0 || idx >= len(pending) {
			c.Errorf("unexpected request %s %v", url, req.Field("body"))
			return nil, errors.New("unexpected request")
		}
		exchange := object(pending[idx])
		pending = slices.Delete(pending, idx, idx+1)
		if diff := v.Diff(exchange.Field("request"), req); diff != "" {
			c.Errorf("request: %s", diff)
		}
		response := object(exchange.Field("response"))
		if reason, ok := response.Get("abort"); ok {
			cancel(vectorReason(reason))
			return nil, httpx.AbortReason(ctx)
		}
		return vectorResponse(response)
	}
	r := object(c.Arg(0))
	if symbol == "testWebSearchConfigConnection" {
		c.Check(TestWebSearchConfigConnection(ctx, vectorConfig(r), options))
	} else {
		b := backendFactories[contracts.WebSearchBackendName(name)].create(stringField(c.Raw, "apiKey"), options)
		switch method {
		case "search":
			c.Check(b.Search(ctx, r))
		case "searchImages":
			c.Check(b.SearchImages(ctx, r))
		case "fetchPage":
			c.Check(b.FetchPage(ctx, r))
		}
	}
	if len(pending) != 0 {
		c.Errorf("%d missing requests", len(pending))
	}
	expected := array(c.Raw.Field("sleeps"))
	want := make([]int, expected.Len())
	for i, n := range expected.All() {
		want[i] = int(n.(j.Number).Float64())
	}
	if method == "fetchPage" {
		slices.Sort(want)
		slices.Sort(sleeps)
	}
	if !slices.Equal(sleeps, want) {
		c.Errorf("sleeps = %v, want %v", sleeps, want)
	}
}
