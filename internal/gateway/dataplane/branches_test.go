package dataplane

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func upstreamForTest(op core.ProtocolOp, request pipeline.Spec) *pipeline.Pipeline {
	return pipeline.MustCompose(pipeline.PipelineDef{
		Name: "test:" + op.Slug(), Spaces: []*pipeline.Space{core.UpstreamSpace, op.Space()}, Request: request, Response: core.OperationResponseSpec,
		Stages: []pipeline.Stage{pipeline.MustTerminal(pipeline.TerminalDef{
			Name: "serve", Request: request, Response: core.OperationResponseSpec,
			Execute: func(context.Context, pipeline.Record, *pipeline.StageScope) (pipeline.Record, error) {
				return pipeline.NewRecord(core.Response.Of(core.OperationOK(core.ResponseHead{Status: 200}, "hello"))), nil
			},
		})},
	})
}

func TestBranchContracts(t *testing.T) {
	for _, op := range core.ProtocolOps {
		t.Run(op.Slug(), func(t *testing.T) {
			spec := upstreamBranches[op]
			keys := []string{"upstream", "model", "payload"}
			switch op {
			case core.AnthropicMessages, core.AnthropicMessagesCountTokens:
				keys = append(keys, "anthropicBeta")
			case core.OpenAIResponses:
				keys = append(keys, "action")
			}
			keys = append(keys, "inbound.http.headers")
			if !slices.Equal(keys, spec.keys) {
				t.Fatalf("keys %q, want %q", spec.keys, keys)
			}
			if err := ValidateUpstreamPipelineForDataPlane(op, upstreamForTest(op, preflightRequest(op))); err != nil {
				t.Fatal(err)
			}
		})
	}
	bad := upstreamForTest(core.OpenAIChatCompletions, core.UpstreamRequest.With(core.Action.Required()))
	if err := ValidateUpstreamPipelineForDataPlane(core.OpenAIChatCompletions, bad); err == nil || !strings.Contains(err.Error(), "action") {
		t.Fatalf("missing boundary check: %v", err)
	}
}

func TestBranchRequestKeysIsolated(t *testing.T) {
	op := core.OpenAIResponses
	targets := map[core.ProtocolOp]*pipeline.Pipeline{op: upstreamForTest(op, core.UpstreamOpenAIResponsesRequest)}
	reg := func(kind string) *core.Registration { return &core.Registration{Kind: kind, Pipelines: targets} }
	old, err := core.Registry.ReplaceAllBuiltinsForTesting([]*core.Registration{reg("first")})
	if err != nil {
		t.Fatal(err)
	}
	defer core.Registry.ReplaceAllBuiltinsForTesting(old)
	branch, err := GetCompiledUpstreamBranch(op, "first")
	if err != nil || branch == nil {
		t.Fatalf("compile %v %v", branch, err)
	}
	if len(branch.RequestKeys) == 0 || branch.RequestKeys[0] != "upstream" {
		t.Fatalf("requestKeys %q", branch.RequestKeys)
	}
	branch.RequestKeys[0] = "X"
	if upstreamBranches[op].keys[0] != "upstream" {
		t.Fatalf("branch keys share spec storage: %q", upstreamBranches[op].keys)
	}
	(&DataPlane{}).ResetCompiledDataPlaneForTesting()
	rebuilt, err := GetCompiledUpstreamBranch(op, "first")
	if err != nil || rebuilt == nil {
		t.Fatalf("recompile %v %v", rebuilt, err)
	}
	if len(rebuilt.RequestKeys) == 0 || rebuilt.RequestKeys[0] != "upstream" {
		t.Fatalf("requestKeys kept mutation: %q", rebuilt.RequestKeys)
	}
}

func TestCompiledBranchCache(t *testing.T) {
	op := core.OpenAIResponses
	targets := map[core.ProtocolOp]*pipeline.Pipeline{op: upstreamForTest(op, core.UpstreamOpenAIResponsesRequest)}
	reg := func(kind string) *core.Registration { return &core.Registration{Kind: kind, Pipelines: targets} }
	old, err := core.Registry.ReplaceAllBuiltinsForTesting([]*core.Registration{reg("first"), reg("second")})
	if err != nil {
		t.Fatal(err)
	}
	defer core.Registry.ReplaceAllBuiltinsForTesting(old)
	first, err := GetCompiledUpstreamBranch(op, "first")
	if err != nil || first == nil {
		t.Fatalf("compile %v %v", first, err)
	}
	if missing, err := GetCompiledUpstreamBranch(core.OpenAICompletions, "first"); err != nil || missing != nil {
		t.Fatalf("unexpected match %v %v", missing, err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			same, err := GetCompiledUpstreamBranch(op, "second")
			if err != nil || first != same {
				t.Errorf("cache miss %v %v", same, err)
			}
		})
	}
	wg.Wait()
	if _, err := core.Registry.SetPluginOverlay("plugin", []*core.Registration{reg("extra")}); err != nil {
		t.Fatal(err)
	}
	defer core.Registry.ClearPluginOverlay("plugin")
	next, err := GetCompiledUpstreamBranch(op, "extra")
	if err != nil || next == nil || next == first {
		t.Fatalf("stale cache %v %v", next, err)
	}
}
