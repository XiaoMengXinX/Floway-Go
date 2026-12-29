package core

import (
	"reflect"
	"sync"
)

// InterruptCallbacks tell what became of an interrupt. Exactly one is called,
// unless the response ends before the upstream has answered.
type InterruptCallbacks struct {
	// OnAccepted means that the response will end with a terminal event.
	OnAccepted func()
	// OnRejected means that only aborting the request can stop the response.
	OnRejected func()
}

// InterruptHandler asks the upstream to end a response early. It must not block.
type InterruptHandler func(InterruptCallbacks)

// GracefulInterruptControl is where a stage registers how its response can be
// interrupted.
type GracefulInterruptControl interface {
	// Register replaces the handler. unregister does nothing if it has been
	// replaced or used since.
	Register(handler InterruptHandler) (unregister func())
}

// GracefulInterruptController is a [GracefulInterruptControl] with the means to
// interrupt.
type GracefulInterruptController struct {
	mu      sync.Mutex
	current InterruptHandler
}

// Register implements [GracefulInterruptControl].
func (c *GracefulInterruptController) Register(handler InterruptHandler) (unregister func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.current = handler
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		// Value equality distinguishes closures sharing the same entry point.
		if reflect.ValueOf(c.current) == reflect.ValueOf(handler) {
			c.current = nil
		}
	}
}

// Trigger removes the handler and calls it. It returns false if there is none.
func (c *GracefulInterruptController) Trigger(callbacks InterruptCallbacks) bool {
	c.mu.Lock()
	handler := c.current
	c.current = nil
	c.mu.Unlock()
	if handler == nil {
		return false
	}
	handler(callbacks)
	return true
}
