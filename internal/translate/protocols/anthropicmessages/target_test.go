package anthropicmessages

import (
	"context"
	"log/slog"
	"reflect"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols/geminigeneratecontent"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
	tt "github.com/XiaoMengXinX/Floway-Go/internal/translate/translatetest"
)

func TestVectors(t *testing.T) {
	handlers := testvec.Handlers{
		"anthropicMessagesTargetProtocol.write": testPrepareRequest,
		"readAnthropicMessagesEvents":           testReadEvents,
		"usageToIR":                             testReadUsage,
		"anthropicMessagesTargetProtocol.unspillLazy": func(c *testvec.Case) {
			opts := Target.Unspill()
			c.Check(jsonx.NewObject(jsonx.M("nonCanonicalDataUrls", opts.NonCanonicalDataURLs)), nil)
		},
		"anthropicMessagesLazyRestoreSchema": func(c *testvec.Case) { c.Check(targetSchema(roundtrip.LazySchemaOf(Target.Name())), nil) },
		"readAnthropicMessagesErrorBody": func(c *testvec.Case) {
			body, ok := Target.ReadError(c.Arg(0))
			if !ok {
				c.Check(jsonx.Undefined, nil)
				return
			}
			c.Check(body, nil)
		},
		"anthropicMessagesErrorFromEvent": func(c *testvec.Case) { event, _ := c.Arg(0).(*jsonx.Object); c.Check(readErrorEvent(event), nil) },
		"anthropicMessagesSettingsFromIR": func(c *testvec.Case) { c.Check(writeSettings(testvec.Arg[*jsonx.Object](c, 0))) },
		"anthropicMessagesHeaderFromIR": func(c *testvec.Case) {
			payload, _, err := writeHeader(tt.Header(c.Arg(0)), targetOptions(c.Arg(1)))
			c.Check(payload, err)
		},
		"anthropicMessagesConversationFromIR": func(c *testvec.Case) {
			conv, err := writeConversation(tt.Turns(c.Arg(0)), testvec.Arg[bool](c, 1))
			if err != nil {
				c.Check(nil, err)
				return
			}
			c.Check(jsonx.NewObject(jsonx.M("messages", arrayOf(conv.messages)), jsonx.M("system", arrayOf(conv.system))), nil)
		},
		"applyLastMessageCacheBreakpoint": func(c *testvec.Case) {
			items := tt.Objects(c.Arg(0))
			err := addMessageCacheBreakpoint(items)
			c.Check(tt.ObjectsValue(items), err)
		},
		"applyLastToolCacheBreakpoint":   testBreakpoint(addToolCacheBreakpoint),
		"applyLastSystemCacheBreakpoint": testBreakpoint(addSystemCacheBreakpoint),
	}
	registerReadRequestVectors(handlers)
	registerWriteEventsVectors(handlers)
	handlers["composeTranslation.anthropicMessages.anthropicMessages"] = testCompose(Target)
	handlers["routeAnthropicMessagesViaGeminiGenerateContent"] = testCompose(geminigeneratecontent.Target)
	testvec.RunWith(t, testvec.Options{Markers: tt.Markers(nil), Parallel: true}, handlers)
}

func targetSchema(schema *roundtrip.LazySchema) *jsonx.Object {
	obj := jsonx.NewObject()
	if schema.Text {
		obj.Set("text", true)
	}
	if len(schema.Fields) > 0 {
		fields := jsonx.NewObject()
		for _, field := range schema.Fields {
			child := targetSchema(field.Schema)
			if child.Len() == 1 && field.Schema.Text {
				fields.Set(field.Name, true)
			} else {
				fields.Set(field.Name, child)
			}
		}
		obj.Set("fields", fields)
	}
	if schema.Items != nil {
		obj.Set("items", targetSchema(schema.Items))
	}
	return obj
}

func testBreakpoint(apply func([]*jsonx.Object)) func(*testvec.Case) {
	return func(c *testvec.Case) {
		items := tt.Objects(c.Arg(0))
		apply(items)
		c.Check(tt.ObjectsValue(items), nil)
	}
}

func targetOptions(v any) composition.Options {
	obj, _ := v.(*jsonx.Object)
	limit := obj.Field("fallbackMaxOutputTokens")
	model, _ := obj.String("fallbackModel")
	return composition.Options{FallbackMaxOutputTokens: limit, FallbackMaxOutputTokensSet: limit != jsonx.Undefined, FallbackModel: model}
}

func testReadUsage(c *testvec.Case) {
	var counts inputCounts
	out := jsonx.NewArray()
	for _, v := range testvec.Arg[*jsonx.Array](c, 0).All() {
		u, _ := v.(*jsonx.Object)
		fields, err := readUsage(u, &counts)
		if err != nil {
			out.Append(testvec.ErrorOf(err))
		} else {
			out.Append(fields)
		}
	}
	c.Check(out, nil)
	got := jsonx.NewObject(jsonx.M("input", optionalCount(counts.input)), jsonx.M("cacheRead", optionalCount(counts.cacheRead)), jsonx.M("cacheWrite", optionalCount(counts.cacheWrite)))
	if diff := testvec.Diff(c.Field("counts"), testvec.AnyOrder(got)); diff != "" {
		c.Error(diff)
	}
}

func targetContext(obj *jsonx.Object) readContext {
	names := composition.ToolNames{Custom: tt.StringSet(obj.Field("customToolNames")), Original: map[string]composition.ToolIdentity{}}
	if original, ok := obj.Field("originalToolNames").(*testvec.Map); ok {
		for _, pair := range original.Entries {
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
	for name := range tt.StringSet(obj.Field("envelopedFunctionToolNames")) {
		enveloped.Add(name)
	}
	return readContext{names: names, enveloped: enveloped}
}

func testPrepareRequest(c *testvec.Case) {
	payload, ctx, err := prepareRequest(tt.Header(c.Arg(0)), tt.Turns(c.Arg(1)), targetOptions(c.Arg(2)))
	if err != nil || c.WantError() != nil {
		c.Check(nil, err)
		return
	}
	result, _ := c.Raw.Object("result")
	c.Diff("payload", result.Field("payload"), payload)
	want := targetContext(c.Decode(result.Field("context")).(*jsonx.Object))
	if !reflect.DeepEqual(want, ctx) {
		c.Errorf("context got %+v want %+v", ctx, want)
	}
}

type readerTurns struct {
	refs  *roundtrip.ReferenceBuilder
	turns *jsonx.Array
}

func (r *readerTurns) Builder() *roundtrip.ReferenceBuilder { return r.refs }
func (r *readerTurns) OnAssistantTurn(choice int, turn, state jsonx.Value) {
	leaves := jsonx.NewArray()
	var visit func(any, ir.Path)
	visit = func(value any, path ir.Path) {
		switch v := value.(type) {
		case *jsonx.Object:
			for k, child := range v.All() {
				visit(child, path.Join(k))
			}
		case *jsonx.Array:
			for i, child := range v.All() {
				visit(child, path.Join(i))
			}
		case *roundtrip.ReadField:
			leaves.Append(jsonx.NewObject(jsonx.M("path", tt.PathValue(path)), jsonx.M("kind", string(v.Kind)), jsonx.M("text", v.Text()), jsonx.M("valid", v.IsValid()), jsonx.M("textFragmentIds", tt.FragmentIDsValue(v.FragmentIDs()))))
		}
	}
	visit(state, nil)
	r.turns.Append(jsonx.NewObject(jsonx.M("choice", jsonx.Int(int64(choice))), jsonx.M("turn", turn), jsonx.M("fieldState", leaves)))
}

type streamProbe struct {
	slog.Handler
	out      testvec.Stream
	pulls    []int
	closed   bool
	warnings [][]string
}

func (p *streamProbe) Handle(_ context.Context, r slog.Record) error {
	p.warnings = append(p.warnings, []string{r.Message})
	return nil
}
func (p *streamProbe) logger() *slog.Logger {
	p.Handler = slog.DiscardHandler
	return slog.New(p)
}
func (p *streamProbe) Enabled(_ context.Context, level slog.Level) bool {
	return level >= slog.LevelWarn
}

type frameFailure struct{ info *testvec.Error }

func (e frameFailure) Error() string     { return e.info.Message }
func (e frameFailure) ErrorName() string { return e.info.Name }

func (p *streamProbe) frames(input *testvec.Stream) composition.Frames {
	return func(yield func(common.ProtocolFrame[*jsonx.Object], error) bool) {
		for _, v := range input.Items {
			p.pulls = append(p.pulls, len(p.out.Items))
			frame := v.(*jsonx.Object)
			event, _ := frame.Object("event")
			if !yield(common.ProtocolFrame[*jsonx.Object]{Event: event, Done: frame.Field("type") == "done"}, nil) {
				p.closed = true
				return
			}
		}
		p.pulls = append(p.pulls, len(p.out.Items))
		if input.Err != nil {
			yield(common.ProtocolFrame[*jsonx.Object]{}, frameFailure{input.Err})
		}
	}
}
func (p *streamProbe) check(c *testvec.Case, raw *jsonx.Object) {
	c.Diff("result", raw.Field("result"), &p.out)
	c.Diff("observed", raw.Field("observed"), jsonx.NewObject(jsonx.M("pulls", testvec.Normalize(p.pulls)), jsonx.M("closed", p.closed)))
	if raw.Has("warnings") || len(p.warnings) > 0 {
		c.Diff("warnings", raw.Field("warnings"), p.warnings)
	}
}
func testReadEvents(c *testvec.Case) {
	turns := &readerTurns{roundtrip.NewReferenceBuilder(), jsonx.NewArray()}
	ctx := targetContext(testvec.Arg[*jsonx.Object](c, 1))
	var probe streamProbe
	ctx.logger = probe.logger()
	take, _ := jsonx.ReadSafeInteger(c.Field("take"))
	for record, err := range readEvents(probe.frames(testvec.Arg[*testvec.Stream](c, 0)), ctx, turns) {
		if err != nil {
			probe.out.Err = testvec.ErrorOf(err)
			break
		}
		probe.out.Items = append(probe.out.Items, tt.RecordValue(record))
		if int64(len(probe.out.Items)) == take {
			break
		}
	}
	probe.check(c, c.Raw)
	c.Diff("assistantTurns", c.Raw.Field("assistantTurns"), turns.turns)
	c.Diff("fragments", c.Raw.Field("fragments"), turns.refs.Fragments())
}

func TestTargetFallbackAndStops(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		options composition.Options
		want    int64
	}{
		{composition.Options{}, 32768},
		{composition.Options{FallbackMaxOutputTokens: jsonx.Int(0), FallbackMaxOutputTokensSet: true}, 0},
		{composition.Options{FallbackMaxOutputTokens: jsonx.Int(42), FallbackMaxOutputTokensSet: true}, 42},
	} {
		request := ir.Header{Settings: parsedObject(t, `{"stream":true,"stop":"bad"}`)}
		result, err := Target.Write(request, nil, tc.options)
		if err != nil {
			t.Fatal(err)
		}
		if result.Payload.Field("max_tokens") != jsonx.Int(tc.want) || !jsonx.Equal(result.Payload.Field("stop_sequences"), jsonx.NewArray("b", "a", "d")) {
			t.Fatalf("payload %s", common.JSONText(result.Payload))
		}
	}
	_, err := Target.Write(ir.Header{Settings: parsedObject(t, `{"stream":true,"stop":null}`)}, nil, composition.Options{})
	checkError(t, err, "TypeError", "settings.stop is not iterable")
}

func TestTargetNullSchema(t *testing.T) {
	t.Parallel()
	tool := parsedObject(t, `{"type":"function","name":"f","parameters":null}`)
	request := ir.Header{Settings: parsedObject(t, `{"stream":true}`), Tools: []*jsonx.Object{tool}}
	_, tools, err := writeHeader(request, composition.Options{})
	if err != nil || len(tools) != 1 || !jsonx.Equal(tools[0].Field("input_schema"), parsedObject(t, `{"type":"object","properties":{}}`)) {
		t.Fatalf("tools %v, err %v", tools, err)
	}
	_, err = Target.Write(request, nil, composition.Options{})
	checkError(t, err, "TypeError", "Cannot read properties of null (reading 'oneOf')")
}

func TestTargetEmptyLazyAssistant(t *testing.T) {
	t.Parallel()
	text := jsonx.NewText(jsonx.BlobChunk(jsonx.BlobRef{Encoding: jsonx.BlobUTF8, FileKey: "empty"}))
	message := jsonx.NewObject(jsonx.M("type", "message"), jsonx.M("content", jsonx.NewArray(textBlock(text))))
	conv, err := writeConversation([]ir.Turn{{Kind: ir.AssistantTurn, Items: []*jsonx.Object{message}}}, true)
	if err != nil || len(conv.messages) != 1 || conv.messages[0].Field("content") != "" {
		t.Fatalf("conversation %v, err %v", conv, err)
	}
}

func TestTargetUndefinedUserPart(t *testing.T) {
	t.Parallel()
	item := clientMessage("user", jsonx.NewArray(jsonx.Undefined))
	turns := []ir.Turn{{Kind: ir.ClientTurn, Items: []*jsonx.Object{item}}}
	_, err := Target.Write(ir.Header{Settings: parsedObject(t, `{"stream":true}`)}, turns, composition.Options{})
	checkError(t, err, "TypeError", "Cannot read properties of undefined (reading 'type')")
}

func TestTargetImageSource(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ media, block string }{
		{`{"source_kind":"base64","media_type":null,"data":"QQ=="}`, `{"type":"image","source":{"type":"base64","media_type":"application/octet-stream","data":"QQ=="}}`},
		{`{"source_kind":"unknown"}`, `{"type":"image"}`},
		{`{"source_kind":"url","url":null}`, ""},
	} {
		t.Run(tc.media, func(t *testing.T) {
			t.Parallel()
			item := clientMessage("user", jsonx.NewArray(jsonx.NewObject(jsonx.M("type", "image"), jsonx.M("image", parsedObject(t, tc.media)))))
			conv, err := writeConversation([]ir.Turn{{Kind: ir.ClientTurn, Items: []*jsonx.Object{item}}}, true)
			if tc.block == "" {
				checkError(t, err, "TypeError", "Cannot read properties of null (reading 'chunks')")
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			content, _ := conv.messages[0].Array("content")
			if !jsonx.Equal(content.At(0), parsedObject(t, tc.block)) {
				t.Fatal(common.JSONText(content))
			}
		})
	}
}

func TestTargetAssistantValues(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ item, block string }{
		{`{"type":"reasoning","summary":[1]}`, `{"type":"thinking","thinking":"1","signature":""}`},
		{`{"type":"reasoning","summary":"hi"}`, `{"type":"thinking","thinking":"hi","signature":""}`},
		{`{"type":"function_call","call_id":"c","name":"f","arguments":1}`, `{"type":"tool_use","id":"c","name":"f","input":1,"cache_control":{"type":"ephemeral"}}`},
		{`{"type":"function_call","call_id":"c","name":"f","arguments":false}`, `{"type":"tool_use","id":"c","name":"f","input":false,"cache_control":{"type":"ephemeral"}}`},
		{`{"type":"function_call","call_id":"c","name":"f","arguments":null}`, `{"type":"tool_use","id":"c","name":"f","input":{"raw_arguments":null},"cache_control":{"type":"ephemeral"}}`},
		{`{"type":"function_call","call_id":"c","name":"f","arguments":{"a":1}}`, `{"type":"tool_use","id":"c","name":"f","input":{"raw_arguments":{"a":1}},"cache_control":{"type":"ephemeral"}}`},
	} {
		t.Run(tc.item, func(t *testing.T) {
			t.Parallel()
			turn := ir.Turn{Kind: ir.AssistantTurn, Items: []*jsonx.Object{parsedObject(t, tc.item)}}
			got, err := Target.Write(ir.Header{Settings: parsedObject(t, `{"stream":true}`)}, []ir.Turn{turn}, composition.Options{})
			if err != nil {
				t.Fatal(err)
			}
			content := ir.ValueAt(got.Payload, ir.Path{"messages", 0, "content"})
			if !jsonx.Equal(content, jsonx.NewArray(parsedObject(t, tc.block))) {
				t.Fatal(common.JSONText(content))
			}
		})
	}
}

func TestTargetContentErrors(t *testing.T) {
	t.Parallel()
	const user = `{"type":"message","role":"user","content":`
	const assistant = `{"type":"message","content":`
	const missingChunks = "Cannot read properties of undefined (reading 'chunks')"
	const missingHead = "Cannot read properties of undefined (reading '0')"
	const nullMap = "Cannot read properties of null (reading 'map')"
	for _, tc := range []struct {
		kind          ir.TurnKind
		item, message string
	}{
		{ir.ClientTurn, user + `[{"type":"text"}]}`, "Cannot read properties of undefined (reading 'length')"},
		{ir.AssistantTurn, assistant + `[{"type":"text"}]}`, missingChunks},
		{ir.AssistantTurn, assistant + `[{"type":"text","text":1}]}`, "Cannot read properties of undefined (reading 'some')"},
		{ir.ClientTurn, user + `null}`, "item.content is not iterable"},
		{ir.AssistantTurn, assistant + `1}`, "item.content.map is not a function"},
		{ir.AssistantTurn, assistant + `"hi"}`, "item.content.map is not a function"},
		{ir.AssistantTurn, assistant + `[{"type":"text","text":{"chunks":1}}]}`, "value.chunks.some is not a function"},
		{ir.AssistantTurn, `{"type":"reasoning","summary":null}`, "item.summary is not iterable (cannot read property null)"},
		{ir.AssistantTurn, `{"type":"reasoning","summary":false}`, "Spread syntax requires ...iterable[Symbol.iterator] to be a function"},
		{ir.ClientTurn, user + `[{"type":"audio"}]}`, "Cannot read properties of undefined (reading 'media_type')"},
		{ir.ClientTurn, user + `[{"type":"document"}]}`, "Cannot read properties of undefined (reading 'source')"},
		{ir.AssistantTurn, assistant + `null}`, "Cannot read properties of null (reading 'length')"},
		{ir.ClientTurn, `{"type":"instruction","content":null}`, nullMap},
		{ir.ClientTurn, user + `[{"type":"document","document":{"source":{"source_kind":"content","content":null}}}]}`, nullMap},
		{ir.ClientTurn, user + `[{"type":"image","image":{"source_kind":"data","data":null}}]}`, "Cannot read properties of null (reading 'chunks')"},
		{ir.ClientTurn, user + `[{"type":"image","image":{"source_kind":"url","url":1}}]}`, missingHead},
		{ir.ClientTurn, user + `[{"type":"file","file":{"source_kind":"url","url":1}}]}`, missingHead},
		{ir.ClientTurn, user + `[{"type":"file","file":{"source_kind":"foo"}}]}`, "Cannot read properties of undefined (reading 'type')"},
		{ir.ClientTurn, user + `[{"type":"document","document":{"source":{"source_kind":"foo"}}}]}`, "Cannot read properties of undefined (reading 'map')"},
	} {
		t.Run(tc.item, func(t *testing.T) {
			t.Parallel()
			turn := ir.Turn{Kind: tc.kind, Items: []*jsonx.Object{parsedObject(t, tc.item)}}
			_, err := Target.Write(ir.Header{Settings: parsedObject(t, `{"stream":true}`)}, []ir.Turn{turn}, composition.Options{})
			checkError(t, err, "TypeError", tc.message)
		})
	}
}

func TestTargetClientRolesAndToolResults(t *testing.T) {
	t.Parallel()
	other := parsedObject(t, `{"type":"message","role":"other","content":[{"type":"text","text":"foo"}]}`)
	got, err := Target.Write(ir.Header{Settings: parsedObject(t, `{"stream":true}`)}, []ir.Turn{{Kind: ir.ClientTurn, Items: []*jsonx.Object{other}}}, composition.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !jsonx.Equal(got.Payload.Field("messages"), jsonx.NewArray()) || ir.ValueAt(got.Payload, ir.Path{"system", 0, "text"}) != "foo" {
		t.Fatal(common.JSONText(got.Payload))
	}
	video := parsedObject(t, `{"type":"video","image":{"source_kind":"file","file_id":"x"}}`)
	output := jsonx.NewArray(video)
	result, err := toolResultContent(output)
	if err != nil || !jsonx.Equal(result, jsonx.NewArray(parsedObject(t, `{"type":"image","source":{"type":"file","file_id":"x"}}`))) {
		t.Fatalf("result %v, err %v", result, err)
	}
	_, err = writeConversation([]ir.Turn{{Kind: ir.ClientTurn, Items: []*jsonx.Object{clientMessage("user", output)}}}, true)
	checkError(t, err, "TranslateInputException", "Invalid 'video' content part.")
	video.Delete("image")
	_, err = toolResultContent(output)
	checkError(t, err, "TypeError", "Cannot read properties of undefined (reading 'source_kind')")
	_, err = toolResultContent(nil)
	checkError(t, err, "TypeError", "output is not iterable")
}

func TestTargetRestoredNullBlock(t *testing.T) {
	t.Parallel()
	restored := &ir.Restored{Turn: parsedObject(t, `{"role":"assistant","content":[null]}`), SourceCallIDs: []any{}}
	_, err := Target.Write(ir.Header{Settings: parsedObject(t, `{"stream":true}`)}, []ir.Turn{{Kind: ir.RestoredTurn, Restored: restored}}, composition.Options{})
	checkError(t, err, "TypeError", "Cannot read properties of null (reading 'type')")
}

func TestHeaderToolSelection(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ tools, kind, message string }{
		{"null", "TypeError", "Cannot read properties of null (reading 'length')"},
		{"[null]", "TypeError", "Cannot read properties of null (reading 'type')"},
		{`[{"type":"function","name":"other"}]`, "TranslateInputException", "Anthropic Messages cannot express an allowed_tools auto subset of 1 tools."},
	} {
		request := ir.Header{Settings: parsedObject(t, `{"stream":true,"stop":false}`), Tools: []*jsonx.Object{parsedObject(t, `{"type":"function","name":"f"}`)}, ToolChoice: parsedObject(t, `{"type":"allowed_tools","mode":"auto","tools":`+tc.tools+`}`)}
		_, _, err := writeHeader(request, composition.Options{})
		checkError(t, err, tc.kind, tc.message)
	}
	settings := parsedObject(t, `{"stream":true}`)
	settings.Define("reasoning_budget", jsonx.Undefined)
	settings.Define("stop", jsonx.Undefined)
	_, _, err := writeHeader(tt.Header(parsedObject(t, `{"settings":{"stream":true},"tool_choice":null}`)), composition.Options{})
	checkError(t, err, "TypeError", "Cannot read properties of null (reading 'type')")
	header, _, err := writeHeader(ir.Header{Settings: settings, ToolChoice: "hi"}, composition.Options{})
	if err != nil || !jsonx.Equal(header, parsedObject(t, `{"max_tokens":32768,"stream":true}`)) {
		t.Fatalf("header %v, err %v", header, err)
	}
}

func TestToolCacheFalsyType(t *testing.T) {
	t.Parallel()
	for _, kind := range []any{false, jsonx.Int(0)} {
		tool := jsonx.NewObject(jsonx.M("type", kind))
		addToolCacheBreakpoint([]*jsonx.Object{tool})
		if !jsonx.Equal(tool.Field("cache_control"), parsedObject(t, `{"type":"ephemeral"}`)) {
			t.Fatal(common.JSONText(tool))
		}
	}
}

func TestConversationChunkValues(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{`{"chunks":[]}`, `{"chunks":1}`} {
		item := parsedObject(t, `{"type":"message","role":"user","content":[{"type":"image","image":{"source_kind":"data","data":`+raw+`}},{"type":"file","file":{"source_kind":"url","url":`+raw+`}}]}`)
		turn := ir.Turn{Kind: ir.ClientTurn, Items: []*jsonx.Object{item}}
		conv, err := writeConversation([]ir.Turn{turn}, true)
		if err != nil {
			t.Fatal(err)
		}
		want := `[{"type":"image","source":{"type":"base64","media_type":"application/octet-stream","data":` + raw + `}},{"type":"document","source":{"type":"url","url":` + raw + `}}]`
		if got := common.JSONText(conv.messages[0].Field("content")); got != want {
			t.Errorf("content %s", got)
		}
		item.Set("content", jsonx.NewArray(parsedObject(t, `{"type":"image","image":{"source_kind":"url","url":`+raw+`}}`)))
		_, err = writeConversation([]ir.Turn{turn}, true)
		checkError(t, err, "TranslateInputException", "Messages image input requires an http or https URL, got '<lazy-text>'.")
	}
	msg := parsedObject(t, `{"type":"message","content":[{"type":"text","text":{"chunks":[]}}]}`)
	conv, err := writeConversation([]ir.Turn{{Kind: ir.AssistantTurn, Items: []*jsonx.Object{msg}}}, true)
	if err != nil || conv.messages[0].Field("content") != "" {
		t.Fatalf("conversation %v, error %v", conv, err)
	}
}

func TestConversationUnknownMedia(t *testing.T) {
	t.Parallel()
	file := parsedObject(t, `{"type":"file","file":{"source_kind":"foo"}}`)
	document := parsedObject(t, `{"type":"document","document":{"source":{"source_kind":"media","media":{"source_kind":"bad"}}}}`)
	tool := parsedObject(t, `{"type":"tool_result","call_id":"x"}`)
	tool.Set("output", jsonx.NewArray(file, document))
	user := clientMessage("user", jsonx.NewArray(document))
	turn := ir.Turn{Kind: ir.ClientTurn, Items: []*jsonx.Object{tool, user}}
	conv, err := writeConversation([]ir.Turn{turn}, true)
	if err != nil {
		t.Fatal(err)
	}
	content := conv.messages[0].Field("content")
	if got := common.JSONText(content); got != `[{"type":"tool_result","tool_use_id":"x","content":[null,{}]},{}]` {
		t.Fatal(got)
	}
	if ir.ValueAt(content, ir.Path{0, "content", 0}) != jsonx.Undefined {
		t.Fatal("expected undefined file block")
	}
	tool.Set("output", jsonx.NewArray(parsedObject(t, `{"type":"document"}`)))
	_, err = writeConversation([]ir.Turn{turn}, true)
	checkError(t, err, "TypeError", "Cannot read properties of undefined (reading 'source')")
	turn.Items = []*jsonx.Object{user}
	user.Set("content", "hi")
	_, err = writeConversation([]ir.Turn{turn}, true)
	checkError(t, err, "TranslateInputException", "Invalid 'undefined' content part.")
}
