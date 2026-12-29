package openairesponses

import (
	"errors"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	anthropic "github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols/anthropicmessages"
	gemini "github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols/geminigeneratecontent"
	chat "github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols/openaichatcompletions"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
	tt "github.com/XiaoMengXinX/Floway-Go/internal/translate/translatetest"
)

func TestVectors(t *testing.T) {
	testvec.RunWith(t, testvec.Options{Parallel: true, Markers: tt.Markers(nil)}, testvec.Handlers{
		"readOpenAIResponsesRequest": checkReading,
		"partitionOpenAIResponsesTurns": func(c *testvec.Case) {
			result := jsonx.NewArray()
			for _, turn := range partitionTurns(testvec.Arg[*jsonx.Array](c, 0)) {
				result.Append(jsonx.NewObject(jsonx.M("role", string(turn.role)), jsonx.M("items", turn.items)))
			}
			c.Check(result, nil)
		},
		"rejectProgramCaller": func(c *testvec.Case) {
			item, _ := c.Arg(0).(*jsonx.Object)
			c.Check(jsonx.Undefined, vectorError(RejectProgramCaller(item)))
		},
		"rejectProgrammaticOpenAIResponsesPayload": func(c *testvec.Case) { c.Check(jsonx.Undefined, vectorError(RejectProgrammaticPayload(first(c)))) },
		"requireCallableSelector": func(c *testvec.Case) {
			v := c.JSArg(0)
			result, err := RequireCallableSelector(v)
			if err == nil && v != result {
				c.Fatal("selector lost identity")
			}
			c.Check(result, vectorError(err))
		},
		"openaiResponsesErrorEventOf": func(c *testvec.Case) { c.Check(Source.WriteError(first(c), 400).Body, nil) },
		"readOpenAIResponsesErrorBody": func(c *testvec.Case) {
			v, ok := Target.ReadError(c.Arg(0))
			if !ok {
				c.Check(jsonx.Undefined, nil)
			} else {
				c.Check(v, nil)
			}
		},
		"openaiResponsesErrorFromFailed": func(c *testvec.Case) { c.Check(ErrorFromFailed(c.Arg(0)), nil) },
		"openaiResponsesErrorFromEvent":  func(c *testvec.Case) { c.Check(ErrorFromEvent(c.Arg(0)), nil) },
		"usageToIR":                      func(c *testvec.Case) { c.Check(UsageToIR(first(c))) },
		"usageFromIR":                    func(c *testvec.Case) { c.Check(UsageFromIR(first(c))) },
		"openaiResponsesHeaderFromIR":    func(c *testvec.Case) { v, err := HeaderFromIR(tt.Header(c.Arg(0))); c.Check(v, vectorError(err)) },
		"openaiResponsesSettingsFromIR":  func(c *testvec.Case) { v, err := SettingsFromIR(first(c)); c.Check(v, vectorError(err)) },
		"openaiResponsesConversationFromIR": func(c *testvec.Case) {
			v, err := ConversationFromIR(tt.Turns(c.Arg(0)), testvec.Arg[bool](c, 1))
			c.Check(v, vectorError(err))
		},
		"openaiResponsesPayloadFromSegments": func(c *testvec.Case) { c.Check(PayloadFromSegments(tt.Header(c.Arg(0)), tt.Turns(c.Arg(1)))) },
		"openaiResponsesTargetProtocol.write": func(c *testvec.Case) {
			v, err := Target.Write(tt.Header(c.Arg(0)), tt.Turns(c.Arg(1)), composition.Options{})
			c.Check(jsonx.NewObject(jsonx.M("payload", v.Payload)), vectorError(err))
		},
		"openaiResponsesLazyRestoreSchema": func(c *testvec.Case) { c.Check(schemaValue(roundtrip.LazySchemaOf(Target.Name())), nil) },
		"toOpenAIResponsesInputAssistantTurn": func(c *testvec.Case) {
			items, state, err := ToInputAssistantTurn(testvec.Arg[*jsonx.Array](c, 0), testvec.Arg[*jsonx.Array](c, 1))
			c.Check(jsonx.NewObject(jsonx.M("turn", items), jsonx.M("state", state)), err)
		},
		"collectOpenAIResponsesTextPlacements": checkPlacements,
		"collectOpenAIResponsesReplayContents": func(c *testvec.Case) { c.Check(Source.Recognition().CollectCandidates(c.Arg(0))) },
		"findOpenAIResponsesSidecarOccurrences": func(c *testvec.Case) {
			carriers, err := Source.Recognition().Inspect(c.Arg(0))
			result := jsonx.NewArray()
			for _, carrier := range carriers {
				visible, err := carrier.WithoutSidecar()
				if err != nil {
					c.Check(nil, err)
					return
				}
				result.Append(jsonx.NewObject(jsonx.M("data", carrier.Data), jsonx.M("withoutSidecar", visible)))
			}
			c.Check(result, err)
		},
		"computeOpenAIResponsesTurnDigest":    func(c *testvec.Case) { c.Check(ComputeTurnDigest(testvec.Arg[*jsonx.Array](c, 0))) },
		"verifyOpenAIResponsesTurnDigest":     checkDigest,
		"isOpenAIResponsesEncryptedReasoning": func(c *testvec.Case) { c.Check(IsEncryptedReasoning(first(c)), nil) },
		"createOpenAIResponsesSidecarItem": func(c *testvec.Case) {
			c.Check(CreateSidecarItem(testvec.Arg[string](c, 0), testvec.Arg[string](c, 1)), nil)
		},
		"createRandomOpenAIResponsesResponseId":        func(c *testvec.Case) { c.Check(responseID([12]byte{}), nil) },
		"readOpenAIResponsesEvents":                    checkReader,
		"writeOpenAIResponsesEvents":                   checkWriter,
		"routeOpenAIResponsesViaOpenAIChatCompletions": route(Source, chat.Target),
		"routeOpenAIResponsesViaAnthropicMessages":     route(Source, anthropic.Target),
		"routeOpenAIResponsesViaGeminiGenerateContent": route(Source, gemini.Target),
		"routeGeminiGenerateContentViaOpenAIResponses": route(gemini.Source, Target),
		"routeAnthropicMessagesViaOpenAIResponses":     route(anthropic.Source, Target),
	})
}

func first(c *testvec.Case) *jsonx.Object { return testvec.Arg[*jsonx.Object](c, 0) }

func failure(e *shared.InputError) *jsonx.Object {
	f := jsonx.NewObject(jsonx.M("type", "input-error"), jsonx.M("message", e.Message))
	if e.Param != nil {
		f.Set("param", *e.Param)
	}
	if e.Code != nil {
		f.Set("code", *e.Code)
	}
	return f
}

func vectorError(err error) error {
	if e, ok := errors.AsType[*shared.InputError](err); ok {
		return testvec.WithErrorFields(err, jsonx.M("failure", failure(e)))
	}
	return err
}

func checkReading(c *testvec.Case) {
	reading, err := Source.Read(first(c))
	if err != nil {
		c.Check(nil, vectorError(err))
		return
	}
	slots := jsonx.NewArray()
	for _, slot := range reading.Turns {
		out := jsonx.NewObject(jsonx.M("kind", "client"))
		if a := slot.Assistant; a != nil {
			ids, err := a.CallIDs()
			if err != nil {
				c.Fatal(err)
			}
			out.Set("kind", "assistant")
			out.Set("assistantTurn", a.Turn)
			out.Set("callIds", jsonx.NewArray(ids...))
		}
		turns, err := slot.ToIR()
		if err != nil {
			details := jsonx.NewObject(jsonx.M("name", testvec.ErrorName(err)), jsonx.M("message", err.Error()))
			if e, ok := errors.AsType[*shared.InputError](err); ok {
				details.Set("failure", failure(e))
			}
			out.Set("error", details)
		} else {
			out.Set("turns", tt.TurnsValue(turns))
		}
		slots.Append(out)
	}
	c.Check(jsonx.NewObject(jsonx.M("request", tt.HeaderValue(reading.Request)), jsonx.M("turns", slots)), nil)
}

func schemaValue(s *roundtrip.LazySchema) any {
	if s.Text && s.Items == nil {
		return true
	}
	value := jsonx.NewObject()
	if s.Text {
		value.Set("text", true)
	}
	if len(s.Fields) > 0 {
		fields := jsonx.NewObject()
		for _, f := range s.Fields {
			fields.Set(f.Name, schemaValue(f.Schema))
		}
		value.Set("fields", fields)
	}
	if s.Items != nil {
		value.Set("items", schemaValue(s.Items))
	}
	return value
}

func placement(p roundtrip.TextPlacement) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("enclosingText", p.EnclosingText), jsonx.M("offset", num(p.Offset)))
}

func checkPlacements(c *testvec.Case) {
	turn := testvec.Arg[*jsonx.Array](c, 0)
	placements, err := CollectTextPlacements(turn)
	if err != nil {
		c.Check(nil, err)
		return
	}
	groups, err := textGroups(turn)
	entries := jsonx.NewArray()
	for _, group := range groups {
		for _, f := range group.Fields {
			entries.Append(jsonx.NewObject(jsonx.M("part", f.Part), jsonx.M("fields", jsonx.NewObject(jsonx.M(f.Field, placement(placements[f.Part][f.Field]))))))
		}
	}
	c.Check(entries, err)
}

func checkDigest(c *testvec.Case) {
	turn, version := c.Arg(0), testvec.IntArg(c, 1)
	out := jsonx.NewObject()
	var digest []byte
	if version >= 1 && version <= roundtrip.SidecarVersion {
		material, err := digestMaterial(turn, version)
		if err != nil {
			c.Check(nil, err)
			return
		}
		text := common.JSONText(material)
		digest = roundtrip.HashContent(text)
		out.Set("material", text)
		out.Set("digest", digest)
	}
	verified, err := Source.Recognition().VerifyTurnDigest(turn, digest, version)
	out.Set("verified", verified)
	c.Check(out, err)
}
