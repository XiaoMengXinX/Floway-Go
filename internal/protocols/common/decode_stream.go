package common

import (
	"context"
	"fmt"
	"iter"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
)

// StreamErrorKind classifies a [StreamError].
type StreamErrorKind string

const (
	StreamTransport  StreamErrorKind = "transport"  // the connection failed
	StreamAborted    StreamErrorKind = "aborted"    // the context was cancelled
	StreamParse      StreamErrorKind = "parse"      // SSE data is not a JSON object
	StreamIncomplete StreamErrorKind = "incomplete" // the terminal event is missing
)

// StreamError is an expected failure of an upstream stream. Errors of any other
// type in a stream are not the upstream's doing.
type StreamError struct {
	Kind    StreamErrorKind
	Message string // for parse and incomplete
	Raw     string // for parse: the offending data, if known
	// Cause is the connection's error, the reason for the cancellation or the
	// JSON syntax error. It is nil if there is none.
	Cause error
}

func (e *StreamError) Error() string {
	switch {
	case e.Message != "":
		return e.Message
	case e.Cause != nil:
		return e.Cause.Error()
	}
	return "stream " + string(e.Kind)
}

func (e *StreamError) Unwrap() error { return e.Cause }

// TransportStreamError marks err as a failure of the connection.
func TransportStreamError(err error) *StreamError {
	return &StreamError{Kind: StreamTransport, Cause: err}
}

// AbortedStreamError reports the cancellation of ctx, with its reason mapped to
// the abort error the data plane uses.
func AbortedStreamError(ctx context.Context) *StreamError {
	return &StreamError{Kind: StreamAborted, Cause: httpx.AbortReason(ctx)}
}

// DecodeSSEFrames parses the chunks of a response body as an event stream. All
// frames of a chunk are delivered before the next one is requested; chunks are
// not retained. An error ends the sequence and drops an incomplete last block,
// whereas at a regular end that block is still delivered.
func DecodeSSEFrames(chunks iter.Seq2[[]byte, error]) iter.Seq2[SSEFrame, error] {
	return func(yield func(SSEFrame, error) bool) {
		emit := func(frame SSEFrame) bool { return yield(frame, nil) }
		var parser sseParser
		for chunk, err := range chunks {
			if err != nil {
				yield(SSEFrame{}, err)
				return
			}
			if !parser.feed(chunk, emit) {
				return
			}
		}
		parser.finish(emit)
	}
}

// TargetFrame is a decoded SSE frame of an upstream protocol: a JSON object, or
// the [DONE] marker.
type TargetFrame struct {
	Done  bool
	Data  *jsonx.Object
	Frame SSEFrame // where Data came from, with its text untouched
}

// TargetStreamOptions describe a protocol to [DecodeTargetStreamFrames].
type TargetStreamOptions struct {
	Protocol string // name used in error messages
	// MalformedJSONEventName replaces the name of an unnamed event, which
	// every raw frame is, in error messages. It may be empty.
	MalformedJSONEventName string
	// RawFrames enables decoding of raw frames, which are otherwise skipped.
	RawFrames bool
	// OnSSEFrame, if set, sees every event frame before it is examined. Its
	// error ends the stream.
	OnSSEFrame func(SSEFrame) error
}

// DecodeTargetStreamFrames parses the data of each frame as a JSON object.
// Blank frames are skipped, and reading continues after [DONE].
//
// Cancelling ctx does not interrupt the source or suppress valid frames. It
// prevents a stream from starting, and any [*StreamError] that occurs afterwards
// is reported as an abort, since it is most likely a consequence.
func DecodeTargetStreamFrames(ctx context.Context, frames iter.Seq2[SSEFrame, error], options TargetStreamOptions) iter.Seq2[TargetFrame, error] {
	return func(yield func(TargetFrame, error) bool) {
		fail := func(err error) {
			if _, expected := err.(*StreamError); expected && ctx.Err() != nil {
				err = AbortedStreamError(ctx)
			}
			yield(TargetFrame{}, err)
		}
		if ctx.Err() != nil {
			fail(AbortedStreamError(ctx))
			return
		}
		for frame, err := range frames {
			if err != nil {
				fail(err)
				return
			}
			if frame.Type == SSERaw {
				if !options.RawFrames {
					continue
				}
			} else if options.OnSSEFrame != nil {
				if err := options.OnSSEFrame(frame); err != nil {
					yield(TargetFrame{}, err)
					return
				}
			}
			text := jsonx.Trim(frame.Data)
			if text == "" {
				continue
			}
			target := TargetFrame{Done: text == "[DONE]", Frame: frame}
			if !target.Done {
				if target.Data, err = options.parse(text, frame); err != nil {
					fail(err)
					return
				}
			}
			if !yield(target, nil) {
				return
			}
		}
	}
}

func (o *TargetStreamOptions) parse(text string, frame SSEFrame) (*jsonx.Object, error) {
	value, err := jsonx.Parse(text)
	object, ok := value.(*jsonx.Object)
	if ok {
		return object, nil
	}
	var name jsonx.Value = o.MalformedJSONEventName
	where, problem := "", "expected JSON object"
	if frame.Type == SSEEvent && frame.Event != nil && frame.Event != jsonx.Undefined {
		name = frame.Event
	}
	if jsvalue.Truthy(name) {
		text, err := ToString(name)
		if err != nil {
			return nil, err
		}
		where = ` for event "` + text + `"`
	}
	if err != nil {
		problem = text
	}
	return nil, &StreamError{
		Kind:    StreamParse,
		Message: fmt.Sprintf("Malformed upstream %s SSE JSON%s: %s", o.Protocol, where, problem),
		Raw:     text,
		Cause:   err,
	}
}

// EventError reports an error event received in a stream.
type EventError struct {
	Message string
	Event   *jsonx.Object // the complete event
}

func (e *EventError) Error() string { return e.Message }
