// Package dataplane compiles and serves the public gateway operations.
package dataplane

import (
	"slices"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

type CompiledUpstreamBranch = common.CompiledUpstreamBranch

func preflightRequest(op core.ProtocolOp) pipeline.Spec {
	switch op {
	case core.OpenAIResponses:
		return common.GatewayTargetRequest.With(core.Action.Required())
	case core.AnthropicMessages, core.AnthropicMessagesCountTokens:
		return common.GatewayTargetRequest.With(core.AnthropicBeta.Required())
	default:
		return common.GatewayTargetRequest
	}
}

// ValidateUpstreamPipelineForDataPlane checks the graph and the boundary
// through which gateway requests enter it, before the kind is registered.
func ValidateUpstreamPipelineForDataPlane(op core.ProtocolOp, p *pipeline.Pipeline) error {
	if _, err := pipeline.Compile(p); err != nil {
		return err
	}
	wrapper, err := pipeline.Compose(pipeline.PipelineDef{
		Name: "gateway:" + op.Slug() + ":preflight", Spaces: []*pipeline.Space{common.GatewaySpace, op.Space()},
		Request: preflightRequest(op), Response: core.OperationResponseSpec, Stages: []pipeline.Stage{p},
	})
	if err != nil {
		return err
	}
	_, err = pipeline.Compile(wrapper)
	return err
}

type branchSpec struct {
	pipeline *pipeline.Pipeline
	keys     []string
}

func buildBranchSpecs() map[core.ProtocolOp]branchSpec {
	specs := make(map[core.ProtocolOp]branchSpec, len(core.ProtocolOps))
	for _, op := range core.ProtocolOps {
		request := core.UpstreamRequest
		switch op {
		case core.OpenAIResponses:
			request = core.UpstreamOpenAIResponsesRequest
		case core.AnthropicMessages, core.AnthropicMessagesCountTokens:
			request = core.UpstreamAnthropicRequest
		}
		request = request.With(core.InboundHTTPHeaders.Required())
		keys := make([]string, len(request))
		for i, slot := range request {
			keys[i] = slot.Key
		}
		p := pipeline.MustCompose(pipeline.PipelineDef{
			Name: "gateway:" + op.Slug() + ":upstream-branch", Spaces: []*pipeline.Space{core.UpstreamSpace, op.Space()},
			Request: request, Response: core.OperationResponseSpec, Stages: []pipeline.Stage{common.NewUpstreamBranchDispatchStage(op)},
		})
		specs[op] = branchSpec{p, keys}
	}
	return specs
}

var upstreamBranches = buildBranchSpecs()

var branchCache = struct {
	sync.Mutex
	version int
	byOp    map[core.ProtocolOp]*CompiledUpstreamBranch
}{version: -1}

func init() { common.SetDynamicUpstreamBranchResolver(GetCompiledUpstreamBranch) }

// GetCompiledUpstreamBranch shares one immutable branch per operation across
// all kinds supported by the current version of the registry.
func GetCompiledUpstreamBranch(op core.ProtocolOp, kind string) (*CompiledUpstreamBranch, error) {
	branchCache.Lock()
	defer branchCache.Unlock()
	for {
		version := core.Registry.Version()
		registration, found := core.Registry.Find(kind)
		if core.Registry.Version() != version {
			continue
		}
		if !found || registration.Pipelines[op] == nil {
			return nil, nil
		}
		if branchCache.version != version {
			branchCache.version = version
			branchCache.byOp = make(map[core.ProtocolOp]*CompiledUpstreamBranch)
		}
		if cached := branchCache.byOp[op]; cached != nil {
			return cached, nil
		}
		spec := upstreamBranches[op]
		compiled, err := pipeline.Compile(spec.pipeline)
		// A plugin overlay can change while the branch factory enumerates targets.
		if core.Registry.Version() != version {
			continue
		}
		if err != nil {
			return nil, err
		}
		branch := &CompiledUpstreamBranch{Pipeline: compiled, RequestKeys: slices.Clone(spec.keys)}
		branchCache.byOp[op] = branch
		return branch, nil
	}
}
