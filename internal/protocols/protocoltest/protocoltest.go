// Package protocoltest runs the stream scenarios in the golden vectors of the
// protocol packages, whose format docs/spec/libs-protocols-common.md describes.
// It is imported by tests only.
package protocoltest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"iter"
	"sync"
	"sync/atomic"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

// Markers decodes the markers of stream scenarios, for [testvec.RunWith].
var Markers = testvec.Markers{
	"$abort": func(d *testvec.Decoder, marker *jsonx.Object) (any, error) {
		reason, err := d.Decode(marker.Field("$abort"))
		return abort{reason}, err
	},
	"$hang": func(*testvec.Decoder, *jsonx.Object) (any, error) { return hang{}, nil },
	"$signal": func(d *testvec.Decoder, marker *jsonx.Object) (any, error) {
		state, _ := marker.Object("$signal")
		aborted, _ := state.Bool("aborted")
		reason, err := d.Decode(state.Field("reason"))
		return signal{aborted, reason}, err
	},
	"$body": func(d *testvec.Decoder, marker *jsonx.Object) (any, error) {
		d.Consume("$error", "$cancelError")
		stream := jsonx.NewObject(jsonx.M("$stream", marker.Field("$body")), jsonx.M("$error", marker.Field("$error")))
		content, err := d.Decode(stream)
		return body{content, marker.Has("$cancelError")}, err
	},
}

type (
	abort  struct{ reason any }
	hang   struct{}
	signal struct {
		aborted bool
		reason  any
	}
	body struct {
		content    any // *testvec.Stream
		closeFails bool
	}
)

// thrown is an error that stands for any JavaScript value.
type thrown struct{ value any }

func (t *thrown) VectorValue() any { return t.value }

func (t *thrown) Error() string {
	if described, ok := t.value.(*testvec.Error); ok {
		return described.Message
	}
	return common.StringOf(t.value)
}

func (t *thrown) ErrorName() string {
	if described, ok := t.value.(*testvec.Error); ok {
		return described.Name
	}
	return "Error"
}

// valueOf returns what an expected value is compared with to check err.
func valueOf(err error) any {
	var original *thrown
	if errors.As(err, &original) {
		return original.value
	}
	return err
}

// Describe makes the event of a [common.EventError] comparable with the cause
// that a vector states. Other errors are returned unchanged.
func Describe(err error) error {
	if event, ok := err.(*common.EventError); ok {
		return describedEvent{event}
	}
	return err
}

type describedEvent struct{ *common.EventError }

func (e describedEvent) Unwrap() error { return &thrown{e.Event} }

// Scenario is one run of a vector with a stream as input.
type Scenario struct {
	*testvec.Case
	// Context stands for the signal in the vector's options.
	Context context.Context

	cancel    context.CancelCauseFunc
	pulled    int
	closed    bool
	sseFrames []any
}

// New prepares the vector c, whose options, if any, are the given argument.
func New(c *testvec.Case, optionsIndex int) (s *Scenario, options *jsonx.Object) {
	options, _ = c.Arg(optionsIndex).(*jsonx.Object)
	return newScenario(c, options.Field("signal")), options
}

func newScenario(c *testvec.Case, state any) *Scenario {
	ctx, cancel := context.WithCancelCause(c.Context())
	s := &Scenario{Case: c, Context: ctx, cancel: cancel, sseFrames: []any{}}
	if state, ok := state.(signal); ok && state.aborted {
		s.abort(state.reason)
	}
	return s
}

// SignalContext returns the context that a decoded $signal stands for.
func SignalContext(c *testvec.Case, state any) context.Context { return newScenario(c, state).Context }

func (s *Scenario) abort(reason any) {
	if reason == jsonx.Undefined {
		s.cancel(nil)
		return
	}
	s.cancel(&thrown{reason})
}

// OnSSEFrame returns the recording callback if the options ask for one.
func (s *Scenario) OnSSEFrame(options *jsonx.Object) func(common.SSEFrame) error {
	if enabled, _ := options.Bool("onSseFrame"); !enabled {
		return nil
	}
	return func(frame common.SSEFrame) error {
		s.sseFrames = append(s.sseFrames, FrameValue(frame))
		return nil
	}
}

// Source returns the elements of the $stream argument i. The error that ends it
// is neither counted nor does it count as closed early.
func Source[T any](s *Scenario, i int, convert func(any) T) iter.Seq2[T, error] {
	return source(s, i, func(item any) (T, error) { return convert(item), nil })
}

// ResultSource is [Source] for elements {ok, value | error}. Failures become
// transport errors.
func ResultSource[T any](s *Scenario, i int, convert func(any) T) iter.Seq2[T, error] {
	return source(s, i, func(item any) (value T, err error) {
		result := item.(*jsonx.Object)
		if ok, _ := result.Bool("ok"); ok {
			return convert(result.Field("value")), nil
		}
		return value, common.TransportStreamError(&thrown{result.Field("error")})
	})
}

func source[T any](s *Scenario, i int, convert func(any) (T, error)) iter.Seq2[T, error] {
	stream := testvec.Arg[*testvec.Stream](s.Case, i)
	return func(yield func(T, error) bool) {
		for _, item := range stream.Items {
			switch item := item.(type) {
			case abort:
				s.abort(item.reason)
				continue
			case hang:
				s.Error("read one element too many")
				return
			}
			s.pulled++
			if !yield(convert(item)) {
				s.closed = true
				return
			}
		}
		if stream.Err != nil {
			var zero T
			yield(zero, &thrown{stream.Err})
		}
	}
}

// Collect consumes seq as the vector prescribes and returns its elements.
func Collect[T any](s *Scenario, seq iter.Seq2[T, error], value func(T) any) *testvec.Stream {
	return collect(s, seq, value, func(err error) (any, bool) { return nil, false })
}

// CollectResults is [Collect] for a sequence that the vector writes as elements
// {ok, value | error}. describe returns the error member, as [StreamErrorValue]
// or [TransportCause] do.
func CollectResults[T any](s *Scenario, seq iter.Seq2[T, error], value func(T) any, describe func(*common.StreamError) any) *testvec.Stream {
	success := func(item T) any { return jsonx.NewObject(jsonx.M("ok", true), jsonx.M("value", value(item))) }
	return collect(s, seq, success, func(err error) (any, bool) {
		failure, ok := err.(*common.StreamError)
		if !ok {
			return nil, false
		}
		return jsonx.NewObject(jsonx.M("ok", false), jsonx.M("error", describe(failure))), true
	})
}

func collect[T any](s *Scenario, seq iter.Seq2[T, error], value func(T) any, failure func(error) (any, bool)) *testvec.Stream {
	limit, limited := jsonx.ReadSafeInteger(s.Raw.Field("take"))
	abortAfter, _ := s.Field("abortAfterItem").(*jsonx.Object)
	result := &testvec.Stream{Items: []any{}}
	for item, err := range seq {
		if err != nil {
			if item, ok := failure(err); ok {
				result.Items = append(result.Items, item)
				continue
			}
			result.Err = testvec.ErrorOf(err)
			continue
		}
		result.Items = append(result.Items, value(item))
		if count, ok := jsonx.ReadSafeInteger(abortAfter.Field("count")); ok && int(count) == len(result.Items) {
			s.abort(abortAfter.Field("reason"))
		}
		if limited && len(result.Items) == int(limit) {
			break
		}
	}
	return result
}

// CheckObserved compares what the vector states about the use of the source.
func (s *Scenario) CheckObserved() {
	s.Helper()
	want, _ := s.Raw.Object("observed")
	for key, value := range want.All() {
		var got any
		switch key {
		case "pulled":
			got = s.pulled
		case "closed":
			got = s.closed
		case "onSseFrame":
			got = s.sseFrames
		default:
			s.Fatalf("unknown observation %s", key)
		}
		s.Diff("observed "+key, value, got)
	}
}

// StreamErrorValue returns a ProtocolStreamError as the vectors write it.
func StreamErrorValue(err *common.StreamError) any {
	value := jsonx.NewObject(jsonx.M("kind", string(err.Kind)))
	switch err.Kind {
	case common.StreamTransport:
		value.Set("error", valueOf(err.Cause))
	case common.StreamAborted:
		if err.Cause != nil {
			value.Set("reason", valueOf(err.Cause))
		}
	case common.StreamParse:
		value.Set("message", err.Message)
		value.Set("raw", err.Raw)
		if err.Cause != nil {
			value.Set("cause", err.Cause)
		}
	case common.StreamIncomplete:
		value.Set("message", err.Message)
	}
	return value
}

// TransportCause returns the connection's error, for stages that pass it on
// without knowing what it is.
func TransportCause(err *common.StreamError) any { return valueOf(err.Cause) }

// Frame converts an SSE frame from the form it has in vectors.
func Frame(value any) common.SSEFrame {
	object := value.(*jsonx.Object)
	kind, _ := object.String("type")
	if comment, ok := object.String("comment"); ok {
		return common.NewSSECommentFrame(comment)
	}
	frame := common.SSEFrame{Type: common.SSEFrameType(kind), Event: object.Field("event")}
	frame.Data, _ = object.String("data")
	return frame
}

// FrameValue is the inverse of [Frame].
func FrameValue(frame common.SSEFrame) any {
	value := jsonx.NewObject(jsonx.M("type", string(frame.Type)))
	if frame.Type == common.SSEComment {
		value.Set("comment", frame.Data)
		return value
	}
	value.Set("event", frame.Event)
	value.Set("data", frame.Data)
	return value
}

// ProtocolFrame converts a protocol frame from the form it has in vectors.
func ProtocolFrame(value any) common.ProtocolFrame[*jsonx.Object] {
	object := value.(*jsonx.Object)
	if kind, _ := object.String("type"); kind == "done" {
		return common.DoneFrame[*jsonx.Object]()
	}
	event, _ := object.Object("event")
	return common.EventFrame(event)
}

// Event returns a wire object unchanged.
func Event(value any) *jsonx.Object {
	object, _ := value.(*jsonx.Object)
	return object
}

// Value returns a wire object unchanged.
func Value(object *jsonx.Object) any { return object }

// BufferedBody converts a BufferedHttpBody from the form it has in vectors.
func BufferedBody(value any) common.BufferedHTTPBody {
	object := value.(*jsonx.Object)
	kind, _ := object.String("kind")
	body := common.BufferedHTTPBody{Kind: common.BodyKind(kind), Value: object.Field("value")}
	body.Text, _ = object.String("text")
	body.Bytes, _ = object.Field("bytes").([]byte)
	return body
}

// Body is the $body argument i of a scenario as a response body.
type Body struct {
	scenario   *Scenario
	items      []any
	err        error // after the items
	closeFails bool
	whileRead  any // reason for an abort during a read that hangs

	ended     atomic.Bool // Close may run while Read ends
	closeOnce sync.Once
	closed    chan struct{}
	cancelled bool
	reason    any
}

// NewBody returns the $body argument i.
func NewBody(s *Scenario, i int) *Body {
	raw := testvec.Arg[body](s.Case, i)
	content := raw.content.(*testvec.Stream)
	b := &Body{
		scenario: s, items: content.Items, err: io.EOF, closeFails: raw.closeFails,
		whileRead: s.Field("abortWhilePending"), closed: make(chan struct{}),
	}
	if content.Err != nil {
		b.err = &thrown{content.Err}
	}
	return b
}

var errClosed = errors.New("read on closed body")

func (b *Body) Read(buffer []byte) (int, error) {
	select {
	case <-b.closed:
		return 0, errClosed
	default:
	}
	for len(b.items) > 0 {
		item := b.items[0]
		b.items = b.items[1:]
		switch item := item.(type) {
		case []byte:
			b.scenario.pulled++
			if len(item) > len(buffer) {
				b.scenario.Fatalf("chunk of %d bytes exceeds the read buffer", len(item))
			}
			return copy(buffer, item), nil
		case abort:
			b.scenario.abort(item.reason)
			<-b.closed
			return 0, errClosed
		case hang:
			if b.whileRead == jsonx.Undefined {
				b.scenario.Error("read one chunk too many")
				return 0, io.EOF
			}
			go b.scenario.abort(b.whileRead)
			<-b.closed
			return 0, errClosed
		}
	}
	b.ended.Store(true)
	return 0, b.err
}

// Close unblocks a pending Read.
func (b *Body) Close() error {
	b.closeOnce.Do(func() {
		if !b.ended.Load() {
			b.cancelled, b.reason = true, jsonx.Undefined
			if cause := context.Cause(b.scenario.Context); cause != nil {
				b.reason = valueOf(cause)
			}
		}
		close(b.closed)
	})
	if b.closeFails {
		return errors.New("cancel failed")
	}
	return nil
}

// CheckObserved compares what the vector states about the use of the body.
func (b *Body) CheckObserved() {
	b.scenario.Helper()
	select {
	case <-b.closed:
	default:
		b.scenario.Error("body was not closed")
	}
	want, _ := b.scenario.Raw.Object("observed")
	b.scenario.Diff("observed pulled", want.Field("pulled"), b.scenario.pulled)
	b.scenario.Diff("observed cancelled", want.Field("cancelled"), b.cancelled)
	if b.cancelled {
		b.scenario.Diff("observed cancelReason", want.Field("cancelReason"), b.reason)
	}
}

// RunOps applies the operations of a vector to a stateful object. Results that
// were recorded as $json are compared at once and others in the end, because
// that is when they were recorded and objects may keep changing.
func RunOps(c *testvec.Case, apply func(method string, args []any) (any, error)) {
	c.Helper()
	ops, _ := c.Raw.Array("ops")
	results, _ := c.Raw.Array("result")
	if ops.Len() == 0 || ops.Len() != results.Len() {
		c.Fatal("invalid vector: ops and result differ in length")
	}
	var atEnd []func()
	for i, op := range ops.All() {
		call := c.Decode(op).(*jsonx.Array).Items()
		method := call[0].(string)
		got, err := apply(method, call[1:])
		if err != nil {
			got = Describe(err)
		}
		compare := func() { c.Diff(fmt.Sprintf("op %d %s", i, method), results.At(i), got) }
		if want, ok := results.At(i).(*jsonx.Object); ok && want.Has("$json") {
			compare()
			continue
		}
		atEnd = append(atEnd, compare)
	}
	for _, compare := range atEnd {
		compare()
	}
}
