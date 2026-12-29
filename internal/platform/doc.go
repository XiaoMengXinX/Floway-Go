// Package platform holds what the gateway needs from the process it runs in:
// storage, network access and content codings. The server registers the
// implementations once at startup, before it handles requests; everything else
// obtains them from here.
//
// Using a capability that was not registered is a programming error and panics
// with an error.
package platform

import "errors"

// capability is a process-wide value.
type capability[T any] struct {
	value       T
	initialized bool
	missing     string // the panic message
}

func (c *capability[T]) init(value T) { c.value, c.initialized = value, true }

func (c *capability[T]) get() T {
	if !c.initialized {
		panic(errors.New(c.missing))
	}
	return c.value
}
