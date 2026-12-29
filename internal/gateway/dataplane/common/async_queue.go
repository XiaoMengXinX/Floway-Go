package common

import "sync"

type MessageStep[T any] struct {
	Value T
	Done  bool
	Err   error
}

// AsyncMessageQueue supports one pending consumer.
type AsyncMessageQueue[T any] struct {
	mu       sync.Mutex
	buffered []T
	closed   bool
	failure  error
	waiter   chan MessageStep[T]
}

func NewAsyncMessageQueue[T any]() *AsyncMessageQueue[T] { return &AsyncMessageQueue[T]{} }

func (q *AsyncMessageQueue[T]) Push(value T) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return false
	}
	if q.waiter != nil {
		q.waiter <- MessageStep[T]{Value: value}
		q.waiter = nil
	} else {
		q.buffered = append(q.buffered, value)
	}
	return true
}

func (q *AsyncMessageQueue[T]) Close()         { q.finish(false, nil) }
func (q *AsyncMessageQueue[T]) Abort()         { q.finish(true, nil) }
func (q *AsyncMessageQueue[T]) Fail(err error) { q.finish(true, err) }

func (q *AsyncMessageQueue[T]) finish(drop bool, err error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.closed = true
	if drop {
		q.buffered = nil
	}
	if q.failure == nil {
		q.failure = err
	}
	if q.waiter != nil {
		q.waiter <- MessageStep[T]{Done: err == nil, Err: err}
		q.waiter = nil
	}
}

func (q *AsyncMessageQueue[T]) Shift() <-chan MessageStep[T] {
	q.mu.Lock()
	defer q.mu.Unlock()
	result := make(chan MessageStep[T], 1)
	switch {
	case len(q.buffered) > 0:
		result <- MessageStep[T]{Value: q.buffered[0]}
		clear(q.buffered[:1])
		q.buffered = q.buffered[1:]
	case q.closed:
		result <- MessageStep[T]{Done: q.failure == nil, Err: q.failure}
	default:
		q.waiter = result
	}
	return result
}
