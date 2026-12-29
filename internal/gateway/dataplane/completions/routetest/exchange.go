package routetest

import (
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func failure(o *j.Object) error {
	err := errors.New(text(o, "message"))
	if text(o, "type") == "transport" {
		return httpx.NewTransportError(err)
	}
	return err
}

func (r *run) fetcher(*shared.UpstreamSnapshot) httpx.Fetcher {
	return func(ctx context.Context, url string, _ httpx.FetchInit) (*httpx.Response, error) {
		i := r.next
		r.next++
		exchanges := list(r.raw, "exchanges")
		if i >= exchanges.Len() {
			return nil, errors.New("unexpected request to " + url)
		}
		r.event("request", i)
		x := exchanges.At(i).(*j.Object)
		time.Sleep(time.Duration(number(x, "sleep")) * time.Millisecond)
		if x.Field("abort") == true {
			r.abort()
			<-ctx.Done()
			return nil, httpx.AbortReason(ctx)
		}
		if e := obj(x, "error"); e != nil {
			return nil, failure(e)
		}
		var lines []httpx.HeaderLine
		for _, h := range coretest.Headers(list(x, "headers")) {
			lines = append(lines, httpx.HeaderLine{Name: h.Name, Value: h.Reveal()})
		}
		res := &httpx.Response{URL: url, Status: number(x, "status"), Headers: httpx.NewHeaders(lines)}
		if body := list(x, "body"); body != nil {
			res.Body = &exchangeBody{run: r, index: i, parts: body.Items(), closed: make(chan struct{})}
		}
		return res, nil
	}
}

type exchangeBody struct {
	*run
	index   int
	parts   []any
	pending []byte
	closed  chan struct{}
	once    sync.Once
	ended   atomic.Bool
}

func (b *exchangeBody) Close() error {
	b.once.Do(func() {
		if !b.ended.Load() {
			b.event("cancelBody", b.index)
		}
		close(b.closed)
	})
	return nil
}

func (b *exchangeBody) Read(p []byte) (int, error) {
	for len(b.pending) == 0 {
		if len(b.parts) == 0 {
			b.ended.Store(true)
			b.event("eof", b.index)
			return 0, io.EOF
		}
		v := b.parts[0]
		b.parts = b.parts[1:]
		switch part := v.(type) {
		case string:
			b.pending = []byte(part)
		case []byte:
			b.pending = part
		case *j.Object:
			if err := obj(part, "error"); err != nil {
				b.ended.Store(true)
				return 0, failure(err)
			}
			if part.Field("abort") == true {
				b.abort()
				<-b.closed
				return 0, io.EOF
			}
			select {
			case <-b.closed:
				return 0, io.EOF
			case <-time.After(time.Duration(number(part, "sleep")) * time.Millisecond):
			}
		}
	}
	n := copy(p, b.pending)
	b.pending = b.pending[n:]
	return n, nil
}
