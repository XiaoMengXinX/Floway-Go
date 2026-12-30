package pipeline

import (
	"context"
	"slices"
	"time"
)

// cancelNode is the context of a call. Nodes form a tree in which an abort
// passes from the external context down to every call, in the order in which the
// calls were made.
//
// The tree lets go of the node of a finished call without ending it, which
// package context cannot do. That happens once no scope uses the node, it has no
// children, and nobody has asked for its Done channel; whoever has may still be
// waiting for an abort. A context observed before continuation release can
// still inherit cancellation through its parent after pruning.
type cancelNode struct {
	host         *hostState
	externalRoot *cancelNode
	source       context.Context
	preAborted   bool // source or parent was already aborted at launch

	// Guarded by host.tree.
	stop     func() bool
	ctx      context.Context
	end      context.CancelCauseFunc
	parent   *cancelNode // nil for the root and detached continuations
	children []*cancelNode
	leases   int  // open scopes that use the node
	linked   bool // is in the children of parent
	watched  bool
	observed bool
	released bool // the owner has released this continuation
}

func (h *hostState) newCancelNode(parent *cancelNode) *cancelNode {
	return &cancelNode{host: h, parent: parent}
}

func (h *hostState) externalChild(signal context.Context) *cancelNode {
	n := h.newCancelNode(nil)
	n.externalRoot = n
	n.source = signal
	n.preAborted = signal.Err() != nil
	stop := context.AfterFunc(signal, n.forwardAbort)
	h.tree.Lock()
	n.stop = stop
	h.tree.Unlock()
	n.forwardAbort()
	return n
}

func (n *cancelNode) forwardAbort() {
	root := n.externalRoot
	if root == nil {
		n.host.forwardAbort()
		return
	}
	if reason := context.Cause(root.source); reason != nil {
		n.host.tree.Lock()
		if root.stop != nil {
			root.abort(reason)
		}
		n.unlockTree()
	}
}

// Removing an AfterFunc may consult the source context, which can itself
// belong to this tree. Call the stop function outside the tree lock.
func (n *cancelNode) unlockTree() {
	root := n.externalRoot
	if root != nil && root.stop != nil && (root.aborted() || root.released && !root.observed && root.leases == 0 && len(root.children) == 0) {
		stop := root.stop
		root.stop = nil
		n.host.tree.Unlock()
		stop()
		return
	}
	n.host.tree.Unlock()
}

// Most intermediate stages never use their signal. Materialize it on first
// observation or abort, while holding host.tree.
func (n *cancelNode) initContext() {
	if n.ctx == nil {
		n.ctx, n.end = context.WithCancelCause(context.WithoutCancel(n.host.external))
	}
}

// The host forwards cancellation, but not its deadline.
func (n *cancelNode) Deadline() (time.Time, bool) { return time.Time{}, false }

func (n *cancelNode) Done() <-chan struct{} {
	n.refresh(true)
	return n.ctx.Done()
}

func (n *cancelNode) Err() error {
	n.refresh(false)
	return n.ctx.Err()
}

// Value is also how context.Cause finds the reason.
func (n *cancelNode) Value(key any) any {
	n.refresh(false)
	return n.ctx.Value(key)
}

// refresh takes over an abort that has not reached the node yet, and links the
// node to the tree if it is about to be watched.
func (n *cancelNode) refresh(watch bool) {
	n.forwardAbort()
	n.host.tree.Lock()
	defer n.unlockTree()
	n.initContext()
	n.observed = true
	n.inherit()
	if watch && !n.aborted() {
		n.watched = true
		n.link()
	}
}

func (n *cancelNode) aborted() bool { return n.ctx != nil && n.ctx.Err() != nil }

// inherit aborts a node outside the tree if an ancestor has been aborted.
func (n *cancelNode) inherit() {
	if n.parent == nil || n.linked || n.aborted() {
		return
	}
	n.parent.inherit()
	if n.parent.aborted() {
		n.abort(context.Cause(n.parent.ctx))
	}
}

// link requires that no ancestor has been aborted.
func (n *cancelNode) link() {
	if n.parent != nil && !n.linked {
		n.linked = true
		n.parent.children = append(n.parent.children, n)
		n.parent.link()
	}
}

func (n *cancelNode) unlink() {
	n.linked = false
	n.parent.children = slices.DeleteFunc(n.parent.children, func(other *cancelNode) bool { return other == n })
}

// abort ends the node and then its descendants, unless that has happened.
func (n *cancelNode) abort(reason error) {
	if n.aborted() {
		return
	}
	n.initContext()
	n.end(reason)
	children := n.children
	n.children = nil
	for _, child := range children {
		child.linked = false
		child.abort(reason)
	}
}

// newChild returns a node for a call made by a scope that holds a lease on n.
func (n *cancelNode) newChild(parentAbortPending bool) *cancelNode {
	child := n.host.newCancelNode(n)
	child.externalRoot = n.externalRoot
	n.forwardAbort()
	n.host.tree.Lock()
	defer n.unlockTree()
	if n.aborted() {
		child.preAborted = !parentAbortPending
		child.abort(context.Cause(n.ctx))
	} else {
		child.link()
	}
	return child
}

// cancel aborts the node on behalf of its owner.
func (n *cancelNode) cancel() {
	n.forwardAbort() // an earlier external abort determines the reason
	n.host.tree.Lock()
	defer n.unlockTree()
	n.inherit()
	n.abort(ErrAborted)
	if n.linked {
		n.unlink()
		n.parent.prune()
	}
}

// releaseContinuation detaches an unused signal. An observed signal needs
// its ancestor chain even if it is only polled and has no Done listener.
func (n *cancelNode) releaseContinuation() {
	n.forwardAbort()
	n.host.tree.Lock()
	defer n.unlockTree()
	n.inherit()
	n.released = true
	if !n.linked {
		n.detachContinuation()
	}
}

func (n *cancelNode) detachContinuation() {
	if n.parent == nil {
		return
	}
	if n.observed {
		n.parent.observed = true
	} else {
		n.parent = nil
	}
}

// retain keeps the node in the tree until release is called as often.
func (n *cancelNode) retain() {
	n.host.tree.Lock()
	defer n.unlockTree()
	n.leases++
}

func (n *cancelNode) release() {
	// Pruning may sever the last path from an already cancelled parent.
	n.forwardAbort()
	n.host.tree.Lock()
	defer n.unlockTree()
	n.leases--
	n.prune()
}

// prune removes the node, and then its ancestors, as far as they are unused.
func (n *cancelNode) prune() {
	for n.linked && n.leases == 0 && len(n.children) == 0 && !n.watched {
		n.unlink()
		parent := n.parent
		if n.released {
			n.detachContinuation()
		}
		n = parent
	}
}
