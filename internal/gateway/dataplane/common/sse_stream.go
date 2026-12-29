package common

import (
	"context"
	"runtime/debug"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

const DownstreamKeepAliveInterval = 15 * time.Second

var defaultKeepAliveFrame = protocol.NewSSECommentFrame("keepalive")

type StreamKeepAliveWaiter struct {
	ctx      context.Context
	interval time.Duration
	timer    *time.Timer
}

func NewStreamKeepAliveWaiter(ctx context.Context, interval ...time.Duration) *StreamKeepAliveWaiter {
	d := DownstreamKeepAliveInterval
	if len(interval) > 0 {
		d = interval[0]
	}
	return &StreamKeepAliveWaiter{ctx: ctx, interval: d}
}

// PendingRead retains its result across ticks, including while the consumer
// is suspended inside yield.
func (w *StreamKeepAliveWaiter) Wait(pending interface{ Done() <-chan struct{} }) string {
	if w.ctx.Err() != nil {
		w.Dispose()
		return "aborted"
	}
	select {
	case <-pending.Done():
		return "step"
	default:
	}
	if w.timer == nil {
		w.timer = time.NewTimer(w.interval)
	} else {
		w.timer.Reset(w.interval)
	}
	select {
	case <-w.ctx.Done():
		w.Dispose()
		return "aborted"
	case <-pending.Done():
		if w.ctx.Err() != nil {
			return "aborted"
		}
		return "step"
	case <-w.timer.C:
		return "keepalive"
	}
}

func (w *StreamKeepAliveWaiter) Dispose() {
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
}

func WithSSEKeepAlive[S pipeline.ProducerScope[S]](scope S, stream pipeline.Stream[protocol.SSEFrame], frame *protocol.SSEFrame, flushOnStart bool) (pipeline.Stream[protocol.SSEFrame], error) {
	if frame == nil {
		frame = &defaultKeepAliveFrame
	}
	return pipeline.NewStream(scope, pipeline.StreamOptions{MoveResources: []pipeline.Resource{stream}}, func(ctx context.Context, producer S, yield pipeline.Yield[protocol.SSEFrame]) error {
		reader, err := stream.Open(producer)
		if err != nil {
			return err
		}
		defer reader.Discard()
		waiter := NewStreamKeepAliveWaiter(ctx)
		defer waiter.Dispose()
		if flushOnStart {
			if ctx.Err() != nil {
				yield.Err(core.AbortedFailure(ctx, nil))
				return nil
			}
			yield.Ok(*frame)
		}
		for {
			pending := reader.Start()
			for {
				switch waiter.Wait(pending) {
				case "keepalive":
					if ctx.Err() == nil {
						yield.Ok(*frame)
					}
					continue
				case "aborted":
					yield.Err(core.AbortedFailure(ctx, nil))
					return nil
				}
				break
			}
			item, ok, err := pending.Wait()
			if err != nil || !ok {
				return err
			}
			yield(item)
			if item.Err != nil {
				return nil
			}
		}
	})
}

type SSEStreamHandlers[T, S any] struct {
	PanicLogMessage string
	OnEvent         func(T, S) ([]protocol.SSEFrame, error)
	OnEOF           func(S) ([]protocol.SSEFrame, error)
	OnError         func(error, S) []protocol.SSEFrame
}

func FrameSSEStream[T any, S gatewayProducer[S]](scope S, stream pipeline.Stream[T], create func(S) SSEStreamHandlers[T, S]) (pipeline.Stream[protocol.SSEFrame], error) {
	return pipeline.NewStream(scope, pipeline.StreamOptions{MoveResources: []pipeline.Resource{stream}}, func(ctx context.Context, producer S, yield pipeline.Yield[protocol.SSEFrame]) (result error) {
		reader, err := stream.Open(producer)
		if err != nil {
			return err
		}
		defer reader.Discard()
		handlers := create(producer)
		emit := func(frames []protocol.SSEFrame) {
			for _, f := range frames {
				yield.Ok(f)
			}
		}
		failed := func(err error, unexpected bool) error {
			if unexpected {
				if ctx.Err() != nil {
					return err
				}
				producer.Log().Error(handlers.PanicLogMessage, err)
			}
			if dump := pipeline.ServicesOf[*GatewayServices](producer).Dump; dump != nil {
				if cause := dump.Failed(err); cause != nil {
					return cause
				}
			}
			emit(handlers.OnError(err, producer))
			return nil
		}
		defer func() {
			if value := recover(); value != nil {
				cause, ok := value.(error)
				if !ok {
					cause = &pipeline.PanicError{Value: value, Stack: debug.Stack()}
				}
				result = failed(cause, true)
			}
		}()
		for item, err := range reader.All() {
			if err != nil {
				return failed(err, true)
			}
			if ctx.Err() != nil {
				yield.Err(core.AbortedFailure(ctx, nil))
				return nil
			}
			if item.Err != nil {
				if reason, ok := streamAbort(item.Err); ok {
					yield.Err(&core.TransportFailure{Kind: core.FailureAborted, Cause: reason})
					return nil
				}
				return failed(OperationStreamErrorToError(item.Err), false)
			}
			frames, err := handlers.OnEvent(item.Value, producer)
			if err != nil {
				return failed(err, true)
			}
			emit(frames)
		}
		if handlers.OnEOF != nil && ctx.Err() == nil {
			frames, err := handlers.OnEOF(producer)
			if err != nil {
				return failed(err, true)
			}
			emit(frames)
		}
		return nil
	})
}
