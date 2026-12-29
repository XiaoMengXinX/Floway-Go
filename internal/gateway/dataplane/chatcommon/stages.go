package chatcommon

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type StreamCompletenessTracker[T any] interface {
	Observe(T)
	IsComplete() bool
}

type EnforceStreamCompletenessOptions[T any] struct {
	Name                   *string
	MissingTerminalMessage string
	CreateTracker          func() StreamCompletenessTracker[T]
}

func stageName(op core.ProtocolOp, name *string, suffix string) string {
	if name != nil {
		return *name
	}
	return "gateway:" + op.Slug() + ":" + suffix
}

var responseEdge = p.Edge{Needs: common.GatewayCoreResponse, Provides: common.GatewayCoreResponse}

func NewEnforceStreamCompletenessStage[T any](op core.ProtocolOp, o EnforceStreamCompletenessOptions[T]) *p.Step {
	return p.MustStep(p.StepDef{Name: stageName(op, o.Name, "enforce-stream-completeness"), Response: responseEdge,
		Execute: func(_ context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
			res, err := scope.Next(req).Wait()
			if err != nil {
				return p.Record{}, err
			}
			r := core.Response.Get(res)
			if !r.OK() {
				return res, nil
			}
			stream, ok := p.AsStream[T](r.Value.Body)
			if !ok {
				return res, nil
			}
			wrapped, err := p.NewStream(&scope.StageScope, p.StreamOptions{MoveResources: []p.Resource{stream}}, func(ctx context.Context, producer *p.StageScope, yield p.Yield[T]) error {
				reader, err := stream.Open(producer)
				if err != nil {
					return err
				}
				defer reader.Discard()
				tracker := o.CreateTracker()
				for item, err := range reader.All() {
					if err != nil {
						return err
					}
					if item.Err != nil {
						yield(item)
						return nil
					}
					tracker.Observe(item.Value)
					yield(item)
				}
				if !tracker.IsComplete() {
					if ctx.Err() != nil {
						yield.Err(protocol.AbortedStreamError(ctx))
					} else {
						yield.Err(&protocol.StreamError{Kind: protocol.StreamIncomplete, Message: o.MissingTerminalMessage})
					}
				}
				return nil
			})
			if err != nil {
				return p.Record{}, err
			}
			return res.With(core.Response.Of(core.OperationOK(r.Value.Head, wrapped))), nil
		}})
}

type ProjectAffinityIngressOptions struct {
	Name    *string
	Project func(*j.Object, shared.OpaqueBlobIdentity) (*j.Object, error)
}

func NewProjectAffinityIngressStage(op core.ProtocolOp, o ProjectAffinityIngressOptions) *p.Step {
	return p.MustStep(p.StepDef{Name: stageName(op, o.Name, "project-affinity-ingress"),
		Request: p.Edge{Needs: core.UpstreamRequest, Provides: p.Spec{core.Payload.Required()}},
		Execute: func(_ context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
			target := TargetCompatibilityIdentity(core.Upstream.Get(req), core.RequestModel.Get(req))
			original := core.ObjectPayload.Get(req)
			payload, err := o.Project(original, target)
			if err != nil {
				return p.Record{}, err
			}
			if payload != original {
				req = req.With(core.ObjectPayload.Of(payload))
			}
			return scope.Next(req).Wait()
		}})
}

func NewSerializeStreamItemsStage(op core.ProtocolOp) *p.Step {
	return p.MustStep(p.StepDef{Name: stageName(op, nil, "serialize-stream-items"),
		Request: p.Edge{Needs: p.Spec{core.InboundHTTPHeaders.Required()}}, Response: responseEdge,
		Execute: func(_ context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
			ua, _, err := core.InboundHTTPHeaders.Get(req).Get("user-agent")
			if err != nil {
				return p.Record{}, err
			}
			mode := p.ServicesOf[*common.GatewayServices](scope).Auth.ClientSettings.StreamItemSerialization.Value
			call := scope.Next(req)
			if !ShouldSerializeStreamItems(mode, op, &ua) {
				return call.Wait()
			}
			return finishSerializeStreamItems(call, &scope.StageScope, op)
		}})
}

func finishSerializeStreamItems(call *p.Call, scope *p.StageScope, op core.ProtocolOp) (p.Record, error) {
	res, err := call.Wait()
	if err != nil {
		return p.Record{}, err
	}
	r := core.Response.Get(res)
	if !r.OK() {
		return res, nil
	}
	source, _ := p.AsStream[*j.Object](r.Value.Body)
	out, err := serializeStreamItems(scope, source, op)
	if err != nil {
		return p.Record{}, err
	}
	return res.With(core.Response.Of(core.OperationOK(r.Value.Head, out))), nil
}

type AffinityUnwrapResult struct {
	Payload  *j.Object
	Analysis *AffinityCandidateAnalysis
}

type UnwrapAffinityOptions struct {
	Name                    *string
	Unwrap                  func(*j.Object, *p.StageScope) (AffinityUnwrapResult, error)
	RoutingUnavailableError func(string) core.OperationResult
}

func NewUnwrapAffinityStage(op core.ProtocolOp, o UnwrapAffinityOptions) *p.Step {
	fields := p.Spec{common.Candidates.Required(), core.Payload.Required()}
	return p.MustStep(p.StepDef{Name: stageName(op, o.Name, "unwrap-affinity"),
		Request: p.Edge{Needs: fields, Provides: fields}, ShortCircuit: common.GatewayCoreResponse,
		Execute: func(_ context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
			unwrapped, err := o.Unwrap(core.ObjectPayload.Get(req), &scope.StageScope)
			if err != nil {
				return p.Record{}, err
			}
			candidates, message, err := SelectAffinityCandidates(common.Candidates.Get(req), unwrapped.Analysis)
			if err != nil {
				return p.Record{}, err
			}
			if message != "" {
				if dump := p.ServicesOf[*common.GatewayServices](scope).Dump; dump != nil {
					dump.Error("gateway")
				}
				return p.NewRecord(core.Response.Of(o.RoutingUnavailableError(message))), nil
			}
			return scope.Next(req.With(common.Candidates.Of(candidates), core.ObjectPayload.Of(unwrapped.Payload))).Wait()
		}})
}
