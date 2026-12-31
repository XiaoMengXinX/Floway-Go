package pipeline

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
)

// Holder is any scope: it can own streams and calls.
type Holder interface{ holder() *scopeState }

// Scope is what every scope can do. Its methods may be called from any
// goroutine until the scope ends, which for a stage is when it returns.
type Scope struct{ state *scopeState }

func (s *Scope) holder() *scopeState            { return s.state }
func (s *Scope) child(state *scopeState) *Scope { return &Scope{state} }

// Context returns the context of the call that the scope belongs to. It remains
// usable after the scope has ended.
func (s *Scope) Context() context.Context {
	if s.state.stage != nil {
		s.state.node.refresh(false)
	}
	return s.state.signal
}

// AssertionsEnabled reports whether the host checks resources nested in values.
func (s *Scope) AssertionsEnabled() bool { return s.state.host.assertions }

// HostContext returns the context passed to NewHost without observing the call's signal.
func (s *Scope) HostContext() context.Context { return s.state.host.external }

// HostAborted reports whether the caller canceled the host itself.
func (s *Scope) HostAborted() bool { return s.state.host.external.Err() != nil }

// Run starts compiled as an independent execution with its own services. The
// request must have exactly the declared keys. Unlike a call made with Next or
// To, a run must always be cancelled or moved, even when it has completed.
func (s *Scope) Run(compiled *Compiled, req Record, services any) *Call {
	return s.RunWithOptions(compiled, req, services, RunCallOptions{})
}

func (s *Scope) RunWithOptions(compiled *Compiled, req Record, services any, options RunCallOptions) *Call {
	opts := CallOptions{Signal: options.Signal, ParentAbortPending: options.ParentAbortPending}
	return s.state.launch(opts, &Call{kind: callRun}, "run", Record{}, func() (entry, error) {
		if compiled == nil || compiled.root == nil {
			return entry{}, errors.New("run() expects a CompiledPipeline created by compile")
		}
		if s.state.host.assertions {
			if err := assertExactSpec(req, compiled.root.request, fmt.Sprintf(`pipeline "%s" request`, compiled.root.name)); err != nil {
				return entry{}, err
			}
		}
		return resolveEntry(entry{compiled: compiled, pipeline: compiled.root, request: req, services: services}), nil
	})
}

// Cancel ends the scope's responsibility for call: its context is aborted with
// [ErrAborted] and the streams of its response are discarded. A call still
// running is awaited in the background. Values already read from the response
// remain valid.
func (s *Scope) Cancel(call *Call) error {
	return CancelContext(context.Background(), s, call)
}

// CancelContext passes the caller's context to synchronous disposal hooks.
func CancelContext(ctx context.Context, s Holder, call *Call) error {
	state := s.holder()
	state.host.mu.Lock()
	if err := state.assertOpen("cancel"); err != nil {
		state.host.mu.Unlock()
		return err
	}
	if call == nil || !slices.Contains(state.calls, call) {
		state.host.mu.Unlock()
		if call != nil && call.startErr != nil {
			return nil
		}
		return errors.New("Invalid or already-cancelled call passed to cancel")
	}
	rest := state.sever(call)
	state.host.pending++
	state.host.mu.Unlock()
	defer state.host.addPending(-1)
	return rest.finish(ctx)
}

// Discard gives up a stream that the scope owns, opened or not.
func (s *Scope) Discard(r Resource) error {
	return DiscardContext(context.Background(), s, r)
}

// DiscardContext passes the caller's context to synchronous disposal hooks.
func DiscardContext(ctx context.Context, s Holder, r Resource) error {
	state := s.holder()
	state.host.mu.Lock()
	if err := state.assertOpen("discard"); err != nil {
		state.host.mu.Unlock()
		return err
	}
	handle := resourceOf(r)
	if handle == nil {
		state.host.mu.Unlock()
		return errors.New("Invalid Resource passed to discard")
	}
	if !slices.Contains(state.resources, handle) {
		state.host.mu.Unlock()
		return errors.New("Cannot discard Resource: holder does not hold active custody")
	}
	return handle.discardLocked(ctx)
}

// StageScope is the scope of a stage and of the producers it creates. Producers
// keep its abilities after the stage has returned.
type StageScope struct{ Scope }

func newStageScope(state *scopeState) *StageScope         { return &StageScope{Scope{state}} }
func (s *StageScope) child(state *scopeState) *StageScope { return newStageScope(state) }

// HasSpace reports whether this stage or its enclosing root uses the vocabulary.
func (s *StageScope) HasSpace(space *Space) bool {
	return slices.Contains(s.state.stage.pipeline.spaces, space) || s.state.stage.compiled.HasSpace(space)
}

// HasSpace reports whether the root request uses the vocabulary.
func (c *Compiled) HasSpace(space *Space) bool {
	return slices.Contains(c.root.spaces, space)
}

// Services returns the effective services of this stage. See [ServicesOf].
func (s *StageScope) Services() any { return s.state.stage.services }

// AbortSinceStart returns the cause of an abort after launch. Checking for a
// queued abort must not keep an otherwise unused signal linked to its parent.
func (s *StageScope) AbortSinceStart() error {
	n := s.state.node
	if n.preAborted {
		return nil
	}
	n.forwardAbort()
	n.host.tree.Lock()
	defer n.host.tree.Unlock()
	if n.aborted() {
		return context.Cause(n.ctx)
	}
	return nil
}

// ServicesOf returns the services of scope as the interface that a stage needs.
// It panics if they do not implement it.
func ServicesOf[T any](scope interface{ Services() any }) T { return scope.Services().(T) }

// Log returns the logger that names the stage.
func (s *StageScope) Log() *Logger {
	state := s.state
	state.logOnce.Do(func() {
		state.log = NewLogger(state.stage.node.name, state.host.sink)
	})
	return state.log
}

// LogContext binds a synchronous log sink to the current caller.
func (s *StageScope) LogContext(ctx context.Context) *Logger {
	log := s.state.host.onLogContext
	if log == nil {
		return s.Log()
	}
	return NewLogger(s.state.stage.node.name, RedactLogSink(func(e LogEntry) { log(ctx, e) }))
}

// Worker is work that outlives the call it was started from.
type Worker func(ctx context.Context, services any, log *Logger) error

// Detach runs worker in the background, unaffected by cancellation and by the
// end of the scope. Its context carries values but never ends. The worker should
// capture only what it needs, and must not use the scope.
func (s *StageScope) Detach(worker Worker) error {
	return s.DetachWithOptions(DetachOptions{}, func(ctx context.Context, services any, log *Logger, _ *DetachedScope) error {
		if worker == nil {
			return &TypeError{"worker is not a function"}
		}
		return worker(ctx, services, log)
	})
}

// StepScope is the scope of a step.
type StepScope struct{ StageScope }

func newStepScope(state *scopeState) *StepScope         { return &StepScope{StageScope{Scope{state}}} }
func (s *StepScope) child(state *scopeState) *StepScope { return newStepScope(state) }

// Next starts the next stage of the pipeline with req. It may be called more
// than once, also concurrently.
func (s *StepScope) Next(req Record) *Call {
	return s.NextWithOptions(req, CallOptions{})
}

func (s *StepScope) NextWithOptions(req Record, options CallOptions) *Call {
	stage := s.state.stage
	step := stage.pipeline.steps[stage.index]
	return s.state.launch(options, &Call{kind: callStep}, "next", stage.request, func() (entry, error) {
		if s.state.host.assertions {
			context := fmt.Sprintf(`stage "%s" next()`, step.name)
			if err := assertHandoff(req, stage.request, step.request.provides, step.request.consumes, context); err != nil {
				return entry{}, err
			}
		}
		next := stage.entry
		next.index++
		next.request = req
		if err := next.overrideServices(stage.node, options); err != nil {
			return entry{}, err
		}
		return resolveEntry(next), nil
	})
}

// BranchScope is the scope of a branch.
type BranchScope struct{ StageScope }

func newBranchScope(state *scopeState) *BranchScope         { return &BranchScope{StageScope{Scope{state}}} }
func (s *BranchScope) child(state *scopeState) *BranchScope { return newBranchScope(state) }

// HasTarget reports whether a downstream pipeline is bound as key, as of the time
// the running pipeline was compiled. A branch with Edges has all of them.
func (s *BranchScope) HasTarget(key string) bool {
	stage := s.state.stage
	return stage.compiled.target(stage.pipeline, key) != nil
}

// TargetKeys lists enumerable target names in binding order.
func (s *BranchScope) TargetKeys() []string {
	stage := s.state.stage
	var keys []string
	for _, target := range stage.compiled.targets[stage.pipeline] {
		// A factory can supply a callable prototype without an own property.
		if target.key != "__proto__" {
			keys = append(keys, target.key)
		}
	}
	return keys
}

// To starts the downstream pipeline bound as key, which must exist. The pipeline
// sees only the keys of req that it declares.
func (s *BranchScope) To(key string, req Record) *Call {
	return s.ToWithOptions(key, req, CallOptions{})
}

func (s *BranchScope) ToWithOptions(key string, req Record, options CallOptions) *Call {
	stage := s.state.stage
	branch := stage.pipeline.tail.(*BoundBranch)
	declared := branch.edgeForTarget(key)
	return s.state.launch(options, &Call{kind: callBranch, edge: declared}, "to."+key, stage.request, func() (entry, error) {
		target := stage.compiled.target(stage.pipeline, key)
		if target == nil {
			return entry{}, fmt.Errorf(`Branch "%s" has no target "%s"`, branch.name, key)
		}
		if s.state.host.assertions {
			context := fmt.Sprintf(`stage "%s" to.%s()`, branch.name, key)
			if err := assertHandoff(req, stage.request, declared.request.provides, declared.request.consumes, context); err != nil {
				return entry{}, err
			}
		}
		next := stage.entry
		next.pipeline, next.index, next.request = target, 0, req.Project(target.request)
		if err := next.overrideServices(stage.node, options); err != nil {
			return entry{}, err
		}
		return resolveEntry(next), nil
	})
}

// entry is a stage to execute: step index of pipeline, or its tail if there is
// no such step.
type entry struct {
	compiled *Compiled
	pipeline *Pipeline
	index    int
	request  Record
	services any
}

// resolveEntry follows pipeline tails to an actual stage, narrowing the request
// to what each pipeline declares.
func resolveEntry(e entry) entry {
	for e.index == len(e.pipeline.steps) {
		tail, ok := e.pipeline.tail.(*Pipeline)
		if !ok {
			break
		}
		e.pipeline, e.index, e.request = tail, 0, e.request.Project(tail.request)
	}
	return e
}

func (e entry) node() *stageNode {
	if e.index < len(e.pipeline.steps) {
		return &e.pipeline.steps[e.index].stageNode
	}
	switch tail := e.pipeline.tail.(type) {
	case *Terminal:
		return &tail.stageNode
	case *BoundBranch:
		return &tail.stageNode
	}
	panic(fmt.Errorf(`Invariant broken: unresolved pipeline tail "%s" reached executeStage`, e.pipeline.tail.Name()))
}

// stageState is the part of a stage scope that its child scopes share.
type stageState struct {
	// entry holds the received request only in assertion mode. In production it
	// must not be kept from being collected while the stage waits.
	entry
	node *stageNode
}

// scopeState is the custody of one scope. The mutable fields are guarded by
// host.mu.
type scopeState struct {
	host    *hostState
	signal  context.Context
	node    *cancelNode // parent of the nodes of calls
	stage   *stageState // nil for the host and its children
	logOnce sync.Once
	closed  bool
	leasing bool // keeps node in the cancel tree
	log     *Logger

	creating  int // child scopes in setup, before their handles are published
	calls     []*Call
	resources []*resource
}

func (s *scopeState) newChild() *scopeState {
	return &scopeState{host: s.host, signal: s.signal, node: s.node, stage: s.stage}
}

// lease keeps the node of the scope in the cancel tree until endLease. host.mu
// must be held.
func (s *scopeState) lease() {
	s.leasing = true
	s.node.retain()
}

// endLease is called when the scope has ended. Repeated calls do nothing. host.mu
// must be held.
func (s *scopeState) endLease() {
	if s.leasing {
		s.leasing = false
		s.node.release()
	}
}

func (s *scopeState) assertOpen(op string) error {
	if s.closed {
		return fmt.Errorf("Cannot call %s on an exited or closed scope", op)
	}
	return nil
}

func (s *scopeState) hasUnfulfilledResource() bool {
	return s.creating != 0 || slices.ContainsFunc(s.resources, func(r *resource) bool { return r.state != resourceSettled })
}

// severed is the work to perform outside host.mu after cancelling a call
// or settling the resources of a scope.
type severed struct {
	owner     *scopeState
	pending   *Call
	discarded []*resource
}

// sever removes call and aborts it before draining its response. host.mu
// must be held.
func (s *scopeState) sever(call *Call) severed {
	s.calls = slices.DeleteFunc(s.calls, func(c *Call) bool { return c == call })
	call.cancelled = true
	call.node.cancel()
	rest := severed{owner: s, discarded: call.brought}
	if call.state == callPending {
		rest.pending = call
	}
	return rest
}

func (s severed) finish(ctx context.Context) error {
	if call := s.pending; call != nil {
		host := s.owner.host
		finish, refused := host.register(ctx, SourceCancelledCall, startIfRefused)
		host.mu.Lock()
		if call.state == callPending {
			call.onComplete = finish
		} else {
			go finish(call.err)
		}
		host.mu.Unlock()
		return refused
	}
	for _, r := range s.discarded {
		if err := r.discardFrom(ctx, s.owner); err != nil {
			return err
		}
	}
	return nil
}

// cleanup cancels each call together with its response before moving on to
// the next call, then discards the remaining resources. A refusal interrupts
// the sequence at that operation.
func (s *scopeState) cleanup(ctx context.Context) error {
	if err := s.discardCustody(ctx); err != nil {
		return err
	}
	s.host.mu.Lock()
	s.endLease()
	s.host.mu.Unlock()
	return nil
}

// Keep the cancellation lease through disposal, including asynchronous hooks.
func (s *scopeState) discardCustody(ctx context.Context) error {
	host := s.host
	host.mu.Lock()
	s.closed = true
	for len(s.calls) > 0 {
		rest := s.sever(s.calls[0])
		host.mu.Unlock()
		if err := rest.finish(ctx); err != nil {
			return err
		}
		host.mu.Lock()
	}
	for len(s.resources) > 0 {
		if err := s.resources[0].discardLocked(ctx); err != nil {
			return err
		}
		host.mu.Lock()
	}
	host.mu.Unlock()
	return nil
}

// settleResources discards settled resources in custody order. A refusal
// takes precedence over any later leak. It enters and returns with host.mu held.
func (s *scopeState) settleResources(outbound []*resource, stage *stageNode) error {
	leak := func() error {
		if stage != nil {
			return fmt.Errorf(`Stage "%s" exited with unfulfilled resource custody`, stage.name)
		}
		return fmt.Errorf("%s exited with unfulfilled resource custody", s.exitLabel())
	}
	// discardLocked can change the slice before the next iteration.
	resources := s.resources
	if len(resources) > 1 {
		resources = slices.Clone(resources)
	}
	for _, r := range resources {
		if r.owner != s || slices.Contains(outbound, r) {
			continue
		}
		if r.state != resourceSettled {
			return leak()
		}
		err := r.discardLocked(context.Background())
		s.host.mu.Lock()
		if err != nil {
			return err
		}
	}
	if s.creating != 0 {
		return leak()
	}
	return nil
}

func (s *scopeState) exitLabel() string {
	if s.node == nil {
		return "Detached worker"
	}
	return "Resource scope"
}

// checkChildNormalExit closes a producer or detached scope. host.mu must be held.
func (s *scopeState) checkChildNormalExit() error {
	s.closed = true
	if n := len(s.calls); n > 0 {
		// The outstanding calls keep this signal connected through cleanup.
		if s.node != nil {
			s.node.refresh(false)
		}
		return fmt.Errorf("%s exited with %d uncancelled child call(s)", s.exitLabel(), n)
	}
	err := s.settleResources(nil, nil)
	if err == nil {
		s.endLease()
	}
	return err
}

// prepareOutbound finds the resources in a record about to leave the scope and
// checks that they may. known is a record whose values were checked before.
func (s *scopeState) prepareOutbound(record, known Record) (outbound []*resource, err error) {
	s.host.mu.Lock()
	owns := len(s.resources) > 0
	s.host.mu.Unlock()
	if !owns && !s.host.assertions {
		return nil, nil
	}
	// Carriers are supplied by stages. On the response path their methods
	// run after Execute has returned, outside its panic handler.
	defer func() {
		if value := recover(); value != nil {
			outbound, err = nil, newPanicError(value)
		}
	}()
	outbound = discoverResources(record)
	s.host.mu.Lock()
	err = s.checkTransfer(outbound)
	s.host.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if s.host.assertions {
		if err := verifyOutbound(record, known); err != nil {
			return nil, err
		}
	}
	return outbound, nil
}

// checkTransfer requires host.mu.
func (s *scopeState) checkTransfer(outbound []*resource) error {
	for _, r := range outbound {
		if !slices.Contains(s.resources, r) {
			return errors.New("Cannot transfer Resource: holder does not hold custody")
		}
		if r.state != resourceUnopened {
			return fmt.Errorf(`Cannot transfer Resource in "%s" state: only unopened resources may transfer`, r.state)
		}
	}
	return nil
}

// An unopened stream hook can consume or hand off moved custody. Only the
// original, still unused items are automatically relinquished on success.
func (s *scopeState) cleanupRemainingMovedCustody(ctx context.Context, calls []*Call, resources []Resource) error {
	host := s.host
	host.mu.Lock()
	s.closed = true
	for _, call := range calls {
		if slices.Contains(s.calls, call) {
			rest := s.sever(call)
			host.mu.Unlock()
			if err := rest.finish(ctx); err != nil {
				return err
			}
			host.mu.Lock()
		}
	}
	for _, item := range resources {
		r := item.handle()
		if r.owner == s && r.state == resourceUnopened {
			if err := r.discardLocked(ctx); err != nil {
				return err
			}
			host.mu.Lock()
		}
	}
	err := s.checkChildNormalExit()
	host.mu.Unlock()
	return err
}
