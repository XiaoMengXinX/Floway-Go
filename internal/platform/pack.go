package platform

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type byteRange struct{ offset, length int64 }

// PackFileStore combines request-local virtual files into one streaming upload.
type PackFileStore struct {
	base     FileStore
	prefix   string
	allocate func(context.Context) (string, error)

	mu          sync.Mutex
	phase       string
	busy        bool
	key         string
	writer      *jsonx.BlobWriter
	size, total int64
	index       map[string]byteRange
	parked      *packCursor
}

func NewPackFileStore(base FileStore, prefix string, allocate func(context.Context) (string, error)) (*PackFileStore, error) {
	if prefix == "" {
		return nil, errors.New("PackFileStore: virtualKeyPrefix must be non-empty")
	}
	return &PackFileStore{base: base, prefix: prefix, allocate: allocate, phase: "writing", index: make(map[string]byteRange)}, nil
}

func (s *PackFileStore) PackFileKey() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.key
}

func (s *PackFileStore) DeleteKeys(ctx context.Context, keys []string) error {
	var external []string
	s.mu.Lock()
	for _, k := range keys {
		if strings.HasPrefix(k, s.prefix) {
			delete(s.index, k)
		} else {
			external = append(external, k)
		}
	}
	s.mu.Unlock()
	if len(external) > 0 {
		return s.base.DeleteKeys(ctx, external)
	}
	return nil
}

func (s *PackFileStore) Put(ctx context.Context, key string, data []byte) error {
	if !strings.HasPrefix(key, s.prefix) {
		return s.base.Put(ctx, key, data)
	}
	return s.appendEntry(ctx, key, bytes.NewReader(data))
}

func (s *PackFileStore) PutStream(ctx context.Context, key string, content io.Reader) error {
	if !strings.HasPrefix(key, s.prefix) {
		return s.base.PutStream(ctx, key, content)
	}
	return s.appendEntry(ctx, key, content)
}

type chunkSource interface {
	Acquire() error
	Release()
	ReadChunk() (any, error)
	Cancel(error) error
}

func (s *PackFileStore) begin(key string) (*jsonx.BlobWriter, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.phase != "writing" {
		return nil, fmt.Errorf("PackFileStore: cannot write virtual key after %s (%s)", s.phase, key)
	}
	if s.busy {
		return nil, fmt.Errorf("PackFileStore: concurrent writes to pack are not supported (%s)", key)
	}
	if _, ok := s.index[key]; ok {
		return nil, fmt.Errorf("PackFileStore: duplicate virtual key (%s)", key)
	}
	s.busy = true
	return s.writer, nil
}

func (s *PackFileStore) appendEntry(ctx context.Context, key string, content io.Reader) (err error) {
	w, err := s.begin(key)
	if err != nil {
		return err
	}
	var count int64
	defer func() {
		s.mu.Lock()
		if err == nil {
			s.index[key] = byteRange{s.size, count}
		}
		s.size += count
		s.busy = false
		s.mu.Unlock()
	}()
	src, _ := content.(chunkSource)
	if src != nil {
		if err = src.Acquire(); err != nil {
			return err
		}
		defer src.Release()
	}
	defer func() {
		if err != nil {
			if src != nil {
				_ = src.Cancel(err)
			} else if c, ok := content.(io.Closer); ok {
				_ = c.Close()
			}
		}
	}()
	if w == nil {
		physical, e := s.allocate(ctx)
		if e != nil {
			return e
		}
		s.mu.Lock()
		s.key = physical
		if s.phase != "writing" {
			s.mu.Unlock()
			return io.ErrClosedPipe
		}
		// Each virtual upload cancels its context on completion. Only Commit
		// or Close ends the shared physical upload.
		w = jsonx.OpenBlobWriter(context.WithoutCancel(ctx), s.base, physical)
		s.writer = w
		s.mu.Unlock()
	}
	if src == nil {
		count, err = io.Copy(w, content)
		return err
	}
	for {
		chunk, e := src.ReadChunk()
		if e == io.EOF {
			return nil
		}
		if e != nil {
			return e
		}
		data, ok := chunk.([]byte)
		if !ok {
			return jsonx.TypeErrorf("PackFileStore: putStream yielded a non-Uint8Array chunk")
		}
		if len(data) == 0 {
			continue
		}
		n, e := w.Write(data)
		count += int64(n)
		if e != nil {
			return e
		}
	}
}

func (s *PackFileStore) Commit(ctx context.Context) (string, error) {
	s.mu.Lock()
	if s.phase != "writing" {
		defer s.mu.Unlock()
		return "", fmt.Errorf("PackFileStore: cannot commit in phase '%s'", s.phase)
	}
	w := s.writer
	s.writer = nil
	s.mu.Unlock()
	var err error
	if w != nil {
		err = w.Finish()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		s.phase = "closed"
		return "", err
	}
	s.total = s.size
	s.phase = "readable"
	return s.key, nil
}

func (s *PackFileStore) Close(reason error) {
	s.mu.Lock()
	s.phase = "closed"
	w, c := s.writer, s.parked
	s.writer, s.parked = nil, nil
	s.mu.Unlock()
	if w != nil {
		w.Abort(reason)
	}
	if c != nil {
		c.close(reason)
	}
}

func (s *PackFileStore) resolve(key string, requested *byteRange) (string, byteRange, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.phase == "writing" {
		return "", byteRange{}, fmt.Errorf("PackFileStore: cannot read virtual key before commit() (%s)", key)
	}
	if requested != nil {
		if err := ValidateByteRange(requested.offset, requested.length); err != nil {
			return "", byteRange{}, err
		}
	}
	entry, ok := s.index[key]
	if !ok || s.phase == "closed" || s.key == "" {
		return "", byteRange{}, nil
	}
	if requested != nil {
		skip := min(entry.length, requested.offset)
		entry.offset += skip
		entry.length = min(entry.length-skip, requested.length)
	}
	return s.key, entry, nil
}

func (s *PackFileStore) Get(ctx context.Context, key string) ([]byte, error) {
	if !strings.HasPrefix(key, s.prefix) {
		return s.base.Get(ctx, key)
	}
	return s.get(ctx, key, nil)
}

func (s *PackFileStore) GetRange(ctx context.Context, key string, offset, length int64) ([]byte, error) {
	if !strings.HasPrefix(key, s.prefix) {
		return GetRange(ctx, s.base, key, offset, length)
	}
	return s.get(ctx, key, &byteRange{offset, length})
}

func (s *PackFileStore) get(ctx context.Context, key string, requested *byteRange) ([]byte, error) {
	physical, r, err := s.resolve(key, requested)
	if err != nil || physical == "" {
		return nil, err
	}
	if r.length == 0 {
		return []byte{}, nil
	}
	return GetRange(ctx, s.base, physical, r.offset, r.length)
}

func (s *PackFileStore) GetStream(ctx context.Context, key string) (io.ReadCloser, error) {
	if !strings.HasPrefix(key, s.prefix) {
		return s.base.GetStream(ctx, key)
	}
	return s.stream(ctx, key, nil)
}

func (s *PackFileStore) GetStreamRange(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	if !strings.HasPrefix(key, s.prefix) {
		return GetStreamRange(ctx, s.base, key, offset, length)
	}
	return s.stream(ctx, key, &byteRange{offset, length})
}

func (s *PackFileStore) stream(ctx context.Context, key string, requested *byteRange) (io.ReadCloser, error) {
	physical, span, err := s.resolve(key, requested)
	if err != nil || physical == "" {
		return nil, err
	}
	if span.length == 0 {
		return io.NopCloser(bytes.NewReader(nil)), nil
	}
	r := &packReader{store: s, key: physical, span: span, ctx: ctx}
	r.mu.Lock()
	r.stop = context.AfterFunc(ctx, func() { r.cancel(context.Cause(ctx)) })
	r.mu.Unlock()
	return r, nil
}
