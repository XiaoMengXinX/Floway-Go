package openaichatcompletions

import (
	"errors"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
)

// Source and Target connect Chat Completions to composition.Compose.
var (
	Source composition.SourceProtocol = source{}
	Target composition.TargetProtocol = target{}
)

type source struct{ options WriteOptions }

func (source) Name() roundtrip.Protocol                                 { return roundtrip.OpenAIChatCompletions }
func (source) Read(p *jsonx.Object) (*composition.SourceReading, error) { return ReadRequest(p) }
func (source) Recognition() roundtrip.Recognition                       { return recognition{digestMaterial} }
func (source) WriteError(payload *jsonx.Object, _ int) composition.SourceError {
	return composition.SourceError{Body: jsonx.NewObject(jsonx.M("error", ErrorFromIR(payload)))}
}

func (s source) WriteEvents(payload *jsonx.Object, records composition.Records, turns roundtrip.TurnWriter, opts composition.Options) composition.Frames {
	stream, _ := payload.Object("stream_options")
	s.options.ReasoningField = opts.ChatReasoningTextField
	s.options.SidecarCarrier = opts.ChatSidecarCarrier
	s.options.ContinuousUsageStats = stream.Field("include_usage") == true && stream.Field("continuous_usage_stats") == true
	return WriteEvents(records, turns, s.options)
}

type target struct{}

func (target) Name() roundtrip.Protocol { return roundtrip.OpenAIChatCompletions }
func (target) Unspill() composition.UnspillOptions {
	return composition.UnspillOptions{NonCanonicalDataURLs: "audio"}
}
func (target) ReadError(body any) (*jsonx.Object, bool) { return ReadErrorBody(body) }

func legacySourceCallID(piece *ir.Restored, calls *jsonx.Array) (*string, error) {
	counts := map[any]int{}
	for _, raw := range calls.All() {
		counts[object(raw).Field("id")]++
	}
	var id *string
	remaining := 0
	for _, value := range piece.SourceCallIDs {
		if counts[value] > 0 {
			counts[value]--
			continue
		}
		remaining++
		if s, ok := value.(string); ok {
			id = &s
		}
	}
	if remaining != 1 || len(piece.SourceCallIDs) != calls.Len()+1 {
		return nil, errors.New("Authenticated round-trip call IDs do not match restored Chat Completions tool calls")
	}
	return id, nil
}

func callsOf(piece *ir.Restored) ([]composition.RestoredCall[bool], error) {
	turn := object(piece.Turn)
	modern := array(turn.Field("tool_calls"))
	var result []composition.RestoredCall[bool]
	if fn, ok := turn.Object("function_call"); ok {
		id, err := legacySourceCallID(piece, modern)
		if err != nil {
			return nil, err
		}
		name, _ := fn.String("name")
		result = append(result, composition.RestoredCall[bool]{Name: name, CallID: id, Data: true})
	}
	for _, raw := range modern.All() {
		call := object(raw)
		name, _ := object(call.Field(callKind(call))).String("name")
		entry := composition.RestoredCall[bool]{Name: name}
		if id, ok := call.String("id"); ok {
			entry.CallID = &id
		}
		result = append(result, entry)
	}
	return result, nil
}

// PayloadFromSegments preserves restored messages at their original turn boundaries.
func PayloadFromSegments(request ir.Header, turns []ir.Turn, legacy map[*jsonx.Object]string) (*jsonx.Object, error) {
	return payloadFromSegments(request, turns, legacy, false)
}
func payloadFromSegments(request ir.Header, turns []ir.Turn, legacy map[*jsonx.Object]string, inline bool) (*jsonx.Object, error) {
	messages := jsonx.NewArray()
	for _, segment := range composition.SegmentTurns(turns) {
		if segment.Restored != nil {
			messages.Append(segment.Restored.Turn)
			continue
		}
		converted, err := conversationFromIR(segment.Turns, legacy, inline)
		if err != nil {
			return nil, err
		}
		messages.Append(converted.Items()...)
	}
	payload, err := HeaderFromIR(request)
	if err != nil {
		return nil, err
	}
	payload.Set("messages", messages)
	return payload, nil
}

// WriteRequest returns the upstream payload and the tool identities needed by ReadEvents.
func WriteRequest(request ir.Header, turns []ir.Turn) (*jsonx.Object, ReadOptions, error) {
	return writeRequest(request, turns, false)
}
func writeRequest(request ir.Header, turns []ir.Turn, inline bool) (*jsonx.Object, ReadOptions, error) {
	legacy := map[*jsonx.Object]string{}
	turns, err := composition.AssignCallIDs(turns, composition.CallIDOptions[bool]{
		RestoredCalls: callsOf,
		OnMatch: func(item *jsonx.Object, call composition.MatchedCall[bool]) {
			if name, ok := call.Name.(string); ok && call.Restored != nil && call.Restored.Data {
				legacy[item] = name
			}
		},
	})
	if err != nil {
		return nil, ReadOptions{}, err
	}
	request, turns, names, err := composition.AllocateToolNames(request, turns)
	if err != nil {
		return nil, ReadOptions{}, err
	}
	request, turns, enveloped, err := composition.EnvelopeRootToolSchemas(request, turns)
	if err != nil {
		return nil, ReadOptions{}, err
	}
	payload, err := payloadFromSegments(request, turns, legacy, inline)
	return payload, ReadOptions{OriginalToolNames: names.Original, EnvelopedFunctionToolNames: enveloped}, err
}

func (target) Write(request ir.Header, turns []ir.Turn, options composition.Options) (composition.TargetRequest, error) {
	request = composition.WithBudgetEffort(request, options.BudgetToEffort)
	payload, ctx, err := writeRequest(request, turns, options.InlineChatToolMedia)
	if err != nil {
		return composition.TargetRequest{}, err
	}
	ctx.Logger = options.Logger
	return composition.TargetRequest{Payload: payload, ReadEvents: func(frames composition.Frames, turns roundtrip.TurnReader) composition.Records {
		return ReadEvents(frames, turns, ctx)
	}}, nil
}
