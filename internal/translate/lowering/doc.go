// Package lowering rewrites requests for upstreams that speak a protocol of
// OpenAI but lack some of its features, and undoes the rewriting in the
// response stream. The IR is not involved.
//
// Inputs are never modified; results share everything that did not change.
package lowering

import "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"

// StreamRestorer turns the events of an upstream into those that the client
// expects. It is good for one stream.
type StreamRestorer interface {
	// Push returns what replaces an event, which may be nothing.
	Push(event *jsonx.Object) ([]*jsonx.Object, error)
	// Flush returns the events that remain at the end of the stream.
	Flush() []*jsonx.Object
}

// RequestError says what is wrong with a request that cannot be lowered. Other
// errors are not the client's fault.
type RequestError struct{ Message, Param string }

func (e *RequestError) Error() string { return e.Message }

// ErrorName returns the name of the class in the reference.
func (e *RequestError) ErrorName() string { return "CustomToolLoweringError" }
