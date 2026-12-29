package server

import (
	"context"
	"iter"
	"slices"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

type EventTargetChannelBroker[T any] struct {
	mu       sync.Mutex
	channels map[string]*channelTarget[T]
	codec    platform.ChannelCodec[T]
}

type channelTarget[T any] struct{ listeners []*subscription[T] }
type subscription[T any] struct {
	ctx       context.Context
	stop      func() bool
	target    *channelTarget[T]
	ready     *sync.Cond
	queue     []T
	failure   error
	terminal  error
	waiting   int
	iterating bool
}

func NewEventTargetChannelBroker[T any](codec platform.ChannelCodec[T]) *EventTargetChannelBroker[T] {
	return &EventTargetChannelBroker[T]{channels: make(map[string]*channelTarget[T]), codec: codec}
}

func (b *EventTargetChannelBroker[T]) targetFor(id string) *channelTarget[T] {
	t := b.channels[id]
	if t == nil {
		t = &channelTarget[T]{}
		b.channels[id] = t
	}
	return t
}

func (b *EventTargetChannelBroker[T]) Publish(ctx context.Context, id string, value T) error {
	b.mu.Lock()
	t := b.targetFor(id)
	b.mu.Unlock()
	frame, err := b.codec.Encode(value)
	if err != nil {
		return err
	}
	b.mu.Lock()
	listeners := slices.Clone(t.listeners)
	b.mu.Unlock()
	for _, s := range listeners {
		b.mu.Lock()
		if s.target == nil {
			b.mu.Unlock()
			continue
		}
		if s.ctx.Err() != nil {
			s.finish(nil)
			b.mu.Unlock()
			continue
		}
		b.mu.Unlock()
		v, e := b.codec.Decode(frame)
		b.mu.Lock()
		if s.target == nil {
			b.mu.Unlock()
			continue
		}
		if e != nil {
			s.finish(e)
			b.mu.Unlock()
			continue
		}
		s.queue = append(s.queue, v)
		s.ready.Signal()
		b.mu.Unlock()
	}
	return nil
}

func (b *EventTargetChannelBroker[T]) CloseChannel(ctx context.Context, id, reason string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if t := b.channels[id]; t != nil {
		for len(t.listeners) > 0 {
			t.listeners[0].finish(nil)
		}
		delete(b.channels, id)
	}
	return nil
}

func (s *subscription[T]) finish(err error) {
	if s.target == nil {
		return
	}
	s.stop()
	listeners := s.target.listeners
	i := slices.Index(listeners, s)
	s.target.listeners = slices.Delete(listeners, i, i+1)
	s.target = nil
	s.failure = err
	if err != nil {
		s.terminal = err
	}
	s.ready.Broadcast()
}

func (b *EventTargetChannelBroker[T]) subscribe(ctx context.Context, id string) *subscription[T] {
	b.mu.Lock()
	defer b.mu.Unlock()
	t := b.targetFor(id)
	s := &subscription[T]{ctx: ctx, target: t, ready: sync.NewCond(&b.mu)}
	t.listeners = append(t.listeners, s)
	s.stop = context.AfterFunc(ctx, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		s.finish(nil)
	})
	return s
}

func (b *EventTargetChannelBroker[T]) Subscribe(ctx context.Context, id string) iter.Seq2[T, error] {
	if ctx.Err() != nil {
		return func(func(T, error) bool) {}
	}
	return b.subscribe(ctx, id).iterate
}

func (s *subscription[T]) next() (v T, err error, ok bool) {
	s.ready.L.Lock()
	defer s.ready.L.Unlock()
	waited := false
	for len(s.queue) == 0 && s.target != nil {
		waited = true
		s.waiting++
		s.ready.Wait()
		s.waiting--
	}
	if len(s.queue) > 0 {
		v = s.queue[0]
		clear(s.queue[:1])
		s.queue = s.queue[1:]
		return v, nil, true
	}
	err = s.failure
	if waited && s.waiting == 0 {
		s.failure = nil
	}
	return v, err, false
}

func (s *subscription[T]) terminalError() error {
	s.ready.L.Lock()
	defer s.ready.L.Unlock()
	return s.terminal
}

func (s *subscription[T]) iterate(yield func(T, error) bool) {
	s.ready.L.Lock()
	if s.iterating {
		s.ready.L.Unlock()
		var zero T
		yield(zero, &httpx.SystemError{Name: "TypeError", Code: "ERR_INVALID_STATE", Message: "Invalid state: ReadableStream is locked"})
		return
	}
	s.iterating = true
	s.ready.L.Unlock()
	defer func() {
		s.ready.L.Lock()
		defer s.ready.L.Unlock()
		s.finish(nil)
		s.queue = nil
		s.iterating = false
	}()
	for {
		v, err, ok := s.next()
		if !ok {
			if err == nil {
				err = s.terminalError()
			}
			if err != nil {
				yield(v, err)
			}
			return
		}
		if !yield(v, nil) {
			return
		}
	}
}
