package anthropicmessages

import (
	"context"
	"regexp"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/anthropicmessages"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

var probeAgent = regexp.MustCompile("(?i)^claude-cli/[0-9]+\\.[0-9]+\\.[0-9]+")
var probePrompts = map[string]bool{"Hi": true, "test": true}

func soleUserPrompt(o *j.Object) string {
	msgs, _ := o.Array("messages")
	if msgs.Len() != 1 {
		return ""
	}
	m := object(msgs.At(0))
	if m.Field("role") != "user" {
		return ""
	}
	if text, ok := m.String("content"); ok {
		return text
	}
	blocks, _ := m.Array("content")
	if blocks.Len() == 1 && object(blocks.At(0)).Field("type") == "text" {
		return str(object(blocks.At(0)), "text")
	}
	return ""
}

func isProbe(o *j.Object, h p.Headers) (bool, error) {
	if n, _ := j.ReadSafeInteger(o.Field("max_tokens")); n != 1 || o.Field("tools") != j.Undefined {
		return false, nil
	}
	agent, _, err := h.Get("user-agent")
	return probeAgent.MatchString(agent) && probePrompts[soleUserPrompt(o)], err
}

func probeEvents(model string) []*j.Object {
	usage := wire.NewUsage(j.Int(0), j.Int(0))
	m := j.NewObject(j.M("id", wire.GenerateID(wire.MessageID)),
		j.M("type", "message"),
		j.M("role", "assistant"),
		j.M("model", model),
		j.M("content", j.NewArray()),
		j.M("stop_reason", nil),
		j.M("stop_details", nil),
		j.M("container", nil),
		j.M("diagnostics", nil),
		j.M("stop_sequence", nil),
		j.M("usage", usage))
	delta := j.NewObject(j.M("container", nil), j.M("stop_reason", "max_tokens"), j.M("stop_details", nil), j.M("stop_sequence", nil))
	return []*j.Object{
		j.NewObject(j.M("type", "message_start"), j.M("message", m)),
		j.NewObject(j.M("type", "message_delta"), j.M("delta", delta), j.M("usage", wire.UsageDelta(usage))),
		j.NewObject(j.M("type", "message_stop")),
	}
}

var probeStage = p.MustStep(p.StepDef{
	Name:         "gateway:anthropic-messages:answer-claude-code-probe",
	Request:      p.Edge{Needs: p.Spec{core.InboundHTTPHeaders.Required(), core.RequestModel.Required(), core.Payload.Required()}},
	ShortCircuit: common.GatewayCoreResponse,
	Execute: func(_ context.Context, req p.Record, s *p.StepScope) (p.Record, error) {
		ok, err := isProbe(core.ObjectPayload.Get(req), core.InboundHTTPHeaders.Get(req))
		if err != nil {
			return p.Record{}, err
		}
		if !ok {
			return s.Next(req).Wait()
		}
		events := probeEvents(str(core.RequestModel.Get(req), "id"))
		stream, err := p.NewStream(&s.StageScope, p.StreamOptions{}, func(_ context.Context, _ *p.StageScope, y p.Yield[*j.Object]) error {
			for _, e := range events {
				y.Ok(e)
			}
			return nil
		})
		if err != nil {
			return p.Record{}, err
		}
		return p.NewRecord(core.Response.Of(core.OperationOK(core.ResponseHead{Status: 200}, stream))), nil
	}})
