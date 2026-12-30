package anthropicmessages

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
)

// Target translates requests for upstreams that speak Anthropic Messages.
//
// Its native turn is the message {"role": "assistant", "content": [block]}.
var Target composition.TargetProtocol = target{}

type target struct{}

func (target) Name() roundtrip.Protocol { return roundtrip.AnthropicMessages }

func (target) Unspill() composition.UnspillOptions {
	return composition.UnspillOptions{NonCanonicalDataURLs: "all"}
}

func (target) ReadError(body jsonx.Value) (*jsonx.Object, bool) { return readErrorBody(body) }

func (target) Write(request ir.Header, turns []ir.Turn, options composition.Options) (composition.TargetRequest, error) {
	payload, context, err := prepareRequest(request, turns, options)
	if err != nil {
		return composition.TargetRequest{}, err
	}
	return composition.TargetRequest{
		Payload: payload,
		ReadEvents: func(frames composition.Frames, turns roundtrip.TurnReader) composition.Records {
			return readEvents(frames, context, turns)
		},
	}, nil
}

func prepareRequest(request ir.Header, turns []ir.Turn, options composition.Options) (*jsonx.Object, readContext, error) {
	turns, err := composition.AssignCallIDs(turns, composition.CallIDOptions[struct{}]{RestoredCalls: restoredCalls})
	if err != nil {
		return nil, readContext{}, err
	}
	request, turns, names, err := composition.AllocateToolNames(request, turns)
	if err != nil {
		return nil, readContext{}, err
	}
	request, turns, enveloped, err := composition.EnvelopeRootToolSchemas(request, turns)
	if err != nil {
		return nil, readContext{}, err
	}
	payload, err := writePayload(request, turns, options)
	if err != nil {
		return nil, readContext{}, err
	}
	return payload, readContext{names, enveloped, options.Logger}, nil
}

func restoredCalls(turn *ir.Restored) ([]composition.RestoredCall[struct{}], error) {
	message, _ := turn.Turn.(*jsonx.Object)
	content, _ := message.Array("content")
	var calls []composition.RestoredCall[struct{}]
	for _, item := range content.All() {
		block, err := common.ReadableObject(item, "type")
		if err != nil {
			return nil, err
		}
		if kind, _ := block.String("type"); kind != "tool_use" && kind != "server_tool_use" {
			continue
		}
		call := composition.RestoredCall[struct{}]{}
		call.Name, _ = block.String("name")
		if id, ok := block.String("id"); ok {
			call.CallID = &id
		}
		calls = append(calls, call)
	}
	return calls, nil
}
