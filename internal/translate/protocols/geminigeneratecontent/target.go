package geminigeneratecontent

import (
	"errors"
	"log/slog"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
)

var Target composition.TargetProtocol = target{}

type target struct{}

func (target) Name() roundtrip.Protocol { return roundtrip.GeminiGenerateContent }

func (target) Unspill() composition.UnspillOptions {
	return composition.UnspillOptions{NonCanonicalDataURLs: "all", ToolResultText: true}
}

func (target) ReadError(body jsonx.Value) (*jsonx.Object, bool) { return ReadErrorBody(body) }

type ReadContext struct {
	Names         composition.ToolNames
	Enveloped     composition.NameSet
	FallbackModel string
	Logger        *slog.Logger
}

func (target) Write(request ir.Header, turns []ir.Turn, options composition.Options) (composition.TargetRequest, error) {
	payload, ctx, err := WriteRequest(request, turns, options)
	if err != nil {
		return composition.TargetRequest{}, err
	}
	return composition.TargetRequest{Payload: payload, ReadEvents: ctx.ReadEvents}, nil
}

type MatchedCall struct {
	Name   jsonx.Value
	WireID jsonx.Value
	Order  int
}

func restoredCalls(turn *ir.Restored) ([]composition.RestoredCall[jsonx.Value], error) {
	var calls []composition.RestoredCall[jsonx.Value]
	for _, content := range turn.Turn.(*jsonx.Array).All() {
		for _, value := range partsOf(content).All() {
			part, err := common.ReadableObject(value, "functionCall")
			if err != nil {
				return nil, err
			}
			call, ok := part.Object("functionCall")
			if !ok {
				continue
			}
			name, _ := call.String("name")
			calls = append(calls, composition.RestoredCall[jsonx.Value]{Name: name, Data: call.Field("id")})
		}
	}
	if len(calls) != len(turn.SourceCallIDs) {
		return nil, errors.New("Authenticated round-trip call IDs do not match restored Gemini GenerateContent function calls")
	}
	for i, sourceID := range turn.SourceCallIDs {
		if id := calls[i].Data; id == jsonx.Undefined || id == "" {
			calls[i].Data = nil
		} else if sourceID != id {
			return nil, errors.New("Authenticated round-trip call ID does not match restored Gemini GenerateContent wire call ID")
		}
		if id, ok := sourceID.(string); ok {
			calls[i].CallID = &id
		}
	}
	return calls, nil
}

func WriteRequest(request ir.Header, turns []ir.Turn, options composition.Options) (*jsonx.Object, ReadContext, error) {
	matches := map[*jsonx.Object]MatchedCall{}
	turns, err := composition.AssignCallIDs(turns, composition.CallIDOptions[jsonx.Value]{
		RestoredCalls: restoredCalls,
		OnMatch: func(result *jsonx.Object, call composition.MatchedCall[jsonx.Value]) {
			id := call.CallID
			if call.Restored != nil {
				id = call.Restored.Data
			}
			matches[result] = MatchedCall{call.Name, id, call.Order}
		},
	})
	if err != nil {
		return nil, ReadContext{}, err
	}
	request, turns, names, err := composition.AllocateToolNames(request, turns)
	if err != nil {
		return nil, ReadContext{}, err
	}
	request, turns, enveloped, err := composition.EnvelopeRootToolSchemas(request, turns)
	if err != nil {
		return nil, ReadContext{}, err
	}

	// Restored and converted calls share the ordinal assigned by AssignCallIDs.
	order := 0
	renamed := map[int]jsonx.Value{}
	for _, turn := range turns {
		if turn.Kind == ir.RestoredTurn {
			order += len(turn.Restored.SourceCallIDs)
			continue
		}
		for _, item := range turn.Items {
			switch item.Field("type") {
			case "function_call", "custom_tool_call":
				renamed[order] = item.Field("name")
				order++
			}
		}
	}
	for item, call := range matches {
		if name, ok := renamed[call.Order]; ok {
			call.Name = name
			matches[item] = call
		}
	}
	payload, err := PayloadFromIR(request, turns, matches, options.OmitGeminiThoughtSignatureSentinel)
	if err != nil {
		return nil, ReadContext{}, err
	}
	return payload, ReadContext{names, enveloped, options.FallbackModel, options.Logger}, nil
}
