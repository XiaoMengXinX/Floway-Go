package chatcommon

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func runStages(t *testing.T, h *p.Host, req p.Record, response p.Spec, stages ...p.Stage) p.Record {
	t.Helper()
	spec := p.Spec{}
	for key := range req.All() {
		spec = append(spec, p.NewKey[any](key).Required())
	}
	compiled, err := p.Compile(p.MustCompose(p.PipelineDef{Name: "test", Spaces: []*p.Space{common.GatewaySpace}, Request: spec, Response: response, Stages: stages}))
	if err != nil {
		t.Fatal(err)
	}
	settings := &contracts.ClientSettings{}
	settings.StreamItemSerialization.Value = "always"
	services := &common.GatewayServices{Auth: &common.GatewayAuth{ClientSettings: settings, APIKey: &repo.APIKey{ServerSecret: testSecret}}}
	call := h.Run(compiled, req, services)
	t.Cleanup(func() {
		if err := h.Cancel(call); err != nil {
			t.Error(err)
		}
	})
	res, err := call.Wait()
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func reply(r core.OperationResult) p.Record { return p.NewRecord(core.Response.Of(r)) }

type tracker struct{ complete bool }

func (t *tracker) Observe(e *j.Object) {
	if text(e, "type") == "response.completed" {
		t.complete = true
	}
}

func (t *tracker) IsComplete() bool { return t.complete }
func enforce() *p.Step {
	return NewEnforceStreamCompletenessStage(core.OpenAIResponses, EnforceStreamCompletenessOptions[*j.Object]{
		MissingTerminalMessage: "missing", CreateTracker: func() StreamCompletenessTracker[*j.Object] { return &tracker{} },
	})
}

func TestResponseStages(t *testing.T) {
	for _, mode := range []string{"complete", "incomplete", "error", "scalar", "protocol"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			h := host(t, t.Context())
			events := []*j.Object{event("response.output_item.added", 1), event("response.output_item.added", 2), event("response.output_item.done", 1), event("response.output_item.done", 2)}
			var failure error
			if mode == "complete" {
				events = append(events, event("response.completed", 0))
			}
			if mode == "error" {
				failure = errors.New("source")
			}
			req := p.NewRecord()
			var stages []p.Stage
			var needs p.Spec
			if mode != "scalar" {
				needs = p.Spec{core.InboundHTTPHeaders.Required()}
				req = req.With(core.InboundHTTPHeaders.Of(p.Headers{}))
				stages = append(stages, NewSerializeStreamItemsStage(core.OpenAIResponses))
			}
			stages = append(stages, enforce(), p.MustTerminal(p.TerminalDef{Name: "mock", Request: needs, Response: common.GatewayCoreResponse,
				Execute: func(_ context.Context, _ p.Record, scope *p.StageScope) (p.Record, error) {
					head := core.ResponseHead{Status: 206}
					if mode == "scalar" {
						return reply(core.OperationOK(head, "a")), nil
					}
					if mode == "protocol" {
						return reply(core.ProtocolErrorResult(400, j.NewObject(), nil)), nil
					}
					s, err := source(scope, events, failure)
					return reply(core.OperationOK(head, s)), err
				}}))
			r := core.Response.Get(runStages(t, h, req, common.GatewayCoreResponse, stages...))
			if mode == "protocol" {
				if r.OK() || core.OperationErrorOf(r).Head.Status != 400 {
					t.Fatal(r)
				}
				return
			}
			if !r.OK() || r.Value.Head.Status != 206 {
				t.Fatal(r)
			}
			if mode == "scalar" {
				if r.Value.Body != "a" {
					t.Fatal(r)
				}
				return
			}
			s, _ := p.AsStream[*j.Object](r.Value.Body)
			out, err := collect(t, h, s)
			if len(out) != len(events) || out[1].Field("type") != "response.output_item.done" {
				t.Fatal(out, err)
			}
			for i, e := range out {
				if e.Field("sequence_number") != j.Int(int64(i)) {
					t.Fatal(i, e)
				}
			}
			if mode == "incomplete" {
				e, ok := errors.AsType[*protocol.StreamError](err)
				if !ok || e.Kind != protocol.StreamIncomplete || e.Message != "missing" {
					t.Fatal(err)
				}
			} else if err != failure {
				t.Fatal(err)
			}
		})
	}
}

func TestCompletenessCancellation(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancelCause(t.Context())
		defer cancel(nil)
		h := host(t, ctx)
		tail := p.MustTerminal(p.TerminalDef{Name: "mock", Response: common.GatewayCoreResponse,
			Execute: func(_ context.Context, _ p.Record, scope *p.StageScope) (p.Record, error) {
				stream, err := p.NewStream(scope, p.StreamOptions{}, func(ctx context.Context, _ *p.StageScope, y p.Yield[*j.Object]) error { <-ctx.Done(); return nil })
				return reply(core.OperationOK(core.ResponseHead{}, stream)), err
			}})
		r := core.Response.Get(runStages(t, h, p.Record{}, common.GatewayCoreResponse, enforce(), tail))
		s, _ := p.AsStream[*j.Object](r.Value.Body)
		reader, err := s.Open(h)
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Discard()
		pending := reader.Start()
		synctest.Wait()
		cause := errors.New("disconnected")
		cancel(cause)
		item, ok, err := pending.Wait()
		if err != nil || !ok || !errors.Is(item.Err, cause) {
			t.Fatal(item, ok, err)
		}
	})
}

func TestAffinityStages(t *testing.T) {
	for _, reject := range []bool{false, true} {
		t.Run(map[bool]string{true: "reject", false: "accept"}[reject], func(t *testing.T) {
			t.Parallel()
			h := host(t, t.Context())
			cand := candidate("u", "m", "k")
			payload := j.NewObject()
			req := p.NewRecord(common.Candidates.Of([]catalog.ModelCandidate{cand}), core.ObjectPayload.Of(payload), core.Upstream.Of(cand.Upstream), core.RequestModel.Of(cand.Model))
			unwrap := NewUnwrapAffinityStage(core.AnthropicMessages, UnwrapAffinityOptions{
				Unwrap: func(o *j.Object, s *p.StageScope) (AffinityUnwrapResult, error) {
					if o != payload || s.Context().Err() != nil {
						t.Error("incorrect unwrap input")
					}
					a := AcceptAllAffinityAnalysis
					if reject {
						other := candidate("u2", "m2", "k2")
						a = DefineAffinityAnalysis([]AffinityIdentity{NewAffinityIdentity(other.Upstream, other.Model, nil)}, func(catalog.ModelCandidate) CandidateAffinityRanking {
							return CandidateAffinityRanking{Kind: "rejected"}
						})
					}
					return AffinityUnwrapResult{WithOpaqueBlobAffinity(o, OpaqueBlobAffinitySlots{}), a}, nil
				},
				RoutingUnavailableError: func(msg string) core.OperationResult {
					return core.ProtocolErrorResult(503, j.NewObject(j.M("message", msg)), nil)
				},
			})
			project := NewProjectAffinityIngressStage(core.AnthropicMessages, ProjectAffinityIngressOptions{Project: func(o, id *j.Object) (*j.Object, error) {
				if !HasOpaqueBlobAffinity(o) || text(id, "key") != "k" {
					t.Error("incorrect projection")
				}
				out := StripOpaqueBlobAffinity(o)
				out.Set("projected", true)
				return out, nil
			}})
			tail := p.MustTerminal(p.TerminalDef{Name: "mock", Request: core.UpstreamRequest.With(common.Candidates.Required()), Response: common.GatewayCoreResponse,
				Execute: func(_ context.Context, r p.Record, _ *p.StageScope) (p.Record, error) {
					if reject || core.ObjectPayload.Get(r).Field("projected") != true || len(common.Candidates.Get(r)) != 1 {
						t.Error("unexpected projected request")
					}
					return reply(core.OperationOK(core.ResponseHead{}, nil)), nil
				}})
			r := core.Response.Get(runStages(t, h, req, common.GatewayCoreResponse, unwrap, project, tail))
			if reject == r.OK() || payload.Len() != 0 || HasOpaqueBlobAffinity(payload) {
				t.Fatal(r)
			}
			if reject && core.OperationErrorOf(r).Head.Status != 503 {
				t.Fatal(r)
			}
		})
	}
}
