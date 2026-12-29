package pipeline

import (
	"context"
	"slices"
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
	// Context ends with the node. It knows no parent.
	context.Context
	end  context.CancelCauseFunc
	host *hostState

	// Guarded by host.tree.
	parent   *cancelNode // nil for the root and detached continuations
	children []*cancelNode
	leases   int  // open scopes that use the node
	linked   bool // is in the children of parent
	watched  bool
	observed bool
	released bool // the owner has released this continuation
}

func (h *hostState) newCancelNode(parent *cancelNode) *cancelNode {
	n := &cancelNode{host: h, parent: parent}
	n.Context, n.end = context.WithCancelCause(context.WithoutCancel(h.external))
	return n
}

func (n *cancelNode) Done() <-chan struct{} {
	n.refresh(true)
	return n.Context.Done()
}

func (n *cancelNode) Err() error {
	n.refresh(false)
	return n.Context.Err()
}

// Value is also how context.Cause finds the reason.
func (n *cancelNode) Value(key any) any {
	n.refresh(false)
	return n.Context.Value(key)
}

// refresh takes over an abort that has not reached the node yet, and links the
// node to the tree if it is about to be watched.
func (n *cancelNode) refresh(watch bool) {
	n.host.forwardAbort()
	n.host.tree.Lock()
	defer n.host.tree.Unlock()
	n.observed = true
	n.inherit()
	if watch && !n.aborted() {
		n.watched = true
		n.link()
	}
}

func (n *cancelNode) aborted() bool { return n.Context.Err() != nil }

// inherit aborts a node outside the tree if an ancestor has been aborted.
func (n *cancelNode) inherit() {
	if n.parent == nil || n.linked || n.aborted() {
		return
	}
	n.parent.inherit()
	if n.parent.aborted() {
		n.abort(context.Cause(n.parent.Context))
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
	n.end(reason)
	children := n.children
	n.children = nil
	for _, child := range children {
		child.linked = false
		child.abort(reason)
	}
}

// newChild returns a node for a call made by a scope that holds a lease on n.
func (n *cancelNode) newChild() *cancelNode {
	child := n.host.newCancelNode(n)
	n.host.tree.Lock()
	defer n.host.tree.Unlock()
	if n.aborted() {
		child.end(context.Cause(n.Context))
	} else {
		child.link()
	}
	return child
}

// cancel aborts the node on behalf of its owner.
func (n *cancelNode) cancel() {
	n.host.forwardAbort() // an earlier external abort determines the reason
	n.host.tree.Lock()
	defer n.host.tree.Unlock()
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
	n.host.forwardAbort()
	n.host.tree.Lock()
	defer n.host.tree.Unlock()
	n.inherit()
	n.released = true
	if !n.linked {
		n.detachContinuation()
	}
}

func (n *cancelNode) detachContinuation() {
	if n.observed {
		n.parent.observed = true
	} else {
		n.parent = nil
	}
}

// retain keeps the node in the tree until release is called as often.
func (n *cancelNode) retain() {
	n.host.tree.Lock()
	defer n.host.tree.Unlock()
	n.leases++
}

func (n *cancelNode) release() {
	// Pruning may sever the last path from an already cancelled parent.
	n.host.forwardAbort()
	n.host.tree.Lock()
	defer n.host.tree.Unlock()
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
