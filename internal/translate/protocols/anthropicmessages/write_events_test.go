package anthropicmessages

import (
	"cmp"
	"slices"
	"strconv"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/anthropicmessages"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
	tt "github.com/XiaoMengXinX/Floway-Go/internal/translate/translatetest"
)

func registerWriteEventsVectors(handlers testvec.Handlers) {
	handlers["writeAnthropicMessagesEvents"] = testWriteEvents
	handlers["usageFromIR"] = func(c *testvec.Case) {
		c.Check(writeUsage(testvec.Arg[*jsonx.Object](c, 0)))
	}
	handlers["anthropicMessagesErrorFromIR"] = func(c *testvec.Case) {
		c.Check(writeError(testvec.Arg[*jsonx.Object](c, 0)), nil)
	}
	handlers["anthropicMessagesErrorEnvelope"] = func(c *testvec.Case) {
		response := Source.WriteError(testvec.Arg[*jsonx.Object](c, 0), 503)
		result := jsonx.NewObject(jsonx.M("body", response.Body))
		if response.Status != 0 {
			result.Set("status", jsonx.Int(int64(response.Status)))
		}
		c.Check(result, nil)
	}
}

type writerTurns struct {
	refs     *roundtrip.ReferenceBuilder
	sidecars *jsonx.Array
}

func (w *writerTurns) Builder() *roundtrip.ReferenceBuilder { return w.refs }

func (w *writerTurns) EncodeSidecar(choice int, digest []byte, turn, state jsonx.Value, text roundtrip.TextPlacements) (string, error) {
	byID, err := roundtrip.EmittedFieldPlacements(turn, state, text)
	if err != nil {
		return "", err
	}
	leaves, placements := jsonx.NewArray(), jsonx.NewArray()
	blocks, _ := state.(*jsonx.Object).Array("content")
	for i, item := range blocks.All() {
		block, _ := item.(*jsonx.Object)
		for key, value := range block.All() {
			field := value.(*roundtrip.EmittedField)
			id := jsonx.Int(int64(field.ID()))
			leaves.Append(jsonx.NewObject(
				jsonx.M("path", tt.PathValue(ir.Path{"content", i, key})),
				jsonx.M("kind", string(field.Kind)), jsonx.M("text", field.Text()), jsonx.M("emittedFieldId", id),
			))
			if p, ok := byID[field.ID()]; ok {
				placements.Append(jsonx.NewObject(jsonx.M("emittedFieldId", id),
					jsonx.M("enclosingText", p.EnclosingText), jsonx.M("offset", jsonx.Int(int64(p.Offset)))))
			}
		}
	}
	w.sidecars.Append(jsonx.NewObject(
		jsonx.M("choice", jsonx.Int(int64(choice))), jsonx.M("sourceTurnDigest", digest),
		jsonx.M("turn", turn), jsonx.M("contentState", leaves), jsonx.M("placements", placements),
	))
	return "SC" + strconv.Itoa(choice), nil
}

func (w *writerTurns) fragmentPlacements() *jsonx.Array {
	type fragment struct {
		id int
		roundtrip.FragmentPlacement
	}
	var fragments []fragment
	for id := range w.refs.Fragments() {
		if p, ok := w.refs.Placement(id); ok {
			fragments = append(fragments, fragment{id, p})
		}
	}
	slices.SortStableFunc(fragments, func(a, b fragment) int {
		return cmp.Or(cmp.Compare(a.FieldID, b.FieldID), cmp.Compare(a.Start, b.Start))
	})
	result := jsonx.NewArray()
	for _, f := range fragments {
		result.Append(jsonx.NewObject(
			jsonx.M("fragmentId", jsonx.Int(int64(f.id))), jsonx.M("emittedFieldId", jsonx.Int(int64(f.FieldID))),
			jsonx.M("start", jsonx.Int(int64(f.Start))), jsonx.M("endExclusive", jsonx.Int(int64(f.EndExclusive))),
		))
	}
	return result
}

func (p *streamProbe) records(input *testvec.Stream) composition.Records {
	return func(yield func(ir.Record, error) bool) {
		for _, item := range input.Items {
			p.pulls = append(p.pulls, len(p.out.Items))
			if !yield(tt.Record(item), nil) {
				p.closed = true
				return
			}
		}
		p.pulls = append(p.pulls, len(p.out.Items))
		if input.Err != nil {
			yield(nil, frameFailure{input.Err})
		}
	}
}

func testWriteEvents(c *testvec.Case) {
	turns := &writerTurns{roundtrip.NewReferenceBuilder(), jsonx.NewArray()}
	field := roundtrip.NewReadField(roundtrip.TextField)
	for _, fragment := range testvec.Field[*jsonx.Array](c, "fragments").All() {
		if _, err := turns.refs.AppendRead(field, fragment.(string)); err != nil {
			c.Fatal(err)
		}
	}
	options := eventOptions{generateID: func(prefix wire.IDPrefix) string { return string(prefix) + "_0102030405060708090a0b0c" }}
	opts := testvec.Arg[*jsonx.Object](c, 1)
	if id, ok := opts.String("id"); ok {
		options.id = &id
	}
	if suffix, ok := opts.String("parseToolArgumentsSuffix"); ok {
		options.parseToolArguments = func(text string) (jsonx.Value, error) {
			return jsonx.Parse(jsonx.Concat(text, suffix))
		}
	}
	var probe streamProbe
	records := probe.records(testvec.Arg[*testvec.Stream](c, 0))
	take, _ := jsonx.ReadSafeInteger(c.Field("take"))
	for frame, err := range writeEvents(records, turns, options) {
		if err != nil {
			probe.out.Err = testvec.ErrorOf(err)
			break
		}
		if frame.Done {
			c.Fatal("unexpected done frame")
		}
		probe.out.Items = append(probe.out.Items, jsonx.NewObject(jsonx.M("type", "event"), jsonx.M("event", frame.Event)))
		if int64(len(probe.out.Items)) == take {
			break
		}
	}
	probe.check(c, c.Raw)
	c.Diff("sidecars", c.Raw.Field("sidecars"), turns.sidecars)
	c.Diff("fragmentPlacements", c.Raw.Field("fragmentPlacements"), turns.fragmentPlacements())
}

func TestWriteEventsStopDuringFinish(t *testing.T) {
	t.Parallel()
	turns := &writerTurns{roundtrip.NewReferenceBuilder(), jsonx.NewArray()}
	var closed bool
	records := func(yield func(ir.Record, error) bool) {
		defer func() { closed = true }()
		if !yield(ir.Write{Kind: ir.Assign, Path: ir.Path{"model"}, Value: "m"}, nil) ||
			!yield(ir.Start{}, nil) || !yield(ir.Finish{Status: ir.Completed}, nil) {
			return
		}
		t.Fatal("pulled another record after the consumer stopped")
	}
	frames := Source.WriteEvents(nil, records, turns, composition.Options{})
	if closed {
		t.Fatal("input consumed before iteration")
	}
	var events []string
	for frame, err := range frames {
		if err != nil {
			t.Fatal(err)
		}
		kind, _ := frame.Event.String("type")
		events = append(events, kind)
		if kind == "content_block_start" {
			break
		}
	}
	if !closed || !slices.Equal(events, []string{"message_start", "content_block_start"}) {
		t.Fatalf("closed=%v events=%v", closed, events)
	}
}

func writeRecords(t *testing.T, records ...ir.Record) ([]*jsonx.Object, error) {
	t.Helper()
	id := "id"
	input := func(yield func(ir.Record, error) bool) {
		for _, r := range []ir.Record{
			ir.Write{Kind: ir.Initialize, Path: ir.ChoicePath(0), Value: parsedObject(t, `{"items":[]}`)},
			ir.Write{Kind: ir.Assign, Path: ir.Path{"model"}, Value: "m"}, ir.Start{ID: &id},
		} {
			if !yield(r, nil) {
				return
			}
		}
		for _, r := range records {
			if !yield(r, nil) {
				return
			}
		}
	}
	turns := &writerTurns{roundtrip.NewReferenceBuilder(), jsonx.NewArray()}
	var events []*jsonx.Object
	for frame, err := range Source.WriteEvents(nil, input, turns, composition.Options{}) {
		if err != nil {
			return events, err
		}
		events = append(events, frame.Event)
	}
	return events, nil
}

func TestWriteBlockFailureTiming(t *testing.T) {
	t.Parallel()
	first, second, third := ir.ItemPath(0, 0), ir.ItemPath(0, 1), ir.ItemPath(0, 2)
	open := ir.Write{Kind: ir.Initialize, Path: first, Value: parsedObject(t, `{"type":"function_call","name":"f","arguments":"","call_id":"id"}`)}
	for _, arg := range []string{"[]", "[1"} {
		t.Run(arg, func(t *testing.T) {
			t.Parallel()
			events, err := writeRecords(t, open, ir.Write{Kind: ir.Append, Path: first.Join("arguments"), Value: arg}, ir.ItemEnd{Status: ir.Incomplete}, ir.Ping{}, ir.Failure{Error: parsedObject(t, `{"message":"later"}`)})
			checkError(t, err, "TypeError", "Expected a JSON object")
			if len(events) != 3 || events[2].Field("type") != "content_block_delta" {
				t.Fatalf("events %v", events)
			}
		})
	}
	events, err := writeRecords(t, open, ir.Write{Kind: ir.Append, Path: first.Join("arguments"), Value: "{}"}, ir.ItemEnd{},
		ir.Write{Kind: ir.Initialize, Path: second, Value: parsedObject(t, `{"type":"function_call","name":"a","arguments":""}`)},
		ir.Write{Kind: ir.Append, Path: second.Join("arguments"), Value: "{}"},
		ir.Write{Kind: ir.Initialize, Path: third, Value: parsedObject(t, `{"type":"function_call","name":"","arguments":""}`)},
		ir.Write{Kind: ir.Assign, Path: second.Join("call_id"), Value: "a"})
	checkError(t, err, "TypeError", "Completed tool calls require a name")
	if len(events) != 3 || events[2].Field("type") != "content_block_delta" {
		t.Fatalf("events %v", events)
	}
}

func TestWriteEmptyAppends(t *testing.T) {
	t.Parallel()
	first, second, third := ir.ItemPath(0, 0), ir.ItemPath(0, 1), ir.ItemPath(0, 2)
	events, err := writeRecords(t,
		ir.Write{Kind: ir.Initialize, Path: first, Value: parsedObject(t, `{"type":"message","content":[]}`)},
		ir.Write{Kind: ir.Initialize, Path: first.Join("content", 0), Value: textBlock("")},
		ir.Write{Kind: ir.Append, Path: first.Join("content", 0, "text"), Value: ""},
		ir.Write{Kind: ir.Initialize, Path: second, Value: parsedObject(t, `{"type":"reasoning","summary":[""]}`)},
		ir.Write{Kind: ir.Append, Path: second.Join("summary", 0), Value: ""},
		ir.Write{Kind: ir.Initialize, Path: third, Value: parsedObject(t, `{"type":"function_call","name":"a","call_id":"a","arguments":""}`)},
		ir.Write{Kind: ir.Append, Path: third.Join("arguments"), Value: ""},
		ir.Failure{Error: parsedObject(t, `{"message":"stop"}`)})
	if err != nil || len(events) != 8 {
		t.Fatalf("events %v, err %v", events, err)
	}
	for i, want := range []struct{ kind, key string }{{"text_delta", "text"}, {"thinking_delta", "thinking"}, {"input_json_delta", "partial_json"}} {
		delta, _ := events[2+i*2].Object("delta")
		if events[1+i*2].Field("type") != "content_block_start" || delta.Field("type") != want.kind || delta.Field(want.key) != "" {
			t.Errorf("delta %d = %v", i, delta)
		}
	}
}

func TestWriteChoiceFields(t *testing.T) {
	t.Parallel()
	events, err := writeRecords(t, ir.Write{Kind: ir.Assign, Path: ir.Path{"choices"}, Value: jsonx.NewArray()}, ir.Ping{})
	checkError(t, err, "Error", "Messages cannot represent multiple choices")
	if len(events) != 1 {
		t.Fatalf("events %v", events)
	}
	events, err = writeRecords(t, ir.Write{Kind: ir.Assign, Path: ir.ChoicePath(0).Join("refusal_details"), Value: parsedObject(t, `{"explanation":"why","category":"x"}`)}, ir.ChoiceEnd{FinishReason: ir.FinishContentFilter}, ir.Finish{Status: ir.Completed})
	if err != nil {
		t.Fatal(err)
	}
	delta, _ := events[len(events)-2].Object("delta")
	encoded, err := jsonx.Encode(delta.Field("stop_details"))
	if err != nil || string(encoded) != `{"type":"refusal","explanation":"why","category":"x"}` {
		t.Fatalf("stop_details %s, %v", encoded, err)
	}
}

func TestWritePartBeforeTextInitialization(t *testing.T) {
	t.Parallel()
	item := ir.ItemPath(0, 0)
	part := item.Join("content", 0)
	for _, kind := range []string{"text", "refusal", "audio"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			events, err := writeRecords(t,
				ir.Write{Kind: ir.Initialize, Path: item, Value: parsedObject(t, `{"type":"message","content":[]}`)},
				ir.Write{Kind: ir.Initialize, Path: part, Value: jsonx.NewObject(jsonx.M("type", kind))},
				ir.Ping{})
			field := "length"
			if kind == "audio" {
				field = "transcript"
			}
			checkError(t, err, "TypeError", "Cannot read properties of undefined (reading '"+field+"')")
			if len(events) != 1 || events[0].Field("type") != "message_start" {
				t.Fatalf("events %v", events)
			}
		})
	}
}

func TestWriteLateFunctionFields(t *testing.T) {
	t.Parallel()
	item := ir.ItemPath(0, 0)
	for _, tc := range []struct {
		start  string
		late   ir.Write
		events int
	}{
		{`{"type":"function_call","call_id":"c","arguments":""}`, ir.Write{Kind: ir.Assign, Path: item.Join("name"), Value: "f"}, 8},
		{`{"type":"function_call","call_id":"c","name":"f"}`, ir.Write{Kind: ir.Initialize, Path: item.Join("arguments"), Value: ""}, 9},
	} {
		t.Run(tc.start, func(t *testing.T) {
			t.Parallel()
			events, err := writeRecords(t,
				ir.Write{Kind: ir.Initialize, Path: item, Value: parsedObject(t, tc.start)}, tc.late,
				ir.Write{Kind: ir.Append, Path: item.Join("arguments"), Value: "{}"},
				ir.ItemEnd{}, ir.ChoiceEnd{FinishReason: ir.FinishToolCalls}, ir.Finish{Status: ir.Completed})
			if err != nil || len(events) != tc.events || events[len(events)-1].Field("type") != "message_stop" {
				t.Fatalf("%d events, err %v", len(events), err)
			}
			block, _ := events[1].Object("content_block")
			if block.Field("type") != "tool_use" || block.Has("name") != (tc.late.Kind == ir.Initialize) {
				t.Fatalf("block %v", block)
			}
			if tc.late.Kind == ir.Initialize && !jsonx.Equal(events[2].Field("delta"), parsedObject(t, `{"type":"input_json_delta"}`)) {
				t.Fatalf("first delta %v", events[2])
			}
			if ir.ValueAt(events[tc.events-6], ir.Path{"delta", "partial_json"}) != "{}" {
				t.Fatal("missing arguments delta")
			}
		})
	}
}
