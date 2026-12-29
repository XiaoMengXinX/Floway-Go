package openaichatcompletions

import (
	"errors"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols/anthropicmessages"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols/geminigeneratecontent"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
	tt "github.com/XiaoMengXinX/Floway-Go/internal/translate/translatetest"
)

func TestVectors(t *testing.T) {
	chat := source{options: vectorOptions()}
	testvec.RunWith(t, testvec.Options{Parallel: true, Markers: tt.Markers(nil)}, testvec.Handlers{
		"collectOpenAIChatCompletionsReplayContents": func(c *testvec.Case) { c.Check(Source.Recognition().CollectCandidates(c.Arg(0))) },
		"collectOpenAIChatCompletionsTextPlacements": placementVector,
		"computeOpenAIChatCompletionsTurnDigest":     func(c *testvec.Case) { c.Check(ComputeTurnDigest(object(c.Arg(0)))) },
		"verifyOpenAIChatCompletionsTurnDigest":      digestVector,
		"createOpenAIChatCompletionsSidecarDetails":  func(c *testvec.Case) { c.Check(CreateSidecarDetails(testvec.Arg[string](c, 0)), nil) },
		"findOpenAIChatCompletionsSidecarOccurrences": func(c *testvec.Case) {
			carriers, err := Source.Recognition().Inspect(c.Arg(0))
			out := jsonx.NewArray()
			for _, carrier := range carriers {
				visible, err := carrier.WithoutSidecar()
				if err != nil {
					c.Check(nil, err)
					return
				}
				out.Append(jsonx.NewObject(jsonx.M("data", carrier.Data), jsonx.M("withoutSidecar", visible)))
			}
			c.Check(out, err)
		},
		"openaiChatCompletionsConversationFromIR": func(c *testvec.Case) {
			turns := tt.Turns(c.Arg(0))
			legacy := map[*jsonx.Object]string{}
			if len(c.Args()) > 1 {
				for _, pair := range testvec.Arg[*testvec.Map](c, 1).Entries {
					index, _ := jsonx.ReadSafeInteger(pair[0])
					legacy[turns[0].Items[index]] = pair[1].(string)
				}
			}
			out, err := ConversationFromIR(turns, legacy)
			c.Check(out, vectorError(err))
		},
		"openaiChatCompletionsErrorFromEvent": func(c *testvec.Case) { c.Check(ErrorFromEvent(c.Arg(0)), nil) },
		"openaiChatCompletionsErrorFromIR":    func(c *testvec.Case) { c.Check(ErrorFromIR(object(c.Arg(0))), nil) },
		"readOpenAIChatCompletionsErrorBody": func(c *testvec.Case) {
			result, ok := Target.ReadError(c.Arg(0))
			if !ok {
				c.Check(jsonx.Undefined, nil)
			} else {
				c.Check(result, nil)
			}
		},
		"openaiChatCompletionsHeaderFromIR":         func(c *testvec.Case) { v, err := HeaderFromIR(tt.Header(c.Arg(0))); c.Check(v, vectorError(err)) },
		"openaiChatCompletionsLazyRestoreSchema":    func(c *testvec.Case) { c.Check(schemaValue(roundtrip.LazySchemaOf(Target.Name())), nil) },
		"openaiChatCompletionsPayloadFromSegments":  func(c *testvec.Case) { c.Check(PayloadFromSegments(tt.Header(c.Arg(0)), tt.Turns(c.Arg(1)), nil)) },
		"openaiChatCompletionsSettingsFromIR":       func(c *testvec.Case) { c.Check(SettingsFromIR(object(c.Arg(0)))) },
		"openaiChatCompletionsTargetProtocol.write": targetVector,
		"partitionOpenAIChatCompletionsTurns": func(c *testvec.Case) {
			out := jsonx.NewArray()
			for _, turn := range partitionTurns(array(c.Arg(0))) {
				out.Append(jsonx.NewObject(jsonx.M("role", string(turn.kind)), jsonx.M("items", tt.ObjectsValue(turn.messages))))
			}
			c.Check(out, nil)
		},
		"readOpenAIChatCompletionsRequest": requestVector,
		"toOpenAIChatCompletionsInputAssistantTurn": func(c *testvec.Case) {
			turn, state := ToInputAssistantTurn(object(c.Arg(0)), object(c.Arg(1)))
			c.Check(jsonx.NewObject(jsonx.M("turn", turn), jsonx.M("state", state)), nil)
		},
		"usageFromIR":                                        func(c *testvec.Case) { c.Check(UsageFromIR(object(c.Arg(0)))) },
		"usageToIR":                                          func(c *testvec.Case) { c.Check(UsageToIR(object(c.Arg(0)))) },
		"readOpenAIChatCompletionsEvents":                    readVector,
		"writeOpenAIChatCompletionsEvents":                   writeVector,
		"routeAnthropicMessagesViaOpenAIChatCompletions":     routeVector(anthropicmessages.Source, Target),
		"routeGeminiGenerateContentViaOpenAIChatCompletions": routeVector(geminigeneratecontent.Source, Target),
		"routeOpenAIChatCompletionsViaAnthropicMessages":     routeVector(chat, anthropicmessages.Target),
		"routeOpenAIChatCompletionsViaGeminiGenerateContent": routeVector(chat, geminigeneratecontent.Target),
		"routeOpenAIChatCompletionsViaOpenAIResponses":       routeVector(chat, openairesponses.Target),
	})
}

func inputFailure(input *shared.InputError) *jsonx.Object {
	result := jsonx.NewObject(jsonx.M("type", "input-error"), jsonx.M("message", input.Message))
	if input.Param != nil {
		result.Set("param", *input.Param)
	}
	if input.Code != nil {
		result.Set("code", *input.Code)
	}
	return result
}

func vectorError(err error) error {
	var input *shared.InputError
	if errors.As(err, &input) {
		return testvec.WithErrorFields(err, jsonx.M("failure", inputFailure(input)))
	}
	return err
}

func requestVector(c *testvec.Case) {
	reading, err := Source.Read(object(c.Arg(0)))
	if err != nil {
		c.Check(nil, vectorError(err))
		return
	}
	slots := jsonx.NewArray()
	for _, slot := range reading.Turns {
		value := jsonx.NewObject(jsonx.M("kind", "client"))
		if a := slot.Assistant; a != nil {
			ids, err := a.CallIDs()
			if err != nil {
				c.Fatal(err)
			}
			value.Set("kind", "assistant")
			value.Set("assistantTurn", a.Turn)
			value.Set("callIds", jsonx.NewArray(ids...))
		}
		turns, err := slot.ToIR()
		if err != nil {
			failure := jsonx.NewObject(jsonx.M("name", testvec.ErrorName(err)), jsonx.M("message", err.Error()))
			if e, ok := err.(*shared.InputError); ok {
				failure.Set("failure", inputFailure(e))
			}
			value.Set("error", failure)
		} else {
			value.Set("turns", tt.TurnsValue(turns))
		}
		slots.Append(value)
	}
	c.Check(jsonx.NewObject(jsonx.M("request", tt.HeaderValue(reading.Request)), jsonx.M("turns", slots)), nil)
}

func targetVector(c *testvec.Case) {
	payload, ctx, err := WriteRequest(tt.Header(c.Arg(0)), tt.Turns(c.Arg(1)))
	if err != nil {
		c.Check(nil, vectorError(err))
		return
	}
	names := &testvec.Map{}
	enveloped := &testvec.Set{}
	for _, tool := range array(payload.Field("tools")).All() {
		spec := object(tool)
		name, _ := object(spec.Field(callKind(spec))).String("name")
		if id, ok := ctx.OriginalToolNames[name]; ok {
			value := jsonx.NewObject(jsonx.M("name", id.Name))
			if id.Namespace != nil {
				value.Set("namespace", id.Namespace)
			}
			names.Entries = append(names.Entries, [2]any{name, value})
		}
		if ctx.EnvelopedFunctionToolNames.Has(name) {
			enveloped.Items = append(enveloped.Items, name)
		}
	}
	if len(names.Entries) != len(ctx.OriginalToolNames) || len(enveloped.Items) != len(ctx.EnvelopedFunctionToolNames) {
		c.Fatal("unexpected tool identities")
	}
	c.Check(jsonx.NewObject(
		jsonx.M("payload", payload),
		jsonx.M("context", jsonx.NewObject(jsonx.M("originalToolNames", names), jsonx.M("envelopedFunctionToolNames", enveloped))),
	), nil)
}

func digestVector(c *testvec.Case) {
	turn, version := c.Arg(0), testvec.IntArg(c, 1)
	result := jsonx.NewObject()
	var digest []byte
	if version >= 1 && version <= roundtrip.SidecarVersion {
		material, err := digestMaterial(turn, version)
		if err != nil {
			c.Fatal(err)
		}
		data, err := jsonx.Encode(material)
		if err != nil {
			c.Fatal(err)
		}
		digest = roundtrip.HashContent(string(data))
		result.Set("material", string(data))
		result.Set("digest", digest)
	}
	valid, err := Source.Recognition().VerifyTurnDigest(turn, digest, version)
	result.Set("verified", valid)
	c.Check(result, err)
}

func placementValue(p roundtrip.TextPlacement) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("enclosingText", p.EnclosingText), jsonx.M("offset", p.Offset))
}

func placementVector(c *testvec.Case) {
	turn := object(c.Arg(0))
	out := jsonx.NewArray()
	placements := CollectTextPlacements(turn)
	for _, group := range roundtrip.GroupTexts(array(turn.Field("content")), textGroup) {
		for _, f := range group.Fields {
			value := placements[f.Part][f.Field]
			out.Append(jsonx.NewObject(jsonx.M("part", f.Part), jsonx.M("fields", jsonx.NewObject(jsonx.M(f.Field, placementValue(value))))))
		}
	}
	c.Check(out, nil)
}

func schemaValue(s *roundtrip.LazySchema) any {
	if s.Text && s.Items == nil {
		return true
	}
	result := jsonx.NewObject()
	if s.Text {
		result.Set("text", true)
	}
	if s.Items != nil {
		result.Set("items", schemaValue(s.Items))
	}
	if len(s.Fields) > 0 {
		fields := jsonx.NewObject()
		for _, field := range s.Fields {
			fields.Set(field.Name, schemaValue(field.Schema))
		}
		result.Set("fields", fields)
	}
	return result
}
