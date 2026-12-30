package common

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

var clientDisconnectDrainTimeout atomic.Int64

func init() { clientDisconnectDrainTimeout.Store(int64(10 * time.Minute)) }

func SetClientDisconnectDrainTimeoutForTesting(timeout time.Duration) time.Duration {
	return time.Duration(clientDisconnectDrainTimeout.Swap(int64(timeout)))
}

type attemptSet struct {
	active   sync.Map
	retained atomic.Bool
}

// Retained synchronizes cancellation with host teardown before closing the socket.
func (s *GatewayServices) Retained() bool {
	if s.attempts == nil {
		return false
	}
	s.attempts.active.Range(func(k, _ any) bool {
		k.(*core.AttemptRetentionController).Retained()
		return true
	})
	return s.attempts.retained.Load()
}

type retainedAttempt struct {
	*core.AttemptRetentionController
	attempts    *attemptSet
	dump        *dump.DumpAccumulator
	upstream    string
	closeSocket func()
}

func (a *retainedAttempt) finish() {
	a.Dispose()
	if a.attempts != nil {
		a.attempts.active.Delete(a.AttemptRetentionController)
	}
	if a.closeSocket != nil {
		a.closeSocket()
	}
}

func (a *retainedAttempt) failed(err error) {
	if a.dump != nil {
		_ = a.dump.Failed(err)
	}
}

func (a *retainedAttempt) record(r core.OperationResult) {
	if a.dump == nil {
		return
	}
	if r.OK() {
		a.dump.SetUpstream(a.upstream)
		return
	}
	e := core.OperationErrorOf(r)
	switch e.Kind {
	case core.FailureAborted:
	case core.FailureTransport:
		a.dump.SetUpstream(a.upstream)
		a.failed(e.Cause)
	default:
		a.dump.Error("upstream", a.upstream)
	}
}

func NewRetainAttemptStage(op core.ProtocolOp) *p.Step {
	response := GatewayCoreResponse
	if op == core.AlphaSearch {
		response = core.OperationResponseSpec
	}
	return p.MustStep(p.StepDef{Name: "gateway:" + op.Slug() + ":retain-attempt",
		Request:  p.Edge{Needs: p.Spec{core.RequestModel.Required(), core.Upstream.Required()}},
		Response: p.Edge{Needs: response, Provides: response}, ShortCircuit: response,
		Services: p.ServiceSpec{Provides: p.Service()},
		Execute:  retainAttempt})
}

func retainAttempt(ctx context.Context, req p.Record, s *p.StepScope) (p.Record, error) {
	opts, _ := core.RequestModel.Get(req).Object("options")
	if opts.Field("onClientDisconnect") != "complete" {
		return s.Next(req).Wait()
	}
	aborted := func() p.Record { return p.NewRecord(core.Response.Of(core.AbortedErrorResult(ctx, nil))) }
	if ctx.Err() != nil {
		return aborted(), nil
	}
	services := p.ServicesOf[*GatewayServices](s)
	a := &retainedAttempt{attempts: services.attempts, dump: services.Dump, upstream: core.Upstream.Get(req).ID}
	a.AttemptRetentionController = core.NewAttemptRetentionController(ctx, services.ClientSignal, time.Duration(clientDisconnectDrainTimeout.Load()), func() {
		if a.dump != nil {
			a.dump.MarkClientDisconnected()
		}
		if services.OnRetained != nil {
			a.closeSocket = services.OnRetained()
		}
		if services.attempts != nil {
			services.attempts.retained.Store(true)
		}
	}, a.failed)
	if services.attempts != nil {
		services.attempts.active.Store(a.AttemptRetentionController, true)
	}
	transferred := false
	defer func() {
		if !transferred {
			a.finish()
		}
	}()
	call := s.NextWithOptions(req, p.CallOptions{Signal: a.Signal(), Services: map[string]any{"AttemptRetention": a.AttemptRetentionController}})
	select {
	case <-call.Done():
		res, err := call.Wait()
		if err != nil {
			return p.Record{}, err
		}
		r := core.Response.Get(res)
		body, stream := p.AsStream[any](r.Value.Body)
		if ctx.Err() == nil {
			if !r.OK() || !stream {
				return res, nil
			}
			wrapped, err := a.wrap(s, call, body)
			if err != nil {
				return p.Record{}, err
			}
			transferred = true
			return res.With(core.Response.Of(core.OperationOK(r.Value.Head, wrapped))), nil
		}
		if a.Retained() && (!r.OK() || !stream) {
			a.record(r)
			return aborted(), s.Cancel(call)
		}
	case <-ctx.Done():
	}
	if !a.Retained() {
		return aborted(), s.Cancel(call)
	}
	err := s.DetachWithOptions(p.DetachOptions{MoveCalls: []*p.Call{call}}, func(_ context.Context, _ any, _ *p.Logger, w *p.DetachedScope) error {
		defer a.finish()
		defer w.Cancel(call)
		res, err := call.Wait()
		if err != nil {
			a.failed(err)
			return err
		}
		r := core.Response.Get(res)
		a.record(r)
		if body, ok := p.AsStream[any](r.Value.Body); r.OK() && ok {
			return a.drain(w, body)
		}
		return nil
	})
	transferred = err == nil
	return aborted(), err
}

func (a *retainedAttempt) drain(owner p.Holder, body p.Stream[any]) error {
	reader, err := body.Open(owner)
	if err != nil {
		a.failed(err)
		return err
	}
	defer reader.Discard()
	return a.readTail(reader, nil)
}

func (a *retainedAttempt) readTail(reader *p.Reader[any], pending *p.PendingRead[any]) error {
	for {
		if pending == nil {
			pending = reader.Start()
		}
		item, ok, err := pending.Wait()
		if err != nil {
			a.failed(err)
			return err
		}
		if !ok {
			return nil
		}
		if item.Err != nil {
			if !IsAbortedOperationStreamError(item.Err) && a.Signal().Err() == nil {
				a.failed(OperationStreamErrorToError(item.Err))
			}
			return nil
		}
		pending = nil
	}
}

func (a *retainedAttempt) wrap(s *p.StepScope, call *p.Call, body p.Stream[any]) (p.Stream[any], error) {
	return p.NewStream(&s.StageScope, p.StreamOptions{MoveCalls: []*p.Call{call}, OnDisposeUnopenedScope: func(owner *p.Scope) error {
		defer a.finish()
		if a.Retained() {
			return a.drain(owner, body)
		}
		a.Abort(p.ErrAborted)
		return nil
	}}, func(ctx context.Context, owner *p.StageScope, yield p.Yield[any]) error {
		defer a.finish()
		defer owner.Cancel(call)
		reader, err := body.Open(owner)
		if err != nil {
			return err
		}
		defer reader.Discard()
		for {
			var pending *p.PendingRead[any]
			if ctx.Err() == nil {
				pending = reader.Start()
				select {
				case <-ctx.Done():
				case <-pending.Done():
				}
			}
			if ctx.Err() != nil {
				yield.Err(protocol.AbortedStreamError(ctx))
				if a.Retained() {
					return a.readTail(reader, pending)
				}
				return nil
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
