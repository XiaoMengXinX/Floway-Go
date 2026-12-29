package geminigeneratecontent

import (
	"context"
	"errors"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
)

func TestConcurrentReaders(t *testing.T) {
	request, err := Target.Write(ir.Header{Settings: jsonx.NewObject(jsonx.M("stream", true))}, nil, composition.Options{FallbackModel: "fallback"})
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"first", "second"} {
		t.Run(text, func(t *testing.T) {
			t.Parallel()
			p := &streamProbe{refs: roundtrip.NewReferenceBuilder(), turns: jsonx.NewArray()}
			frames := func(yield func(common.ProtocolFrame[*jsonx.Object], error) bool) {
				candidate := jsonx.NewObject(
					jsonx.M("index", jsonx.Int(9)),
					jsonx.M("content", wireContent("model", jsonx.NewArray(wireText(text)))),
					jsonx.M("finishReason", "STOP"),
				)
				yield(common.EventFrame(jsonx.NewObject(jsonx.M("candidates", jsonx.NewArray(candidate)))), nil)
			}
			var finish bool
			for record, err := range request.ReadEvents(frames, p) {
				if err != nil {
					t.Fatal(err)
				}
				if end, ok := record.(ir.Finish); ok {
					finish = end.Status == ir.Completed
				}
			}
			if !finish || p.turns.Len() != 1 || len(p.refs.Fragments()) != 1 || p.refs.Fragments()[0] != text {
				t.Fatalf("finish=%t, turns=%d, fragments=%v", finish, p.turns.Len(), p.refs.Fragments())
			}
		})
	}
}

func TestStopDuringChoiceEnd(t *testing.T) {
	t.Parallel()
	received := false
	closed := false
	records := func(yield func(ir.Record, error) bool) {
		defer func() { closed = true }()
		for _, record := range []ir.Record{
			ir.Write{Kind: ir.Assign, Path: ir.Path{"model"}, Value: "m"},
			ir.Start{},
			ir.Write{Kind: ir.Initialize, Path: ir.ChoicePath(0), Value: jsonx.NewObject(jsonx.M("items", jsonx.NewArray()))},
			ir.ChoiceEnd{Choice: 0, FinishReason: ir.FinishStop},
		} {
			if !yield(record, nil) {
				return
			}
		}
		t.Error("reader pulled past choice end")
	}
	p := &streamProbe{refs: roundtrip.NewReferenceBuilder(), turns: jsonx.NewArray()}
	for frame, err := range Source.WriteEvents(jsonx.NewObject(), records, p, composition.Options{}) {
		if err != nil {
			t.Fatal(err)
		}
		signature := ir.ValueAt(frame.Event, ir.Path{"candidates", 0, "content", "parts", 0, "thoughtSignature"})
		if signature != "SC0" {
			t.Fatalf("unexpected carrier %v", signature)
		}
		received = true
		break
	}
	if !closed || !received {
		t.Fatal("expected input to close synchronously")
	}
}

func TestStreamCancellationCause(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancelCause(t.Context())
	cause := errors.New("client disconnected")
	defer cancel(nil)
	frames := func(yield func(common.ProtocolFrame[*jsonx.Object], error) bool) {
		if !yield(common.EventFrame(jsonx.NewObject(jsonx.M("modelVersion", "m"))), nil) {
			return
		}
		cancel(cause)
		yield(common.ProtocolFrame[*jsonx.Object]{}, context.Cause(ctx))
	}
	p := &streamProbe{refs: roundtrip.NewReferenceBuilder(), turns: jsonx.NewArray()}
	records := ReadContext{}.ReadEvents(frames, p)
	var got error
	for _, err := range Source.WriteEvents(jsonx.NewObject(), records, p, composition.Options{}) {
		if err == nil {
			t.Fatal("unexpected frame")
		}
		got = err
	}
	if got != cause {
		t.Fatalf("got %v, want cancellation cause", got)
	}
}

func TestInvalidStreamFields(t *testing.T) {
	for _, tc := range []struct{ name, event, want string }{
		{"call", `{"candidates":[{"content":{"parts":[{"functionCall":null}]},"finishReason":"STOP"}]}`, "Cannot read properties of null (reading 'name')"},
		{"call name", `{"candidates":[{"content":{"parts":[{"functionCall":"f"}]},"finishReason":"STOP"}]}`, "Gemini GenerateContent functionCall requires a non-empty name"},
		{"MIME type", `{"candidates":[{"content":{"parts":[{"inlineData":{"data":"x"}}]},"finishReason":"STOP"}]}`, "Cannot read properties of undefined (reading 'toLowerCase')"},
		{"numeric MIME type", `{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":1,"data":"eA=="}}]},"finishReason":"STOP"}]}`, "part.inlineData.mimeType.toLowerCase is not a function"},
		{"null tokens", `{"candidates":[{"content":{"parts":[{"text":"x"}]},"finishReason":"STOP","logprobsResult":{"chosenCandidates":null}}]}`, "Cannot read properties of null (reading 'length')"},
		{"parts", `{"candidates":[{"content":{"parts":false},"finishReason":"STOP"}]}`, "parts is not iterable"},
		{"object candidates", `{"candidates":{}}`, "object is not iterable (cannot read property Symbol(Symbol.iterator))"},
		{"boolean candidates", `{"candidates":false}`, "boolean false is not iterable (cannot read property Symbol(Symbol.iterator))"},
		{"numeric candidates", `{"candidates":1}`, "number 1 is not iterable (cannot read property Symbol(Symbol.iterator))"},
		{"input details", `{"usageMetadata":{"promptTokensDetails":false}}`, "details is not iterable"},
		{"output details", `{"usageMetadata":{"candidatesTokensDetails":1}}`, "details is not iterable"},
		{"audio data", `{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"audio/mp3"}}]},"finishReason":"STOP"}]}`, "output IR writes cannot carry undefined"},
		{"candidate", `{"candidates":[null]}`, "Cannot read properties of null (reading 'index')"},
		{"usage", `{"usageMetadata":{"promptTokensDetails":[null]}}`, "Cannot read properties of null (reading 'modality')"},
		{"token", `{"candidates":[{"logprobsResult":{"chosenCandidates":[null]},"finishReason":"STOP"}]}`, "Cannot read properties of null (reading 'token')"},
		{"indexed candidates", `{"candidates":[{"logprobsResult":{"chosenCandidates":{"length":1}},"finishReason":"STOP"}]}`, "Cannot read properties of undefined (reading 'token')"},
		{"top candidates", `{"candidates":[{"logprobsResult":{"chosenCandidates":[{"token":"x","logProbability":0}],"topCandidates":[{"candidates":{}}]}}]}`, "top[i]?.candidates?.flatMap is not a function"},
		{"grounding", `{"candidates":[{"groundingMetadata":null,"finishReason":"STOP"}]}`, "Cannot read properties of null (reading 'groundingChunks')"},
		{"support", `{"candidates":[{"groundingMetadata":{"groundingChunks":[{}],"groundingSupports":[null]}}]}`, "Cannot read properties of null (reading 'segment')"},
		{"supports", `{"candidates":[{"groundingMetadata":{"groundingChunks":[{}],"groundingSupports":{}}}]}`, "object is not iterable (cannot read property Symbol(Symbol.iterator))"},
		{"chunk indices", `{"candidates":[{"content":{"parts":[{"text":"q"}]},"groundingMetadata":{"groundingChunks":[{}],"groundingSupports":[{"groundingChunkIndices":false}]}}]}`, "boolean false is not iterable (cannot read property Symbol(Symbol.iterator))"},
		{"retrieved context", `{"candidates":[{"content":{"parts":[{"text":"q"}]},"groundingMetadata":{"groundingChunks":[{"retrievedContext":null}],"groundingSupports":[{"groundingChunkIndices":[0]}]}}]}`, "Cannot read properties of null (reading 'uri')"},
		{"chunk", `{"candidates":[{"content":{"parts":[{"text":"q"}]},"groundingMetadata":{"groundingChunks":[null],"groundingSupports":[{"groundingChunkIndices":[0]}]}}]}`, "Cannot read properties of null (reading 'web')"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for record, err := range readSingleEvent(t, tc.event) {
				if record != nil || err == nil || testvec.ErrorName(err) != "TypeError" || err.Error() != tc.want {
					t.Fatalf("got record %T, error %v, want TypeError %s", record, err, tc.want)
				}
				return
			}
			t.Fatal("expected stream error")
		})
	}
}

func readSingleEvent(t *testing.T, event string) composition.Records {
	t.Helper()
	p := &streamProbe{refs: roundtrip.NewReferenceBuilder(), turns: jsonx.NewArray()}
	frames := func(yield func(common.ProtocolFrame[*jsonx.Object], error) bool) {
		yield(common.EventFrame(parseObject(t, event)), nil)
	}
	return ReadContext{FallbackModel: "m"}.ReadEvents(frames, p)
}

func TestUnusedStreamFields(t *testing.T) {
	t.Parallel()
	for _, field := range []string{
		`"groundingMetadata":{"groundingChunks":[],"groundingSupports":false}`,
		`"groundingMetadata":{"groundingChunks":[{}],"groundingSupports":[{"groundingChunkIndices":false}]}`,
		`"logprobsResult":{"chosenCandidates":[{}],"topCandidates":[{"candidates":false}]}`,
	} {
		for _, err := range readSingleEvent(t, `{"candidates":[{"finishReason":"STOP",`+field+`}]}`) {
			if err != nil {
				t.Errorf("%s: %v", field, err)
			}
		}
	}
}

func TestTerminalLogprobErrors(t *testing.T) {
	const nullToken = "Cannot read properties of null (reading 'token')"
	for _, tc := range []struct{ token, want string }{
		{`null`, nullToken},
		{`{"top_logprobs":[null]}`, nullToken},
		{`{"top_logprobs":false}`, "(token.top_logprobs ?? []).map is not a function"},
		{`{"top_logprobs":{}}`, "(token.top_logprobs ?? []).map is not a function"},
	} {
		t.Run(tc.token, func(t *testing.T) {
			t.Parallel()
			choice := parseObject(t, `{"items":[],"logprobs":[{"scope":"choice","tokens":[`+tc.token+`]}]}`)
			records := func(yield func(ir.Record, error) bool) {
				for _, record := range []ir.Record{
					ir.Write{Kind: ir.Assign, Path: ir.Path{"model"}, Value: "m"},
					ir.Start{},
					ir.Write{Kind: ir.Initialize, Path: ir.ChoicePath(0), Value: choice},
					ir.ChoiceEnd{FinishReason: ir.FinishStop},
				} {
					if !yield(record, nil) {
						return
					}
				}
			}
			p := &streamProbe{refs: roundtrip.NewReferenceBuilder(), turns: jsonx.NewArray()}
			var sidecar bool
			for frame, err := range WriteEvents(records, p, WriteOptions{GenerateID: fixedID}) {
				if err != nil {
					if !sidecar || testvec.ErrorName(err) != "TypeError" || err.Error() != tc.want {
						t.Fatalf("sidecar=%t, got %v, want TypeError %s", sidecar, err, tc.want)
					}
					return
				}
				if sidecar || ir.ValueAt(frame.Event, ir.Path{"candidates", 0, "content", "parts", 0, "thoughtSignature"}) != "SC0" {
					t.Fatalf("unexpected frame %s", common.JSONText(frame.Event))
				}
				sidecar = true
			}
			t.Fatal("expected logprob error")
		})
	}
}

func TestNullFinishMessage(t *testing.T) {
	t.Parallel()
	for record, err := range readSingleEvent(t, `{"candidates":[{"finishReason":"MALFORMED_RESPONSE","finishMessage":null}]}`) {
		if err != nil {
			t.Fatal(err)
		}
		if failure, ok := record.(ir.Failure); ok {
			if got := failure.Error.Field("message"); got != "GenerateContent ended the response with MALFORMED_RESPONSE: null" {
				t.Error(got)
			}
			return
		}
	}
	t.Fatal("expected failure record")
}

func TestEmptyAppendsAndImageMediaType(t *testing.T) {
	t.Parallel()
	records := []ir.Record{
		ir.Write{Kind: ir.Assign, Path: ir.Path{"model"}, Value: "m"},
		ir.Start{},
		ir.Write{Kind: ir.Initialize, Path: ir.ChoicePath(0), Value: parseObject(t, `{"items":[]}`)},
		ir.Write{Kind: ir.Initialize, Path: ir.ItemPath(0, 0), Value: parseObject(t, `{"type":"reasoning","summary":[""]}`)},
		ir.Write{Kind: ir.Append, Path: ir.ItemPath(0, 0).Join("summary", 0), Value: ""},
		ir.ItemEnd{Status: ir.Completed},
		ir.Write{Kind: ir.Initialize, Path: ir.ItemPath(0, 1), Value: parseObject(t, `{"type":"message","content":[]}`)},
		ir.Write{Kind: ir.Initialize, Path: ir.PartPath(0, 1, 0), Value: parseObject(t, `{"type":"text","text":""}`)},
		ir.Write{Kind: ir.Append, Path: ir.PartPath(0, 1, 0).Join("text"), Value: ""},
		ir.PartEnd{Item: 1},
		ir.Write{Kind: ir.Initialize, Path: ir.PartPath(0, 1, 1), Value: parseObject(t, `{"type":"image","image":{"media_type":"","data":"x"}}`)},
		ir.PartEnd{Item: 1, Part: 1},
		ir.ItemEnd{Item: 1, Status: ir.Completed},
		ir.ChoiceEnd{FinishReason: ir.FinishStop},
		ir.Finish{Status: ir.Completed},
	}
	input := func(yield func(ir.Record, error) bool) {
		for _, r := range records {
			if !yield(r, nil) {
				return
			}
		}
	}
	p := &streamProbe{refs: roundtrip.NewReferenceBuilder(), turns: jsonx.NewArray()}
	candidates := jsonx.NewArray()
	for frame, err := range WriteEvents(input, p, WriteOptions{GenerateID: fixedID}) {
		if err != nil {
			t.Fatal(err)
		}
		candidates.Append(ir.ValueAt(frame.Event, ir.Path{"candidates", 0}))
	}
	want := `[{"index":0,"content":{"role":"model","parts":[{"inlineData":{"mimeType":"","data":"x"}}]}},{"index":0,"content":{"role":"model","parts":[{"thoughtSignature":"SC0"}]}},{"index":0,"finishReason":"STOP"}]`
	if got := common.JSONText(candidates); got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestStreamPrimitiveUsageAndStringCandidates(t *testing.T) {
	t.Parallel()
	collector := ir.NewCollector()
	var terminal error
	for record, err := range readSingleEvent(t, `{"modelVersion":"m","usageMetadata":false,"candidates":"a"}`) {
		if err != nil {
			terminal = err
			break
		}
		if _, err := collector.Apply(record); err != nil {
			t.Fatal(err)
		}
	}
	if terminal == nil || terminal.Error() != "Gemini generateContent stream ended without a terminal event." {
		t.Fatalf("terminal error %v", terminal)
	}
	if !jsonx.Equal(collector.Value(ir.Path{"usage"}), jsonx.NewObject()) || !collector.IsOpen(ir.ChoicePath(0)) {
		t.Fatalf("state %s", common.JSONText(collector.State()))
	}
}

func TestGroundingNullURI(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ kind, want string }{
		{"url", `{"web":{"uri":null,"title":"a"}}`},
		{"document", `{"retrievedContext":{"title":"a"}}`},
	} {
		citation := parseObject(t, `{"type":"source_citation","source":null,"source_label":"a"}`)
		citation.Set("source_kind", tc.kind)
		if got := common.JSONText(groundingChunk(citation)); got != tc.want {
			t.Errorf("%s: got %s, want %s", tc.kind, got, tc.want)
		}
	}
}
