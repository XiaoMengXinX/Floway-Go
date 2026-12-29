package coretest

import (
	"bytes"
	"context"
	"io"
	"slices"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

// exchange is a prepared answer to an outbound request.
type exchange struct {
	index int // in the list of the turn
	raw   *jsonx.Object
	url   string // if set, the request to be answered
	used  bool
}

// take returns the exchange that answers a request. Those with a URL go first.
func (r *run) take(transport, url string) *exchange {
	r.mu.Lock()
	defer r.mu.Unlock()
	matches := func(url string) func(*exchange) bool {
		return func(x *exchange) bool { return !x.used && x.url == url && x.raw.Field("transport") == transport }
	}
	i := slices.IndexFunc(r.exchanges, matches(url))
	if i < 0 {
		i = slices.IndexFunc(r.exchanges, matches(""))
	}
	if i < 0 {
		return nil
	}
	r.exchanges[i].used = true
	return r.exchanges[i]
}

func (r *run) fetcher(upstream *shared.UpstreamSnapshot) httpx.Fetcher {
	return func(ctx context.Context, url string, init httpx.FetchInit) (*httpx.Response, error) {
		x := r.take("http", url)
		if x == nil {
			r.t.Errorf("no exchange left for %s %s", init.Method, url)
			return nil, errNoExchange
		}
		request := object("transport", "http", "upstreamId", upstream.ID, "url", url, "method", init.Method, "headers", init.Headers)
		if _, inMemory := init.Body.(httpx.BytesBody); init.Body != nil && !inMemory {
			request.Set("contentLength", jsonx.Int(init.Body.ContentLength()))
		}
		r.mu.Lock()
		r.requests = append(r.requests, request)
		r.mu.Unlock()
		r.trace("http.request", x.index)
		if x.raw.Field("upload") != false && init.Body != nil {
			body, err := init.Body.Open(ctx)
			if err != nil {
				return nil, err
			}
			data, err := io.ReadAll(body)
			body.Close()
			if err != nil {
				return nil, err
			}
			request.Set("body", Value(data))
		}
		if state, ok := x.raw.Get("stateDuring"); ok {
			r.mu.Lock()
			r.upstreams[upstream.ID].State = r.decode(state)
			r.mu.Unlock()
		}
		if x.raw.Field("abort") == true {
			r.abort()
			<-ctx.Done()
			return nil, httpx.AbortReason(ctx)
		}
		if description, ok := x.raw.Object("error"); ok {
			return nil, exchangeError(description)
		}
		answer, _ := x.raw.Object("response")
		status, _ := jsonx.ReadSafeInteger(answer.Field("status"))
		response := &httpx.Response{Status: int(status), Headers: httpx.NewHeaders(r.lines(answer.Field("headers"))), URL: url}
		response.StatusText, _ = answer.String("statusText")
		if parts, ok := answer.Array("body"); ok {
			response.Body = &responseBody{run: r, ctx: ctx, index: x.index, parts: parts.Items(), closed: make(chan struct{})}
		}
		return response, nil
	}
}

// responseBody returns one part for each Read.
type responseBody struct {
	run   *run
	ctx   context.Context
	index int

	mu      sync.Mutex
	parts   []any
	pending []byte
	ended   bool
	closed  chan struct{}
}

func (b *responseBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for len(b.pending) == 0 {
		if b.ended {
			return 0, io.EOF
		}
		if len(b.parts) == 0 {
			b.ended = true
			return 0, io.EOF
		}
		part := b.parts[0]
		b.parts = b.parts[1:]
		description, _ := part.(*jsonx.Object)
		if message, ok := description.Get("error"); ok {
			b.ended = true
			return 0, exchangeError(message)
		}
		if description.Field("abort") == true {
			b.mu.Unlock()
			b.run.abort()
			<-b.closed
			b.mu.Lock()
			return 0, io.EOF
		}
		b.pending = b.run.bytes(part)
		if len(b.pending) == 0 {
			return 0, nil
		}
	}
	n := copy(p, b.pending)
	b.pending = b.pending[n:]
	// The final chunk exhausts the scripted body even if its reader stops
	// before asking for the next chunk.
	if len(b.pending) == 0 && len(b.parts) == 0 {
		b.ended = true
		return n, io.EOF
	}
	return n, nil
}

func (b *responseBody) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.ended {
		b.ended = true
		var reason error
		if b.ctx.Err() != nil {
			reason = httpx.AbortReason(b.ctx)
		}
		b.run.trace("http.cancelBody", b.index, reason)
	}
	select {
	case <-b.closed:
	default:
		close(b.closed)
	}
	return nil
}

func (r *run) bytes(v any) []byte {
	switch data := r.decode(v).(type) {
	case string:
		return []byte(data)
	case []byte:
		return bytes.Clone(data)
	}
	r.t.Fatalf("not bytes: %s", render(v))
	return nil
}

func (r *run) lines(v any) []httpx.HeaderLine {
	list, _ := v.(*jsonx.Array)
	var lines []httpx.HeaderLine
	for _, item := range list.All() {
		pair := item.(*jsonx.Array)
		lines = append(lines, httpx.HeaderLine{Name: pair.At(0).(string), Value: r.decode(pair.At(1)).(string)})
	}
	return lines
}
