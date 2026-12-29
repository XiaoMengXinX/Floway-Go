package common

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

type CompiledUpstreamBranch struct {
	Pipeline    *pipeline.Compiled
	RequestKeys []string
}

type DynamicUpstreamBranchResolver func(core.ProtocolOp, string) (*CompiledUpstreamBranch, error)
type UpstreamDispatchTestHandler func(context.Context, pipeline.Record, *pipeline.BranchScope) (pipeline.Record, error)
type UpstreamDispatchTestOverrides map[string]map[core.ProtocolOp]UpstreamDispatchTestHandler

var (
	dispatchMu            sync.RWMutex
	testOverrides         UpstreamDispatchTestOverrides
	dynamicBranchResolver DynamicUpstreamBranchResolver
)

func SetDispatchUpstreamOverridesForTesting(overrides UpstreamDispatchTestOverrides) UpstreamDispatchTestOverrides {
	dispatchMu.Lock()
	defer dispatchMu.Unlock()
	previous := testOverrides
	testOverrides = overrides
	return previous
}

func SetDynamicUpstreamBranchResolver(resolver DynamicUpstreamBranchResolver) {
	dispatchMu.Lock()
	defer dispatchMu.Unlock()
	dynamicBranchResolver = resolver
}

func buildUpstreamTargetsForOp(op core.ProtocolOp) pipeline.Targets {
	registrations := core.Registry.List()
	if len(registrations) == 0 {
		panic(fmt.Errorf("upstreamRegistry is empty when composing dispatch-upstream for \"%s\"", op))
	}
	targets := make(pipeline.Targets, 0, len(registrations))
	for _, r := range registrations {
		if target := r.Pipelines[op]; target != nil {
			targets = append(targets, pipeline.BranchTarget{Key: r.Kind, Pipeline: target})
		}
	}
	return targets
}

func dispatchBranch(op core.ProtocolOp, suffix string, execute func(context.Context, pipeline.Record, *pipeline.BranchScope) (pipeline.Record, error)) *pipeline.BoundBranch {
	return pipeline.MustBranch(pipeline.BranchDef{
		Name:         "gateway:" + op.Slug() + ":" + suffix,
		Request:      core.UpstreamRequest.With(core.InboundHTTPHeaders.Required()),
		ShortCircuit: core.OperationResponseSpec,
		Dynamic:      &pipeline.BranchEdge{},
		Execute:      execute,
	}).MustBindFactory(func() pipeline.Targets { return buildUpstreamTargetsForOp(op) })
}

func NewUpstreamBranchDispatchStage(op core.ProtocolOp) *pipeline.BoundBranch {
	return dispatchBranch(op, "upstream-branch-dispatch", func(_ context.Context, req pipeline.Record, scope *pipeline.BranchScope) (pipeline.Record, error) {
		kind := core.Upstream.Get(req).Kind
		if !scope.HasTarget(kind) {
			return pipeline.Record{}, fmt.Errorf("Compiled upstream branch missing kind \"%s\" for \"%s\"", kind, op)
		}
		return scope.To(kind, req).Wait()
	})
}

func projectBranchRequest(req pipeline.Record, keys []string) pipeline.Record {
	fields := make([]pipeline.Field, 0, len(keys))
	for _, key := range keys {
		if v, ok := req.Get(key); ok {
			fields = append(fields, pipeline.F(key, v))
		}
	}
	return pipeline.NewRecord(fields...)
}

// The activation callback can return while the child still owns a live stream.
func holdBranchStream(scope *pipeline.StageScope, call *pipeline.Call, body pipeline.Stream[any]) (pipeline.Stream[any], error) {
	return pipeline.NewStream(scope, pipeline.StreamOptions{MoveCalls: []*pipeline.Call{call}}, func(_ context.Context, p *pipeline.StageScope, yield pipeline.Yield[any]) (resultErr error) {
		reader, err := body.Open(p)
		if err != nil {
			return err
		}
		defer func() {
			if err := p.Cancel(call); err != nil {
				resultErr = err
			} else if err := reader.Discard(); err != nil {
				resultErr = err
			}
		}()
		for item, err := range reader.All() {
			if err != nil {
				return err
			}
			yield(item)
		}
		return nil
	})
}

type DispatchUpstreamOptions struct {
	UnsupportedUpstreamError func(string) core.OperationResult
}

func NewDispatchUpstreamStage(op core.ProtocolOp, options DispatchUpstreamOptions) *pipeline.BoundBranch {
	return dispatchBranch(op, "dispatch-upstream", func(ctx context.Context, req pipeline.Record, scope *pipeline.BranchScope) (pipeline.Record, error) {
		services := pipeline.ServicesOf[*GatewayServices](scope)
		u := core.Upstream.Get(req)
		unsupported := func() pipeline.Record {
			return pipeline.NewRecord(core.Response.Of(options.UnsupportedUpstreamError(u.Kind)))
		}
		evict := func() error {
			if f := services.EvictMismatchedOutboundWebSocket; f != nil {
				return f(OutboundWebSocketDispatchTarget{UpstreamID: u.ID, UpstreamVersion: u.Version, Op: op})
			}
			return nil
		}
		mark := func(res pipeline.Record) {
			if !core.Response.Get(res).OK() && services.Dump != nil {
				services.Dump.MarkUpstreamAttemptError(u.ID)
			}
		}
		dispatchMu.RLock()
		overrides := testOverrides
		dispatchMu.RUnlock()
		if overrides != nil || services.WithUpstreamKind == nil {
			handler := overrides[u.Kind][op]
			if overrides == nil && scope.HasTarget(u.Kind) {
				handler = func(_ context.Context, req pipeline.Record, scope *pipeline.BranchScope) (pipeline.Record, error) {
					return scope.To(u.Kind, req).Wait()
				}
			}
			if handler == nil {
				return unsupported(), nil
			}
			if err := evict(); err != nil {
				return pipeline.Record{}, err
			}
			res, err := handler(ctx, req, scope)
			if err == nil {
				mark(res)
			}
			return res, err
		}
		var res pipeline.Record
		err := services.WithUpstreamKind(ctx, u.Kind, func(context.Context) error {
			dispatchMu.RLock()
			resolve := dynamicBranchResolver
			dispatchMu.RUnlock()
			if resolve == nil {
				return errors.New("Dynamic upstream branch resolver not initialized")
			}
			branch, err := resolve(op, u.Kind)
			if err != nil {
				return err
			}
			if branch == nil {
				res = unsupported()
				return nil
			}
			if err := evict(); err != nil {
				return err
			}
			call := scope.Run(branch.Pipeline, projectBranchRequest(req, branch.RequestKeys), services)
			res, err = call.Wait()
			if err != nil {
				if cancelErr := scope.Cancel(call); cancelErr != nil {
					return cancelErr
				}
				return err
			}
			mark(res)
			result := core.Response.Get(res)
			body, streaming := pipeline.AsStream[any](result.Value.Body)
			if !result.OK() || !streaming {
				return scope.Cancel(call)
			}
			wrapped, err := holdBranchStream(&scope.StageScope, call, body)
			if err != nil {
				return err
			}
			res = res.With(core.Response.Of(core.OperationOK(result.Value.Head, wrapped)))
			return nil
		})
		return res, err
	})
}
