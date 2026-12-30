// Package imagecommon provides image targets and translation for Images and Gemini routes.
package imagecommon

import (
	"errors"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiimages"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

var (
	ImageGenerationTargetPreference = []core.ProtocolOp{core.OpenAIImagesGenerations, core.GeminiGenerateContent}
	ImageEditTargetPreference       = []core.ProtocolOp{core.OpenAIImagesEdits, core.GeminiGenerateContent}
)

type TargetPicker struct {
	native  core.ProtocolOp
	targets []core.ProtocolOp
}

func ImageTargetPicker(native core.ProtocolOp, targets []core.ProtocolOp) TargetPicker {
	return TargetPicker{native, targets}
}

func modelSupportsImageTarget(m shared.Model, target, native core.ProtocolOp) bool {
	endpoints, _ := m.Object("endpoints")
	return endpoints.Has(string(target)) && (target == native || slices.Contains(shared.ImageEndpointKeys, string(target)) || shared.SupportsImageOutput(m))
}

func (p TargetPicker) find(m shared.Model) core.ProtocolOp {
	if modelSupportsImageTarget(m, p.native, p.native) {
		return p.native
	}
	for _, target := range p.targets {
		if target != p.native && modelSupportsImageTarget(m, target, p.native) {
			return target
		}
	}
	return ""
}

func (p TargetPicker) CanServe(m shared.Model) bool { return p.find(m) != "" }

func (p TargetPicker) Pick(m shared.Model) (core.ProtocolOp, error) {
	if op := p.find(m); op != "" {
		return op, nil
	}
	return "", errors.New("imageTargetPicker.pick called on a model the picker rejects — filter via canServe first")
}

var (
	imageTargetRequest            = common.GatewayTargetRequest.With(common.Candidate.Optional())
	OpenAIImagesGenerationsTarget = newTarget(core.OpenAIImagesGenerations, "image_generation")
	OpenAIImagesEditsTarget       = newTarget(core.OpenAIImagesEdits, "image_edit")
)

func newTarget(op core.ProtocolOp, operation contracts.PerformanceOperation) *pipeline.Pipeline {
	return pipeline.MustCompose(pipeline.PipelineDef{
		Name: "gateway:" + op.Slug() + ":target", Spaces: []*pipeline.Space{common.GatewaySpace, op.Space()},
		Request: imageTargetRequest, Response: common.GatewayCoreResponse,
		Stages: []pipeline.Stage{
			common.NewRetainAttemptStage(op), common.NewRecordMeteringStage(op, common.RecordMeteringOptions{Operation: operation, Usage: OpenAIImagesUsageOptions, IsInBandError: func(v any) bool { return openaiimages.IsErrorEvent(v.(openaiimages.StreamItem).Event) }}),
			common.NewDispatchUpstreamStage(op, common.DispatchUpstreamOptions{UnsupportedUpstreamError: common.OpenAIUnsupportedUpstreamError(op)}),
		},
	})
}
