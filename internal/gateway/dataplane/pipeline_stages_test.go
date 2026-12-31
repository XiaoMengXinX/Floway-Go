package dataplane

import (
	"context"
	"slices"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestPipelineStagesRouteContracts(t *testing.T) {
	plane := testStagePlane(t)
	var stages []PluginStage
	for _, tc := range []struct {
		anchor string
		needs  pipeline.Spec
	}{
		{"before-read-body", pipeline.Spec{common.InboundHTTPRaw.Required()}},
		{"after-parse", pipeline.Spec{core.Payload.Required()}},
		{"after-routing", pipeline.Spec{common.Candidates.Required()}},
		{"per-attempt", pipeline.Spec{common.Candidate.Required(), core.Upstream.Required()}},
	} {
		step := pipeline.MustStep(pipeline.StepDef{Name: tc.anchor, Request: pipeline.Edge{Needs: tc.needs}, Execute: func(_ context.Context, r pipeline.Record, s *pipeline.StepScope) (pipeline.Record, error) {
			return s.Next(r).Wait()
		}})
		stages = append(stages, PluginStage{ID: "demo:" + tc.anchor, Anchor: tc.anchor, Step: step})
	}
	if changed, failures := plane.PreparePluginStages("demo", stages, true); !changed || len(failures) > 0 {
		t.Fatalf("activation: %v", failures)
	}
	if _, err := plane.RebuildCompiledDataPlane(); err != nil {
		t.Fatal(err)
	}
	for _, stage := range stages {
		stage.Step = nil
		_, failures := plane.PreparePluginStages("demo", []PluginStage{stage}, false)
		var routes []string
		for _, failure := range failures {
			routes = append(routes, failure.Route)
		}
		if !slices.Equal(routes, httpRouteKeys) {
			t.Errorf("%s failures: %v", stage.Anchor, routes)
		}
	}
}

func TestPipelineStagesPublication(t *testing.T) {
	plane := testStagePlane(t)
	base, err := plane.GetCompiledDataPlane()
	if err != nil {
		t.Fatal(err)
	}
	var trace []string
	makeStage := func(id string, order int64) PluginStage {
		return PluginStage{ID: id, Order: order, Routes: []string{"openaiEmbeddings"}, Anchor: "before-read-body", Step: pipeline.MustStep(pipeline.StepDef{Name: id, ShortCircuit: common.InboundHTTPResponse, Execute: func(_ context.Context, r pipeline.Record, s *pipeline.StepScope) (pipeline.Record, error) {
			trace = append(trace, id)
			if id == "a:stop" {
				return common.JSONErrorHTTPResponse(418, "intercepted", nil), nil
			}
			return s.Next(r).Wait()
		}})}
	}
	for id, stages := range map[string][]PluginStage{"a": {makeStage("a:stop", 2), makeStage("a:start", 1)}, "b": {makeStage("b:first", -1)}} {
		if changed, failures := plane.PreparePluginStages(id, stages, true); !changed || len(failures) > 0 {
			t.Fatalf("%s: %v", id, failures)
		}
	}
	if current, _ := plane.GetCompiledDataPlane(); current != base {
		t.Fatal("published before commit")
	}
	if err = plane.CommitPluginStages(); err != nil {
		t.Fatal(err)
	}
	active, err := plane.GetCompiledDataPlane()
	if err != nil {
		t.Fatal(err)
	}
	if !plane.ClearPluginStages("a") || !plane.ClearPluginStages("b") {
		t.Fatal("missing overlay")
	}
	if err = plane.CommitPluginStages(); err != nil {
		t.Fatal(err)
	}
	if current, _ := plane.GetCompiledDataPlane(); current != base {
		t.Fatal("baseline was recompiled")
	}
	h := pipeline.NewHost(t.Context(), pipeline.HostOptions{})
	defer h.Close()
	req := pipeline.NewRecord(common.InboundHTTPURL.Of("http://example.test/v1/embeddings"), common.InboundHTTPMethod.Of("POST"), core.InboundHTTPHeaders.Of(nil), common.InboundHTTPRaw.Of(nil))
	res, err := h.Run(active.HTTPRoutes["openaiEmbeddings"].Entry, req, &common.GatewayServices{}).Wait()
	if err != nil || common.InboundHTTPResponseKey.Get(res).Head.Status != 418 || !slices.Equal(trace, []string{"b:first", "a:start", "a:stop"}) {
		t.Fatalf("trace %v err %v", trace, err)
	}
}

func testStagePlane(t *testing.T) *DataPlane {
	t.Helper()
	targets := map[core.ProtocolOp]*pipeline.Pipeline{}
	for _, op := range core.ProtocolOps {
		targets[op] = upstreamForTest(op, preflightRequest(op))
	}
	old, err := core.Registry.ReplaceAllBuiltinsForTesting([]*core.Registration{{Kind: "demo", Pipelines: targets}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { core.Registry.ReplaceAllBuiltinsForTesting(old) })
	return NewDataPlane(New().graph)
}

func TestPipelineStagesIndependentCompilation(t *testing.T) {
	plane := testStagePlane(t)
	extra := pipeline.NewKey[string]("demo.extra")
	stage := func(id string, edge pipeline.Edge) PluginStage {
		return PluginStage{ID: id, Routes: []string{"openaiEmbeddings"}, Anchor: "after-parse", Step: pipeline.MustStep(pipeline.StepDef{Name: id, Request: edge})}
	}
	provide := stage("a:provide", pipeline.Edge{Provides: pipeline.Spec{extra.Required()}})
	need := stage("b:need", pipeline.Edge{Needs: pipeline.Spec{extra.Required()}})
	if changed, failures := plane.PreparePluginStages("a", []PluginStage{provide}, true); !changed || len(failures) != 0 {
		t.Fatal(failures)
	}
	if _, err := snapshotOf([]PluginStage{provide, need}).compile("openaiEmbeddings", plane.graph.HTTPRoutes["openaiEmbeddings"]); err != nil {
		t.Fatal(err)
	}
	if changed, failures := plane.PreparePluginStages("b", []PluginStage{need}, true); changed || len(failures) != 1 || failures[0].Route != "openaiEmbeddings" {
		t.Fatalf("changed=%v failures=%v", changed, failures)
	}
}
