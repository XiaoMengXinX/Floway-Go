package geminigeneratecontent

import (
	"reflect"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols/anthropicmessages"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/translatetest"
)

func TestVectors(t *testing.T) {
	object := func(c *testvec.Case) *jsonx.Object { return testvec.Arg[*jsonx.Object](c, 0) }
	array := func(c *testvec.Case) *jsonx.Array { return testvec.Arg[*jsonx.Array](c, 0) }
	optional := func(f func(*jsonx.Object) (*jsonx.Object, error)) func(*testvec.Case) {
		return func(c *testvec.Case) {
			value, err := f(object(c))
			if value == nil {
				c.Check(jsonx.Undefined, err)
			} else {
				c.Check(value, err)
			}
		}
	}
	markers := translatetest.Markers(nil)
	markers["$x"] = markers["$ref"]
	testvec.RunWith(t, testvec.Options{Parallel: true, Markers: markers}, testvec.Handlers{
		"geminiSchemaToJsonSchema":            optional(SchemaToJSONSchema),
		"geminiFunctionParameters":            optional(FunctionParameters),
		"geminiResponseSchema":                optional(ResponseSchema),
		"generateContentServiceTierToIR":      func(c *testvec.Case) { c.Check(ServiceTierToIR(c.Arg(0)), nil) },
		"generateContentServiceTierFromIR":    func(c *testvec.Case) { c.Check(ServiceTierFromIR(c.Arg(0)), nil) },
		"usageToIR":                           func(c *testvec.Case) { c.Check(UsageToIR(object(c))) },
		"usageFromIR":                         func(c *testvec.Case) { c.Check(UsageFromIR(object(c))) },
		"geminiGenerateContentErrorFromEvent": func(c *testvec.Case) { c.Check(ErrorFromEvent(c.Arg(0)), nil) },
		"geminiGenerateContentErrorFromIR": func(c *testvec.Case) {
			if len(c.Args()) > 1 {
				c.Check(ErrorFromIR(object(c), testvec.IntArg(c, 1)), nil)
			} else {
				c.Check(ErrorFromIR(object(c)), nil)
			}
		},
		"readGeminiGenerateContentErrorBody": func(c *testvec.Case) {
			body, ok := Target.ReadError(c.Arg(0))
			if !ok {
				c.Check(jsonx.Undefined, nil)
				return
			}
			c.Check(body, nil)
		},
		"geminiGenerateContentSourceProtocol.writeError": func(c *testvec.Case) {
			e := Source.WriteError(object(c), testvec.IntArg(c, 1))
			c.Check(jsonx.NewObject(jsonx.M("status", num(e.Status)), jsonx.M("body", e.Body)), nil)
		},
		"isGeminiFunctionResponseContent": func(c *testvec.Case) { c.Check(IsFunctionResponseContent(object(c))) },
		"partitionGeminiGenerateContentTurns": func(c *testvec.Case) {
			turns, err := PartitionTurns(array(c))
			out := jsonx.NewArray()
			for _, turn := range turns {
				out.Append(jsonx.NewObject(jsonx.M("role", string(turn.Role)), jsonx.M("items", turn.Items)))
			}
			c.Check(out, err)
		},
		"geminiGenerateContentTargetProtocol.unspillLazy": func(c *testvec.Case) {
			opt := Target.Unspill()
			c.Check(jsonx.NewObject(
				jsonx.M("nonCanonicalDataUrls", opt.NonCanonicalDataURLs),
				jsonx.M("toolResultText", opt.ToolResultText),
			), nil)
		},
		"geminiGenerateContentLazyRestoreSchema": func(c *testvec.Case) { c.Check(schemaValue(roundtrip.LazySchemaOf(Target.Name())), nil) },
		"createGeminiGenerateContentSidecarPart": func(c *testvec.Case) { c.Check(SidecarPart(testvec.Arg[string](c, 0)), nil) },
		"findGeminiGenerateContentSidecarOccurrences": func(c *testvec.Case) {
			carriers, err := Source.Recognition().Inspect(c.Arg(0))
			out := jsonx.NewArray()
			for _, carrier := range carriers {
				turn, err := carrier.WithoutSidecar()
				if err != nil {
					c.Check(nil, err)
					return
				}
				out.Append(jsonx.NewObject(jsonx.M("data", carrier.Data), jsonx.M("withoutSidecar", turn)))
			}
			c.Check(out, err)
		},
		"collectGeminiGenerateContentReplayContents": func(c *testvec.Case) {
			values, err := Source.Recognition().CollectCandidates(c.Arg(0))
			c.Check(jsonx.NewArray(values...), err)
		},
		"collectGeminiGenerateContentTextPlacements": func(c *testvec.Case) {
			turn := array(c)
			placements := TextPlacements(turn)
			out := jsonx.NewArray()
			for i, content := range turn.All() {
				for j, part := range partsOf(content).All() {
					for field, p := range placements[part.(*jsonx.Object)] {
						out.Append(jsonx.NewObject(
							jsonx.M("item", num(i)),
							jsonx.M("part", num(j)),
							jsonx.M("field", field),
							jsonx.M("enclosingText", p.EnclosingText),
							jsonx.M("offset", num(p.Offset)),
						))
					}
				}
			}
			c.Check(out, nil)
		},
		"computeGeminiGenerateContentTurnDigest": func(c *testvec.Case) { c.Check(ComputeTurnDigest(array(c))) },
		"verifyGeminiGenerateContentTurnDigest": func(c *testvec.Case) {
			c.Check(Source.Recognition().VerifyTurnDigest(c.Arg(0), testvec.Arg[[]byte](c, 1), testvec.IntArg(c, 2)))
		},
		"geminiTurnDigestMaterialV1": func(c *testvec.Case) {
			turn, version := array(c), testvec.IntArg(c, 1)
			material, err := turnMaterial(turn, version)
			if err != nil {
				c.Check(nil, err)
				return
			}
			text := common.JSONText(material)
			digest, err := ComputeTurnDigest(turn)
			if err != nil {
				c.Fatal(err)
			}
			match, err := Source.Recognition().VerifyTurnDigest(turn, digest, version)
			c.Check(jsonx.NewObject(
				jsonx.M("material", text),
				jsonx.M("digest", roundtrip.HashContent(text)),
				jsonx.M("matchesCurrent", match),
			), err)
		},
		"readGeminiGenerateContentRequest":                               testReadRequest,
		"geminiGenerateContentTargetProtocol.write":                      testWriteRequest,
		"readGeminiGenerateContentEvents":                                testReadEvents,
		"writeGeminiGenerateContentEvents":                               testWriteEvents,
		"composeTranslation.geminiGenerateContent.geminiGenerateContent": testCompose(Target),
		"routeGeminiGenerateContentViaAnthropicMessages":                 testCompose(anthropicmessages.Target),
	})
}

func num(n int) jsonx.Number { return jsonx.Int(int64(n)) }
func schemaValue(schema *roundtrip.LazySchema) jsonx.Value {
	if schema.Text {
		return true
	}
	o := jsonx.NewObject()
	if schema.Items != nil {
		o.Set("items", schemaValue(schema.Items))
	}
	if len(schema.Fields) > 0 {
		fields := jsonx.NewObject()
		for _, f := range schema.Fields {
			fields.Set(f.Name, schemaValue(f.Schema))
		}
		o.Set("fields", fields)
	}
	return o
}

func testReadRequest(c *testvec.Case) {
	reading, err := Source.Read(testvec.Arg[*jsonx.Object](c, 0))
	if err != nil {
		c.Check(nil, err)
		return
	}
	slots := jsonx.NewArray()
	for _, slot := range reading.Turns {
		value := jsonx.NewObject(jsonx.M("kind", "client"))
		turns, err := slot.ToIR()
		if err != nil {
			value.Set("error", jsonx.NewObject(jsonx.M("name", testvec.ErrorName(err)), jsonx.M("message", err.Error())))
		} else {
			value.Set("irTurns", translatetest.TurnsValue(turns))
		}
		if a := slot.Assistant; a != nil {
			ids, err := a.CallIDs()
			if err != nil {
				c.Fatal(err)
			}
			value.Set("kind", "assistant")
			value.Set("assistantTurn", a.Turn)
			value.Set("callIds", jsonx.NewArray(ids...))
		}
		slots.Append(value)
	}
	c.Check(jsonx.NewObject(jsonx.M("request", translatetest.HeaderValue(reading.Request)), jsonx.M("turns", slots)), nil)
}

func targetOptions(v any) composition.Options {
	o := v.(*jsonx.Object)
	limit := o.Field("fallbackMaxOutputTokens")
	model, _ := o.String("fallbackModel")
	return composition.Options{FallbackMaxOutputTokens: limit, FallbackMaxOutputTokensSet: limit != jsonx.Undefined, FallbackModel: model}
}

func readContext(o *jsonx.Object) ReadContext {
	names := composition.ToolNames{Custom: translatetest.StringSet(o.Field("customToolNames")), Original: map[string]composition.ToolIdentity{}}
	if m, ok := o.Field("originalToolNames").(*testvec.Map); ok {
		for _, pair := range m.Entries {
			identity := pair[1].(*jsonx.Object)
			name, _ := identity.String("name")
			tool := composition.ToolIdentity{Name: name}
			if ns, ok := identity.String("namespace"); ok {
				tool.Namespace = ns
			}
			names.Original[pair[0].(string)] = tool
		}
	}
	enveloped := composition.NameSet{}
	for name := range translatetest.StringSet(o.Field("envelopedFunctionToolNames")) {
		enveloped.Add(name)
	}
	return ReadContext{Names: names, Enveloped: enveloped, FallbackModel: targetOptions(o).FallbackModel}
}

func testWriteRequest(c *testvec.Case) {
	payload, ctx, err := WriteRequest(translatetest.Header(c.Arg(0)), translatetest.Turns(c.Arg(1)), targetOptions(c.Arg(2)))
	if err != nil || c.WantError() != nil {
		c.Check(nil, err)
		return
	}
	result, _ := c.Raw.Object("result")
	c.Diff("payload", result.Field("payload"), payload)
	want := readContext(c.Decode(result.Field("context")).(*jsonx.Object))
	if !reflect.DeepEqual(want, ctx) {
		c.Errorf("context got %+v, want %+v", ctx, want)
	}
}
