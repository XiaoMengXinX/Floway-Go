package pipeline

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
)

// AssertionMode selects whether a host verifies the records and values that
// stages exchange against their declarations. The checks cover what the type
// system cannot; they cost time proportional to the values, so production hosts
// run without them.
type AssertionMode uint8

const (
	// AssertUnderTest enables assertions in test binaries.
	AssertUnderTest AssertionMode = iota
	AssertAlways
	AssertNever
)

func (m AssertionMode) enabled() bool {
	return m == AssertAlways || m == AssertUnderTest && testing.Testing()
}

// BackgroundErrorSource tells what kind of background work failed.
type BackgroundErrorSource string

const (
	// SourceCancelledCall is a call that failed after it was cancelled.
	SourceCancelledCall BackgroundErrorSource = "cancelled-call"
	// SourceResourceDispose is the draining or other cleanup of a stream.
	SourceResourceDispose BackgroundErrorSource = "resource-dispose"
	// SourceDetachedWorker is a worker started with [StageScope.Detach].
	SourceDetachedWorker BackgroundErrorSource = "detached-worker"
)

var backgroundErrorLabels = map[BackgroundErrorSource]string{
	SourceCancelledCall:   "cancelled pending call",
	SourceResourceDispose: "resource background cleanup",
	SourceDetachedWorker:  "detached worker",
}

// HostOptions configures [NewHost]. The zero value is usable.
type HostOptions struct {
	// WaitUntil is told about each piece of background work, so that the
	// platform keeps running until it is done. An error or a panic refuses the
	// work and is returned from the operation that caused it: a detached worker
	// does not start then, but cleanup that is already under way goes on. If nil,
	// only DrainBackground waits for background work.
	WaitUntil func(*Task) error
	// WaitUntilContext takes precedence over WaitUntil and receives the
	// context of the operation registering the task.
	WaitUntilContext func(context.Context, *Task) error
	// OnBackgroundError receives failures of background work. An error it
	// returns becomes the outcome of the Task. The default logs the failure.
	OnBackgroundError func(err error, source BackgroundErrorSource) error
	// OnLog receives log entries after redaction; DefaultLogSink if nil.
	OnLog LogSink
	// OnLogContext takes precedence over OnLog for hosts with synchronous
	// callbacks that must reenter the caller's execution context.
	OnLogContext func(context.Context, LogEntry)
	Assertions   AssertionMode
}

// Task is a piece of background work.
type Task struct {
	done chan struct{}
	err  error
}

// Done is closed when the work and the handling of its failure have ended.
func (t *Task) Done() <-chan struct{} { return t.done }

// Err waits for the task and returns what OnBackgroundError returned if the work
// failed, else nil.
func (t *Task) Err() error {
	<-t.done
	return t.err
}

// Host is the root scope, which the server creates for one HTTP exchange or one
// WebSocket connection. Its Context is the external context. Everything started
// on it must be ended: cancel each run, discard its streams, then Close.
type Host struct{ Scope }

// NewHost returns a host whose calls are aborted when ctx ends, with the same
// cause.
func NewHost(ctx context.Context, options HostOptions) *Host {
	waitUntil := options.WaitUntilContext
	if wait := options.WaitUntil; waitUntil == nil && wait != nil {
		waitUntil = func(_ context.Context, task *Task) error { return wait(task) }
	}
	sink := options.OnLog
	if log := options.OnLogContext; log != nil {
		sink = func(e LogEntry) { log(context.Background(), e) }
	} else if sink == nil {
		sink = DefaultLogSink
	}
	h := &hostState{
		external:          ctx,
		assertions:        options.Assertions.enabled(),
		waitUntil:         waitUntil,
		onBackgroundError: options.OnBackgroundError,
		onLogContext:      options.OnLogContext,
		sink:              RedactLogSink(sink),
		watcherDone:       make(chan struct{}),
	}
	h.idle.L = &h.mu
	if h.onBackgroundError == nil {
		h.onBackgroundError = h.logBackgroundError
	}
	h.root = h.newCancelNode(nil)
	h.stopWatcher = context.AfterFunc(ctx, func() {
		defer close(h.watcherDone)
		h.forwardAbort()
	})
	return &Host{Scope{&scopeState{host: h, signal: ctx, node: h.root}}}
}

// Close ends the scope, cancels remaining calls, discards resources and stops
// forwarding external aborts. It reports outstanding custody or calls. A refusal
// by WaitUntil interrupts cleanup immediately and is returned instead. Closing
// again does nothing.
func (h *Host) Close() error {
	return h.CloseContext(context.Background())
}

// CloseContext passes ctx to synchronous cleanup and task registration.
func (h *Host) CloseContext(ctx context.Context) error {
	host := h.state.host
	host.mu.Lock()
	if h.state.closed {
		host.mu.Unlock()
		return nil
	}
	h.state.closed = true
	var leak error
	if n := len(h.state.calls); n > 0 {
		leak = fmt.Errorf("Host closed with %d uncancelled run(s)", n)
	} else if h.state.hasUnfulfilledResource() {
		leak = errors.New("Host closed with unfulfilled resource custody")
	}
	host.pending++
	host.mu.Unlock()
	defer host.addPending(-1)
	if err := h.state.cleanup(ctx); err != nil {
		return err
	}
	host.stopForwarding()
	return leak
}

// DrainBackground waits for accepted background work and registrations in
// progress, including those that start while it waits. Cleanup refused by
// WaitUntil continues independently. It may be called before and after Close.
func (h *Host) DrainBackground() {
	host := h.state.host
	host.mu.Lock()
	defer host.mu.Unlock()
	for host.pending > 0 {
		host.idle.Wait()
	}
}

// hostState is shared by all scopes below one host.
type hostState struct {
	// mu guards the custody of every scope, call and resource below the host. No
	// foreign code runs while it is held.
	mu      sync.Mutex
	idle    sync.Cond // signals pending == 0
	pending int       // registrations in progress and accepted tasks

	external    context.Context
	stopWatcher func() bool
	watcherDone chan struct{} // closed when the watcher has run

	// tree guards all cancel nodes. It may be locked while mu is held.
	tree     sync.Mutex
	root     *cancelNode
	detached bool // external has no effect any more

	assertions        bool
	waitUntil         func(context.Context, *Task) error
	onBackgroundError func(error, BackgroundErrorSource) error
	onLogContext      func(context.Context, LogEntry)
	sink              LogSink
}

func (h *hostState) logBackgroundError(err error, source BackgroundErrorSource) error {
	h.sink(LogEntry{
		Level:   LevelError,
		Stage:   "pipeline:host",
		Message: "Background " + backgroundErrorLabels[source] + " failed",
		Error:   err,
	})
	return nil
}

// forwardAbort passes the end of the external context on to all calls. The
// watcher started by NewHost does so a moment later on another goroutine;
// whoever looks at a node calls it first, so that no stage sees a state older
// than the external context.
func (h *hostState) forwardAbort() {
	if h.external.Err() == nil {
		return
	}
	reason := context.Cause(h.external)
	h.tree.Lock()
	defer h.tree.Unlock()
	if !h.detached {
		h.root.abort(reason)
	}
}

// stopForwarding makes sure that aborts of the external context no longer reach
// any call.
func (h *hostState) stopForwarding() {
	h.forwardAbort() // one that has happened but was not noticed yet
	h.tree.Lock()
	h.detached = true
	h.tree.Unlock()
	if !h.stopWatcher() {
		<-h.watcherDone
	}
}

type refusal bool

const (
	stopIfRefused  refusal = false
	startIfRefused refusal = true
)

// submit offers a task before starting the worker. Refused cleanup still runs
// and settles the task, but no longer counts towards DrainBackground.
func (h *hostState) submit(ctx context.Context, source BackgroundErrorSource, onRefusal refusal, work func() error) error {
	finish, refused := h.register(ctx, source, onRefusal)
	if finish != nil {
		go guard(work, finish)
	}
	return refused
}

// register returns the completion callback for a task, including cleanup
// that must run even if the platform refused it.
func (h *hostState) register(ctx context.Context, source BackgroundErrorSource, onRefusal refusal) (func(error), error) {
	task := &Task{done: make(chan struct{})}
	h.addPending(1)
	refused := h.offer(ctx, task)
	if refused != nil {
		h.addPending(-1)
		if onRefusal == stopIfRefused {
			close(task.done)
			return nil, refused
		}
	}
	settle := func(err error) {
		task.err = err
		close(task.done)
		if refused == nil {
			h.addPending(-1)
		}
	}
	return func(err error) {
		if err == nil {
			settle(nil)
			return
		}
		guard(func() error { return h.onBackgroundError(err, source) }, settle)
	}, refused
}

// offer calls WaitUntil. A panic refuses the task like an error.
func (h *hostState) offer(ctx context.Context, task *Task) (refused error) {
	if h.waitUntil == nil {
		return nil
	}
	defer func() {
		if value := recover(); value != nil {
			refused = newPanicError(value)
		}
	}()
	return h.waitUntil(ctx, task)
}

func (h *hostState) addPending(n int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pending += n
	if h.pending == 0 {
		h.idle.Broadcast()
	}
}
