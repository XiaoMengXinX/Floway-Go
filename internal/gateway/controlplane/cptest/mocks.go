package cptest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

type fileStore struct {
	mu    sync.Mutex
	items map[string][]byte
}

func (f *fileStore) Get(_ context.Context, key string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return bytes.Clone(f.items[key]), nil
}
func (f *fileStore) GetStream(ctx context.Context, key string) (io.ReadCloser, error) {
	data, err := f.Get(ctx, key)
	if data == nil || err != nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}
func (f *fileStore) Put(_ context.Context, key string, data []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.items[key] = bytes.Clone(data)
	return nil
}
func (f *fileStore) PutStream(ctx context.Context, key string, reader io.Reader) error {
	data, err := io.ReadAll(reader)
	if err != nil {
		return err
	}
	return f.Put(ctx, key, data)
}
func (f *fileStore) DeleteKeys(_ context.Context, keys []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, key := range keys {
		delete(f.items, key)
	}
	return nil
}
func (s *Scenario) ReadAsset(_ context.Context, path string) ([]byte, error) {
	s.Trace("readAsset", path)
	assets, _ := s.c.Raw.Object("assets")
	v, ok := assets.Get(path)
	if !ok {
		return nil, nil
	}
	switch value := s.c.Decode(v).(type) {
	case string:
		return []byte(value), nil
	case []byte:
		return value, nil
	case *j.Object:
		if msg, ok := value.String("error"); ok {
			return nil, errors.New(msg)
		}
	}
	return nil, fmt.Errorf("invalid asset %q", path)
}

type blockedSocket struct{ s *Scenario }

func (b blockedSocket) Connect(_ context.Context, host string, port int, _ bool) (platform.DialedSocket, error) {
	b.s.Trace("connect", host, port)
	return nil, errors.New("socket blocked in scenario")
}
func (blockedSocket) StartTLS(context.Context, httpx.DuplexStream, httpx.TLSOptions) (httpx.DuplexStream, error) {
	return nil, errors.New("socket blocked in scenario")
}

func (s *Scenario) fetch(ctx context.Context, url string, init httpx.FetchInit) (*httpx.Response, error) {
	method := init.Method
	if method == "" {
		method = "GET"
	}
	headers := j.NewArray()
	for _, line := range httpx.NewHeaders(init.Headers).Lines() {
		headers.Append(j.NewArray(line.Name, line.Value))
	}
	req := j.NewObject(j.M("url", url), j.M("method", method), j.M("headers", headers))
	stream := init.Stream
	if init.Body != nil {
		var err error
		stream, err = init.Body.Open(ctx)
		if err != nil {
			return nil, err
		}
	}
	if stream != nil {
		defer stream.Close()
		body, err := io.ReadAll(stream)
		if err != nil {
			return nil, err
		}
		req.Set("body", string(body))
	}
	s.Trace("http", req)
	s.mu.Lock()
	if len(s.exchanges) == 0 {
		s.mu.Unlock()
		return nil, fmt.Errorf("unexpected HTTP request to %s", url)
	}
	exchange := s.exchanges[0].(*j.Object)
	s.exchanges = s.exchanges[1:]
	s.mu.Unlock()
	if want, ok := exchange.String("url"); ok && want != url {
		s.c.Errorf("fetch URL: got %s, want %s", url, want)
	}
	if err := s.exec(ctx, exchange); err != nil {
		return nil, err
	}
	if message, ok := exchange.String("error"); ok {
		return nil, errors.New(message)
	}
	resp := &httpx.Response{Status: 200, Headers: &httpx.Headers{}, URL: url}
	if n, ok := exchange.Number("status"); ok {
		resp.Status = int(n.Float64())
	}
	lines, _ := exchange.Array("headers")
	for _, line := range lines.All() {
		pair := line.(*j.Array)
		resp.Headers.Append(pair.At(0).(string), pair.At(1).(string))
	}
	if resp.Status != 204 && resp.Status != 205 && resp.Status != 304 {
		var data []byte
		if body, ok := exchange.Get("body"); ok {
			data = s.body(body, false)
		}
		resp.Body = io.NopCloser(bytes.NewReader(data))
	}
	return resp, nil
}
