package app_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

type pluginExchanges struct {
	step    *jsonx.Object
	mu      sync.Mutex
	pending []*jsonx.Object
	trace   *jsonx.Array
}

func newPluginExchanges(step *jsonx.Object) *pluginExchanges {
	x := &pluginExchanges{step: step, trace: jsonx.NewArray()}
	exchanges, _ := step.Array("exchanges")
	for _, v := range exchanges.All() {
		x.pending = append(x.pending, v.(*jsonx.Object))
	}
	return x
}

func (x *pluginExchanges) Check(c *testvec.Case) {
	c.Helper()
	x.mu.Lock()
	defer x.mu.Unlock()
	want, ok := x.step.Array("trace")
	if !ok {
		want = jsonx.NewArray()
	}
	c.Diff("trace", want, x.trace)
	unused, _ := jsonx.ReadSafeInteger(x.step.Field("unusedExchanges"))
	c.Diff("unusedExchanges", jsonx.Int(unused), jsonx.Int(int64(len(x.pending))))
}

func (x *pluginExchanges) take(url string, request *jsonx.Object) *jsonx.Object {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.trace.Append(jsonx.NewArray("http", request))
	for i, e := range x.pending {
		if e.Field("url") == url {
			x.pending = append(x.pending[:i], x.pending[i+1:]...)
			return e
		}
	}
	return nil
}

func (x *pluginExchanges) Fetch(ctx context.Context, url string, init httpx.FetchInit) (*httpx.Response, error) {
	request := jsonx.NewObject()
	request.Set("url", url)
	method := init.Method
	if method == "" {
		method = "GET"
	}
	request.Set("method", method)
	headers := jsonx.NewArray()
	for _, h := range httpx.NewHeaders(init.Headers).Lines() {
		headers.Append(jsonx.NewArray(h.Name, h.Value))
	}
	request.Set("headers", headers)
	if init.Body != nil || init.Stream != nil {
		var data []byte
		var err error
		if init.Stream != nil {
			defer init.Stream.Close()
			data, err = io.ReadAll(init.Stream)
		} else {
			data, err = httpx.ReadReplayableBody(ctx, init.Body)
		}
		if err != nil {
			return nil, err
		}
		request.Set("body", string([]rune(strings.TrimPrefix(string(data), "\uFEFF"))))
	}
	e := x.take(url, request)
	if e == nil {
		return nil, fmt.Errorf("scenario: no exchange for %s", url)
	}
	if msg, ok := e.String("error"); ok {
		return nil, errors.New(msg)
	}
	res := &httpx.Response{Status: 200, Headers: httpx.NewHeaders(nil)}
	if status, ok := jsonx.ReadSafeInteger(e.Field("status")); ok {
		res.Status = int(status)
	}
	events, sse := e.Array("sse")
	if lines, ok := e.Array("headers"); ok {
		for _, v := range lines.All() {
			pair := v.(*jsonx.Array)
			res.Headers.Append(pair.At(0).(string), pair.At(1).(string))
		}
	} else if sse {
		res.Headers.Set("content-type", "text/event-stream")
	} else {
		res.Headers.Set("content-type", "application/json")
	}
	if sse {
		res.Body = &pluginEventBody{ctx: ctx, x: x, events: events}
	} else if res.Status != 204 && res.Status != 205 && res.Status != 304 {
		var body string
		if v, ok := e.Get("body"); ok {
			var err error
			body, err = pluginExchangeText(v)
			if err != nil {
				return nil, err
			}
		}
		res.Body = io.NopCloser(strings.NewReader(body))
	}
	return res, nil
}

func pluginExchangeText(v jsonx.Value) (string, error) {
	if s, ok := v.(string); ok {
		return jsonx.ToWellFormed(s), nil
	}
	data, err := jsonx.Encode(v)
	return string(data), err
}

type pluginEventBody struct {
	ctx    context.Context
	x      *pluginExchanges
	events *jsonx.Array
	next   int
	chunk  string
}

func (b *pluginEventBody) Read(p []byte) (int, error) {
	b.x.mu.Lock()
	defer b.x.mu.Unlock()
	if b.chunk == "" {
		if b.next == b.events.Len() {
			return 0, io.EOF
		}
		text, err := pluginExchangeText(b.events.At(b.next))
		if err != nil {
			return 0, err
		}
		b.next++
		b.chunk = "data: " + text + "\n\n"
	}
	n := copy(p, b.chunk)
	b.chunk = b.chunk[n:]
	return n, nil
}

func (b *pluginEventBody) Close() error {
	b.x.mu.Lock()
	defer b.x.mu.Unlock()
	if b.next == b.events.Len() && b.chunk == "" {
		return nil
	}
	b.next = b.events.Len()
	b.chunk = ""
	reason := "undefined"
	if err := httpx.AbortReason(b.ctx); err != nil {
		if named, ok := err.(interface{ ErrorName() string }); ok {
			reason = named.ErrorName()
		} else {
			reason = err.Error()
		}
	}
	b.x.trace.Append(jsonx.NewArray("http.cancelled", reason))
	return nil
}
