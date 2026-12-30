package pipeline

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"sync/atomic"
)

// Call is a running or completed execution started by Next, To or Run.
type Call struct {
	edge *branchEdge // of a call to a branch target
	node *cancelNode // nil if the call was refused

	// done is closed after the fields below have their final values, and after
	// the resources of the response have reached their owner.
	done     chan struct{}
	response Record
	err      error
	startErr error

	// Guarded by host.mu.
	owner      *scopeState
	kind       callKind
	state      callState
	cancelled  bool
	onComplete func(error) // background task of a pending cancellation
	brought    []*resource // resources that came with the response
}

type callKind uint8

var singlePRuns atomic.Int64

const (
	callStep callKind = iota
	callBranch
	callRun
)

type callState uint8

const (
	callPending callState = iota
	callFulfilled
	callRejected
)

func (s callState) String() string {
	return [...]string{"pending", "fulfilled", "rejected"}[s]
}

// Done is closed when the call has completed, for use in a select. Not waiting
// has no effect on the call.
func (c *Call) Done() <-chan struct{} { return c.done }

// Wait returns the response or the error that ended the call. It may be called
// any number of times. To stop waiting early, select on Done.
func (c *Call) Wait() (Record, error) {
	<-c.done
	return c.response, c.err
}

// StartErr returns why the call was refused before any stage ran: the scope had
// ended or the request broke its contract. Wait returns the same error, so it is
// only of interest to code that must report a refusal immediately. Nothing was
// started then: the scope still owns the resources in the request and is not
// responsible for the call, so that cancelling it is allowed but has no effect.
func (c *Call) StartErr() error { return c.startErr }

// launch starts call with the stage that prepare returns. When it returns, the
// resources in the request belong to that stage. known is a record already
// verified.
func (s *scopeState) launch(options CallOptions, call *Call, op string, known Record, prepare func() (entry, error)) *Call {
	call.owner, call.state, call.done = s, callPending, make(chan struct{})

	s.host.mu.Lock()
	err := s.assertOpen(op)
	s.host.mu.Unlock()
	if err != nil {
		return call.refuse(err)
	}
	next, err := prepare()
	if err != nil {
		return call.refuse(err)
	}
	outbound, err := s.prepareOutbound(next.request, known)
	if err != nil {
		return call.refuse(err)
	}

	node := next.node()
	req := next.request
	if !s.host.assertions {
		next.request = Record{}
	}
	callee := &scopeState{
		host:  s.host,
		stage: &stageState{entry: next, node: node},
	}
	s.host.mu.Lock()
	// The scope may have been used by another goroutine since the first checks.
	if err = s.assertOpen(op); err == nil {
		err = s.checkTransfer(outbound)
	}
	if err != nil {
		s.host.mu.Unlock()
		return call.refuse(err)
	}
	if options.Signal != nil {
		call.node = s.host.externalChild(options.Signal)
	} else {
		call.node = s.node.newChild(options.ParentAbortPending)
	}
	callee.signal, callee.node = call.node, call.node
	callee.lease()
	// Discovery built a private slice in transfer order. Reuse its storage.
	callee.resources = outbound[:0]
	for _, r := range outbound {
		r.transfer(callee)
	}
	s.calls = append(s.calls, call)
	s.host.mu.Unlock()

	// On a single P, chains of newly runnable stages can starve older runs.
	// Only yield at the root, and only if another run is still executing.
	if call.kind == callRun && runtime.GOMAXPROCS(0) == 1 {
		if singlePRuns.Add(1) > 1 {
			runtime.Gosched()
		}
		go func() {
			defer singlePRuns.Add(-1)
			call.execute(callee, req)
		}()
	} else {
		go call.execute(callee, req)
	}
	return call
}

// refuse completes a call that has not started and that no scope knows of.
func (c *Call) refuse(err error) *Call {
	c.owner, c.state = nil, callRejected
	c.err, c.startErr = err, err
	close(c.done)
	return c
}

// execute runs the stage. Nothing here may keep req reachable once the stage
// has let go of it.
func (c *Call) execute(scope *scopeState, req Record) {
	var res Record
	var err error
	returned := false
	defer func() {
		if !returned {
			err = newPanicError(recover())
		}
		c.complete(scope, res, err)
	}()
	res, err = scope.stage.node.execute(scope.signal, req, scope)
	returned = true
}

// complete ends the scope of the stage and hands its response to the owner of
// the call.
func (c *Call) complete(scope *scopeState, res Record, err error) {
	host := scope.host
	var outbound []*resource
	if err == nil {
		outbound, err = scope.exitStage(res)
	}
	if err == nil && c.kind == callRun && host.assertions {
		err = assertExactSpec(res, scope.stage.compiled.root.response, "pipeline response")
	}
	if err != nil {
		if refused := scope.cleanup(context.Background()); refused != nil {
			err = refused
		}
		host.mu.Lock()
		c.err, c.state = err, callRejected
		c.notify()
		host.mu.Unlock()
		return
	}
	host.mu.Lock()
	if !c.cancelled {
		c.response, c.state = res, callFulfilled
		for _, r := range outbound {
			r.transfer(c.owner)
		}
		c.brought = outbound
		scope.endLease()
		c.notify()
		host.mu.Unlock()
		return
	}
	host.mu.Unlock()
	if err := (severed{owner: scope, discarded: outbound}).finish(context.Background()); err != nil {
		// A refusal interrupts delivery before either the call or its
		// cancellation task settles. Neither needs a waiting goroutine.
		return
	}
	host.mu.Lock()
	scope.endLease()
	c.response, c.state = res, callFulfilled
	c.notify()
	host.mu.Unlock()
}

// notify publishes the outcome under host.mu, after all custody changes.
func (c *Call) notify() {
	close(c.done)
	if c.onComplete != nil {
		go c.onComplete(c.err)
		c.onComplete = nil
	}
}

// exitStage closes the scope of a stage that returned res. It returns the
// resources in res, which the scope still owns.
func (s *scopeState) exitStage(res Record) ([]*resource, error) {
	continuation, err := s.findContinuation()
	if err != nil {
		return nil, err
	}
	var passedOn Record
	if continuation != nil {
		passedOn = continuation.response
	}
	if err := s.assertResponse(res, continuation); err != nil {
		return nil, err
	}
	outbound, err := s.prepareOutbound(res, passedOn)
	if err != nil {
		return nil, err
	}
	s.host.mu.Lock()
	if err = s.checkTransfer(outbound); err != nil {
		s.host.mu.Unlock()
		return nil, err
	}
	err = s.settleResources(outbound, s.stage.node)
	if err != nil {
		s.host.mu.Unlock()
		return nil, err
	}
	// The continuation is let go only once nothing can fail the stage any more. It
	// keeps its context: streams in its response depend on it.
	if continuation != nil {
		continuation.node.releaseContinuation()
		s.calls = nil
	}
	s.host.mu.Unlock()
	return outbound, nil
}

// findContinuation closes the scope and returns the call whose response the
// stage passes on, or nil if there is none.
func (s *scopeState) findContinuation() (*Call, error) {
	s.host.mu.Lock()
	defer s.host.mu.Unlock()
	s.closed = true
	name := s.stage.node.name
	var continuation *Call
	for _, call := range s.calls {
		switch {
		case call.kind == callRun:
			return nil, fmt.Errorf(`Stage "%s" exited with an uncancelled scope.run() call`, name)
		case call.state != callFulfilled:
			return nil, fmt.Errorf(`Stage "%s" exited with an uncancelled %s child call`, name, call.state)
		case continuation != nil:
			return nil, fmt.Errorf(`Stage "%s" exited with %d uncancelled fulfilled continuations`, name, len(s.calls))
		}
		continuation = call
	}
	return continuation, nil
}

func (s *scopeState) assertResponse(res Record, continuation *Call) error {
	node := s.stage.node
	if continuation == nil && !node.terminal && node.shortCircuit == nil {
		return fmt.Errorf(`Stage "%s" returned without a shortCircuit declaration`, node.name)
	}
	switch {
	case !s.host.assertions:
		return nil
	case continuation != nil:
		declared := node.response
		if continuation.edge != nil {
			declared = continuation.edge.response
		}
		return assertHandoff(res, continuation.response, declared.provides, declared.consumes, fmt.Sprintf(`stage "%s" handoff`, node.name))
	case node.terminal:
		return assertExactSpec(res, node.response.provides, fmt.Sprintf(`terminal "%s" response`, node.name))
	default:
		return assertExactSpec(res, node.shortCircuit, fmt.Sprintf(`stage "%s" shortCircuit`, node.name))
	}
}

// checkMovable reports whether the scope can give up call, along with resources
// that are not in moving yet. host.mu must be held.
func (s *scopeState) checkMovable(op string, call *Call, moving []*resource) error {
	if call == nil || !slices.Contains(s.calls, call) {
		return errors.New("Invalid or already-cancelled call passed to " + op + " moveCalls")
	}
	for _, r := range call.brought {
		if r.owner != s || r.state != resourceUnopened || slices.Contains(moving, r) {
			return errors.New("Cannot move call: holder does not own unopened custody of its returned resources")
		}
	}
	return nil
}

// transfer changes the owner of a call and its resources. host.mu must be held.
func (c *Call) transfer(owner *scopeState) {
	c.owner.calls = slices.DeleteFunc(c.owner.calls, func(other *Call) bool { return other == c })
	c.owner = owner
	owner.calls = append(owner.calls, c)
	for _, r := range c.brought {
		r.transfer(owner)
	}
}
