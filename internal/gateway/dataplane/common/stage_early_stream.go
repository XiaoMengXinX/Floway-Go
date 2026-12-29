package common

import (
	"context"
	"fmt"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

const EarlyStreamGracePeriod = 5 * time.Second

type EarlyStreamOptions[T any] struct {
	ToErrorEvent func(*core.OperationError) T
}

type callOutcome int

const (
	callSettled callOutcome = iota
	callAborted
	graceExpired
)

// A nil deadline waits for the same call after the SSE headers have been sent.
func waitForCall(ctx context.Context, call *pipeline.Call, deadline <-chan time.Time) callOutcome {
	if ctx.Err() != nil {
		return callAborted
	}
	select {
	case <-ctx.Done():
		return callAborted
	case <-call.Done():
		return callSettled
	case <-deadline:
		return graceExpired
	}
}

func earlyStreamProducer[T any](op core.ProtocolOp, options EarlyStreamOptions[T], key pipeline.Key[core.OperationResult], call *pipeline.Call) pipeline.Producer[T, *pipeline.StageScope] {
	return func(ctx context.Context, p *pipeline.StageScope, yield pipeline.Yield[T]) (resultErr error) {
		defer func() {
			if err := p.Cancel(call); err != nil {
				resultErr = err
			}
		}()
		if waitForCall(ctx, call, nil) == callAborted {
			yield.Err(protocol.AbortedStreamError(ctx))
			return nil
		}
		res, err := call.Wait()
		if err != nil {
			if ctx.Err() == nil {
				return err
			}
			yield.Err(protocol.AbortedStreamError(ctx))
			return nil
		}
		result := key.Get(res)
		if !result.OK() {
			e := core.OperationErrorOf(result)
			switch {
			case e.Kind == core.FailureAborted:
				yield.Err(&protocol.StreamError{Kind: protocol.StreamAborted, Cause: e.Cause})
			case ctx.Err() != nil:
				yield.Err(protocol.AbortedStreamError(ctx))
			case e.Kind == core.FailureTransport:
				yield.Err(protocol.TransportStreamError(&core.TransportFailure{Kind: core.FailureTransport, Cause: e.Cause}))
			default:
				yield.Ok(options.ToErrorEvent(e))
			}
			return nil
		}
		body, ok := pipeline.AsStream[T](result.Value.Body)
		if !ok {
			return fmt.Errorf("Expected streaming response after early-stream commit for %s", op)
		}
		reader, err := body.Open(p)
		if err != nil {
			return err
		}
		defer func() {
			if err := reader.Discard(); err != nil {
				resultErr = err
			}
		}()
		for item, err := range reader.All() {
			if err != nil {
				return err
			}
			yield(item)
			if item.Err != nil {
				return nil
			}
		}
		return nil
	}
}

func newEarlyStreamStage[T any](op core.ProtocolOp, options EarlyStreamOptions[T], key pipeline.Key[core.OperationResult], consumeStream bool) *pipeline.Step {
	request := pipeline.Edge{Needs: pipeline.Spec{Stream.Required()}}
	if consumeStream {
		request.Consumes = pipeline.Keys{Stream}
	}
	provides := pipeline.Spec{key.Required(), InboundHTTPEarlyStreamCommitted.Optional()}
	return pipeline.MustStep(pipeline.StepDef{
		Name:         "gateway:" + op.Slug() + ":early-stream",
		Request:      request,
		Response:     pipeline.Edge{Needs: pipeline.Spec{key.Required()}, Consumes: pipeline.Keys{key}, Provides: provides},
		ShortCircuit: provides,
		Execute: func(ctx context.Context, req pipeline.Record, scope *pipeline.StepScope) (pipeline.Record, error) {
			wantsStream := Stream.Get(req)
			if consumeStream {
				req = req.Without(Stream)
			}
			call := scope.Next(req)
			if !wantsStream || !pipeline.ServicesOf[*GatewayServices](scope).Auth.ClientSettings.EarlyStreamResponse.ByProtocol[contracts.StreamingHTTPProtocol(op)].Value {
				return call.Wait()
			}
			timer := time.NewTimer(EarlyStreamGracePeriod)
			defer timer.Stop()
			switch waitForCall(ctx, call, timer.C) {
			case callSettled:
				return call.Wait()
			case callAborted:
				if err := scope.Cancel(call); err != nil {
					return pipeline.Record{}, err
				}
				return pipeline.NewRecord(key.Of(core.AbortedErrorResult(ctx, nil))), nil
			}
			stream, err := pipeline.NewStream(&scope.StageScope, pipeline.StreamOptions{MoveCalls: []*pipeline.Call{call}}, earlyStreamProducer(op, options, key, call))
			if err != nil {
				return pipeline.Record{}, err
			}
			early := core.OperationOK(core.ResponseHead{Status: 200, Headers: pipeline.Headers{}}, stream)
			return pipeline.NewRecord(key.Of(early), InboundHTTPEarlyStreamCommitted.Of(true)), nil
		},
	})
}

func NewEarlyStreamStage[T any](op core.ProtocolOp, options EarlyStreamOptions[T]) *pipeline.Step {
	return newEarlyStreamStage(op, options, core.Response, true)
}

func NewInboundEarlyStreamStage[T any](op core.ProtocolOp, options EarlyStreamOptions[T]) *pipeline.Step {
	return newEarlyStreamStage(op, options, InboundResponse, false)
}
