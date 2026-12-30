package pipeline

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"reflect"
	"runtime"
	"slices"
	"sync"
)

// Stream is a lazy sequence of [Result] items with a single consumer. An item
// that failed stands for a broken transport, malformed data or an abort and is
// the last one. The zero Stream is not valid.
type Stream[T any] struct{ r *resource }

func (s Stream[T]) handle() *resource { return s.r }

// IsStream reports whether v is a Stream of any type.
func IsStream(v any) bool {
	r := resourceOf(v)
	return r != nil && r.stream != nil
}

// AsStream returns v as a stream of T if it is a stream at all. The item type is
// checked when items are read, which allows a stream produced by a plugin to be
// consumed under the type that its protocol defines. An item of another type
// fails the stream.
func AsStream[T any](v any) (Stream[T], bool) {
	if !IsStream(v) {
		return Stream[T]{}, false
	}
	return Stream[T]{resourceOf(v)}, true
}

// StreamOptions configures [NewStream].
type StreamOptions struct {
	// StartDisposeUnopened runs synchronously with the producer scope, returning
	// any asynchronous continuation to be awaited before releasing moved custody.
	StartDisposeUnopened func(context.Context, Holder) (func() error, error)
	// OnDisposeUnopenedScope runs in the background with the producer’s custody before cleanup.
	OnDisposeUnopenedScope func(*Scope) error
	// MoveResources and MoveCalls pass from the creating scope to the scope of
	// the producer. A call that has completed brings the streams of its response.
	MoveResources []Resource
	MoveCalls     []*Call
	// OnDisposeUnopened is called instead of the producer if the stream is
	// discarded before it was read, to release what the producer would have
	// used. It may return work to be done in the background, whose error is
	// reported there.
	OnDisposeUnopened func() (background func() error)
}

type CreateStreamOptions = StreamOptions

// Producer generates the items of a stream. It starts with the first read and is
// suspended inside yield until the next one. The end of the producer is the end
// of the stream, and an error it returns fails the read. By then its scope must
// not hold any calls or unread streams.
//
// yield must be called on the goroutine of the producer. If the producer breaks
// the protocol, for instance by yielding again after a failed item, that yield
// does not return. The stream closes its producer scope before Go runs the
// producer's deferred functions.
type Producer[T, S any] func(ctx context.Context, scope S, yield Yield[T]) error

// Yield delivers one item.
type Yield[T any] func(Result[T])

func (y Yield[T]) Ok(value T) { y(Ok(value)) }

// Err delivers a failure, after which the producer must end.
func (y Yield[T]) Err(err error) { y(Err[T](err)) }

// ProducerScope is implemented by scopes that can create streams. The producer
// gets a scope of the same type; for the host, pass the address of its Scope.
type ProducerScope[S any] interface {
	Holder
	child(*scopeState) S
}

func streamHolder(scope Holder) *scopeState {
	if scope == nil || nilPointer(scope) {
		return nil
	}
	return scope.holder()
}

// NewStream creates a stream owned by scope.
func NewStream[T any, S ProducerScope[S]](scope S, options StreamOptions, produce Producer[T, S]) (Stream[T], error) {
	r := new(resource)
	stream := &streamState{r: r, onDisposeUnopened: options.OnDisposeUnopened}
	start, hook := options.StartDisposeUnopened, options.OnDisposeUnopenedScope
	if start != nil || hook != nil {
		calls, resources := slices.Clone(options.MoveCalls), slices.Clone(options.MoveResources)
		stream.disposeWithScope = func(ctx context.Context) (func() error, error) {
			var wait func() error
			if start != nil {
				var err error
				wait, err = start(ctx, scope.child(r.child))
				if err != nil {
					return nil, err
				}
				if wait == nil {
					return nil, r.child.cleanupRemainingMovedCustody(ctx, calls, resources)
				}
			} else {
				wait = func() error { return hook(&Scope{r.child}) }
			}
			return func() error {
				if err := wait(); err != nil {
					return err
				}
				return r.child.cleanupRemainingMovedCustody(context.Background(), calls, resources)
			}, nil
		}
	}
	stream.demand.L = &stream.mu
	stream.produce = func() error {
		if produce == nil {
			return &TypeError{"factory is not a function"}
		}
		return produce(r.child.signal, scope.child(r.child), func(item Result[T]) {
			stream.deliver(item.untyped())
		})
	}
	r.stream = stream
	r.hooks = resourceHooks{
		open: func() (any, error) { return stream, nil },
	}
	if err := r.create(streamHolder(scope), options.MoveResources, options.MoveCalls, nil); err != nil {
		return Stream[T]{}, err
	}
	return Stream[T]{r}, nil
}

// Open gives scope, which must own the stream, a reader. An opened stream can
// not be handed to another scope.
func (s Stream[T]) Open(scope Holder) (*Reader[T], error) {
	opened, err := openResource(scope.holder(), s.r)
	if err != nil {
		return nil, err
	}
	return &Reader[T]{opened.(*streamState)}, nil
}

// Reader reads an opened stream. Its methods may be called from any goroutine.
type Reader[T any] struct{ stream *streamState }

// Next reads one item. ok is false at the end of the stream. An error means that
// the producer failed unexpectedly or that the reader was discarded.
func (r *Reader[T]) Next() (item Result[T], ok bool, err error) { return r.Start().Wait() }

// Start requests one item without waiting for it. Requests are served in order.
func (r *Reader[T]) Start() *PendingRead[T] {
	p := &PendingRead[T]{read: &readRequest{check: checkItem[T], done: make(chan struct{})}}
	r.stream.request(p.read)
	return p
}

func checkItem[T any](value any) error {
	if _, ok := cast[T](value); !ok {
		return fmt.Errorf("stream item is %T, want %s", value, reflect.TypeFor[T]())
	}
	return nil
}

// All iterates over the remaining items. An error is yielded once, last. Leaving
// the loop early affects the stream in no way: reading can go on, and the stream
// still has to be discarded.
func (r *Reader[T]) All() iter.Seq2[Result[T], error] {
	return r.AllContext(context.Background())
}

// AllContext stops waiting on cancellation and yields ctx.Err(). The pending
// read may still consume an item. The caller retains responsibility for Discard.
func (r *Reader[T]) AllContext(ctx context.Context) iter.Seq2[Result[T], error] {
	return func(yield func(Result[T], error) bool) {
		// Only this iterator waits on its reads, so it can reuse one notification
		// channel. Public Start calls keep their own close-once channel.
		p := PendingRead[T]{read: &readRequest{check: checkItem[T], done: make(chan struct{}, 1), reusable: true}}
		done := ctx.Done()
		for {
			r.stream.request(p.read)
			if done == nil {
				<-p.read.done
			} else {
				select {
				case <-done:
				case <-p.read.done:
				}
				if err := ctx.Err(); err != nil {
					yield(Result[T]{}, err)
					return
				}
			}
			item, ok, err := p.result()
			p.read.item = Result[any]{}
			if err != nil {
				yield(item, err)
				return
			}
			if !ok || !yield(item, nil) {
				return
			}
		}
	}
}

// Discard ends reading. It does nothing if the stream has already ended, and so
// can be deferred. Reads in progress are still served, and the producer then
// continues in the background to its end; cancel the call behind the stream
// first to keep that short.
func (r *Reader[T]) Discard() error { return r.stream.r.discard() }

// DiscardContext is Discard with a context for synchronous disposal hooks.
func (r *Reader[T]) DiscardContext(ctx context.Context) error {
	return r.stream.r.discardFrom(ctx, nil)
}

// PendingRead is a requested item. It can be waited for repeatedly or abandoned.
type PendingRead[T any] struct{ read *readRequest }

// Done is closed when Wait will not block, for use in a select.
func (p *PendingRead[T]) Done() <-chan struct{} { return p.read.done }

// Wait returns what [Reader.Next] would.
func (p *PendingRead[T]) Wait() (item Result[T], ok bool, err error) {
	<-p.read.done
	return p.result()
}

func (p *PendingRead[T]) result() (item Result[T], ok bool, err error) {
	if p.read.err != nil || !p.read.ok {
		return Result[T]{}, false, p.read.err
	}
	result := p.read.item
	item.Err, item.carried = result.Err, result.carried
	if item.OK() {
		item.Value, _ = cast[T](result.Value) // passed checkItem
	}
	return item, true, nil
}

type readRequest struct {
	// check rejects values that the reader cannot represent.
	check func(value any) error

	done     chan struct{}
	item     Result[any]
	ok       bool
	reusable bool
	err      error
}

func (r *readRequest) complete(item Result[any], ok bool, err error) {
	r.item, r.ok, r.err = item, ok, err
	if r.reusable {
		r.done <- struct{}{}
	} else {
		close(r.done)
	}
}

// streamState connects the producer goroutine with the readers. The goroutine
// starts with the first request and runs only while there is a request to serve
// or the stream is being drained.
type streamState struct {
	r                 *resource
	produce           func() error
	onDisposeUnopened func() func() error
	disposeWithScope  func(context.Context) (func() error, error)

	mu           sync.Mutex
	demand       sync.Cond // signals a new request or disposal
	current      *readRequest
	queued       []*readRequest
	started      bool
	disposed     bool
	producerDone bool  // no more work to drain, even while cleanup is in progress
	ended        bool  // final outcome available
	failure      error // original cause for subsequent reads

	finished    chan struct{} // allocated only for a background drain
	undelivered error         // a failure that no reader received; valid once finished

	yieldedErr bool // used by the producer only
}

func (s *streamState) request(read *readRequest) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.disposed:
		read.complete(Result[any]{}, false, errors.New("Cannot read from StreamReader: custody has ended"))
	case s.ended && s.failure != nil:
		read.complete(Result[any]{}, false, &streamPanickedError{s.failure})
	case s.ended:
		read.complete(Result[any]{}, false, nil)
	case s.current != nil:
		s.queued = append(s.queued, read)
	default:
		s.current = read
		if !s.started {
			s.started = true
			go guard(s.produce, s.end)
		} else {
			s.demand.Signal()
		}
	}
}

// deliver serves the oldest request with item and suspends the producer until it
// is needed again.
func (s *streamState) deliver(item Result[any]) {
	if s.yieldedErr {
		s.stop(errors.New("Stream yielded a value after terminal Err"))
	}
	// The first request starts the producer. Only the producer replaces a
	// non-nil current request, and nil outside Wait means permanent drain.
	read := s.current
	if read != nil && item.Err == nil {
		if err := read.check(item.Value); err != nil {
			s.stop(err)
		}
	}
	if item.Err != nil {
		s.yieldedErr = true
		s.r.settle()
	}
	if read != nil && s.r.child.host.assertions && len(findResources(item).found) > 0 {
		s.stop(errors.New("Undeclared resource discovered inside value"))
	}
	if read == nil {
		return
	}
	if item.carried == nil {
		item.carried = new(resultState)
	}
	s.mu.Lock()
	read.complete(item, true, nil)
	if len(s.queued) > 0 {
		s.current = s.queued[0]
		s.queued[0] = nil
		if len(s.queued) == 1 {
			s.queued = s.queued[:0]
		} else {
			s.queued = s.queued[1:]
		}
	} else {
		s.current = nil
		for s.current == nil && !s.disposed {
			s.demand.Wait()
		}
	}
	s.mu.Unlock()
}

// Settle custody before unwinding. A deferred reader.Discard must not
// consume a WaitUntil refusal that belongs to the failing read.
func (s *streamState) stop(err error) {
	s.settleProducer(err)
	runtime.Goexit()
}

func (s *streamState) settleProducer(err error) {
	s.mu.Lock()
	s.producerDone = true
	s.mu.Unlock()
	if err == nil {
		err = s.r.finish()
	}
	s.failure = err
	if err != nil {
		if refused := s.r.fail(); refused != nil {
			err = refused
		}
	}
	s.undelivered = err
}

// end publishes the outcome once the producer's deferred functions have run.
func (s *streamState) end(err error) {
	if !s.producerDone {
		s.settleProducer(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ended = true
	if s.current != nil {
		s.current.complete(Result[any]{}, false, s.undelivered)
		s.current = nil
		s.undelivered = nil
	}
	for _, read := range s.queued {
		var nextErr error
		if s.failure != nil {
			nextErr = &streamPanickedError{s.failure}
		}
		read.complete(Result[any]{}, false, nextErr)
	}
	s.queued = nil
	if s.finished != nil {
		close(s.finished)
	}
}

func (s *streamState) dispose(ctx context.Context) (background func() error, err error) {
	s.mu.Lock()
	s.disposed = true
	if s.producerDone {
		s.mu.Unlock()
		return nil, nil
	}
	if s.started {
		s.finished = make(chan struct{})
		if s.current == nil {
			s.demand.Signal()
		}
		s.mu.Unlock()
		return func() error {
			<-s.finished
			return s.undelivered
		}, nil
	}
	s.mu.Unlock()
	if s.disposeWithScope != nil {
		return s.disposeWithScope(ctx)
	}
	if err := s.r.child.discardCustody(ctx); err != nil {
		return nil, err
	}
	if s.onDisposeUnopened == nil {
		return nil, nil
	}
	return s.onDisposeUnopened(), nil
}

// streamPanickedError is returned by reads after the one that got the failure.
type streamPanickedError struct{ cause error }

func (e *streamPanickedError) Error() string { return "Stream has already panicked" }
func (e *streamPanickedError) Unwrap() error { return e.cause }

// StreamPanicCause identifies a read after a producer panic and its original cause.
func StreamPanicCause(err error) (error, bool) {
	if e, ok := err.(*streamPanickedError); ok {
		return e.cause, true
	}
	return nil, false
}

// Emitter receives the output of the function given to [TransformStream]. Items
// become readable when the function returns. Every method panics with an error
// if the output has ended before, which stops the function right there. Unless
// it recovers, the stream fails with that error.
type Emitter[T any] struct {
	items []Result[T]
	ended bool
}

// Emit adds an item to the output.
func (e *Emitter[T]) Emit(value T) {
	e.requireActive("emit")
	e.items = append(e.items, Ok(value))
}

// Fail ends the output with a failed item.
func (e *Emitter[T]) Fail(err error) {
	e.requireActive("fail")
	e.items = append(e.items, Err[T](err))
	e.ended = true
}

// End ends the output.
func (e *Emitter[T]) End() {
	e.requireActive("end")
	e.ended = true
}

func (e *Emitter[T]) requireActive(op string) {
	if e.ended {
		panic(fmt.Errorf("Cannot %s after stream transform has ended", op))
	}
}

// TransformCallStream transforms the response stream of a fulfilled call.
// If transform returns an error or panics, abort the call's I/O before
// TransformStream discards the reader. The caller retains custody of the call.
func TransformCallStream[T, U any](scope Holder, call *Call, source Stream[T], transform func(T, *Emitter[U]) error) (Stream[U], error) {
	node := call.node
	return TransformStream(scope, source, func(value T, out *Emitter[U]) error {
		completed := false
		defer func() {
			if !completed {
				node.cancel()
			}
		}()
		err := transform(value, out)
		completed = err == nil
		return err
	})
}

// TransformStream returns a stream that calls transform with every value of
// source, which moves into it. transform may emit any number of items. A failed
// item of source is passed on and ends the output. An error or a panic of
// transform fails the stream, and the items emitted by that call are lost. Once
// the output has ended, the rest of source is drained; if WaitUntil refuses
// that, the read after the last item fails.
func TransformStream[T, U any](scope Holder, source Stream[T], transform func(value T, out *Emitter[U]) error) (Stream[U], error) {
	options := StreamOptions{MoveResources: []Resource{source}}
	return NewStream(&Scope{streamHolder(scope)}, options, func(_ context.Context, scope *Scope, yield Yield[U]) (err error) {
		reader, err := source.Open(scope)
		if err != nil {
			return err
		}
		defer func() {
			if refused := reader.Discard(); refused != nil {
				// Discard runs last and supersedes even a panic in transform.
				recover()
				err = refused
			}
		}()
		var out Emitter[U]
		for item, err := range reader.All() {
			if err != nil {
				return err
			}
			if item.Err != nil {
				yield(Result[U]{Err: item.Err, carried: item.carried})
				return nil
			}
			if transform == nil {
				return &TypeError{"transform is not a function"}
			}
			if err := transform(item.Value, &out); err != nil {
				return err
			}
			for i := 0; i < len(out.items); i++ {
				emitted := out.items[i]
				if emitted.OK() && sameValue(emitted.Value, item.Value) {
					emitted.carried = item.carried
				}
				yield(emitted)
			}
			clear(out.items)
			out.items = out.items[:0]
			if out.ended {
				return nil
			}
		}
		return nil
	})
}
