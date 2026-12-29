package openairesponses_test

import (
	"encoding/hex"
	"errors"
	"iter"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaitest"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/protocoltest"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestVectors(t *testing.T) {
	t.Parallel()
	markers := maps.Clone(protocoltest.Markers)
	markers["$random"] = func(d *testvec.Decoder, marker *jsonx.Object) (any, error) {
		text, _ := marker.String("$random")
		return hex.DecodeString(text)
	}
	testvec.RunWith(t, testvec.Options{Markers: markers, Parallel: true}, testvec.Handlers{
		"OPENAI_RESPONSES_MISSING_TERMINAL_MESSAGE": func(c *testvec.Case) {
			c.Check(openairesponses.MissingTerminalMessage, nil)
		},
		"WEB_SEARCH_HOSTED_TYPE_NAMES": func(c *testvec.Case) { c.Check(openairesponses.WebSearchToolTypes, nil) },

		"createRandomOpenAIResponsesItemId": func(c *testvec.Case) {
			random := [16]byte(testvec.Arg[[]byte](c, 1))
			c.Check(openairesponses.FormatItemID(openairesponses.GeneratedItemType(testvec.Arg[string](c, 0)), random))
		},
		"isOpenAIResponsesAssistantInputItem": objectPredicate(openairesponses.IsAssistantItem),
		"isOpenAIResponsesCompactionItem":     objectPredicate(openairesponses.IsCompactionItem),
		"isOpenAIResponsesOutputBoundaryItem": objectPredicate(openairesponses.IsOutputBoundaryItem),
		"toOpenAIResponsesInputItem": func(c *testvec.Case) {
			item := openaitest.Object(c.Arg(0))
			c.Check(openairesponses.ToInputItem(item))
			unchanged(c, 0, item)
		},

		"canonicalizeOpenAIResponsesPayload": func(c *testvec.Case) {
			value := c.Arg(0)
			model, payload, err := openairesponses.CanonicalizePayload(value)
			unchanged(c, 0, value)
			if err == nil {
				c.Check(jsonx.NewObject(jsonx.M("model", model), jsonx.M("payload", payload)), nil)
				return
			}
			var problem *openairesponses.PayloadError
			if !errors.As(err, &problem) {
				c.Fatalf("unexpected error %v", err)
			}
			described := jsonx.NewObject(jsonx.M("message", problem.Message))
			if problem.Param != "" {
				described.Set("param", problem.Param)
			}
			if problem.Code != "" {
				described.Set("code", problem.Code)
			}
			c.Check(jsonx.NewObject(jsonx.M("error", described)), nil)
		},
		"isCodexAudioReference": objectPredicate(openairesponses.IsCodexAudioReference),
		"toCompactPayloadShape": func(c *testvec.Case) { c.Check(openairesponses.CompactPayload(openaitest.Object(c.Arg(0))), nil) },
		"buildOpenAIResponsesWebSocketBody": func(c *testvec.Case) {
			payload := openaitest.Object(c.Arg(0))
			c.Check(openairesponses.WebSocketBody(payload, testvec.Arg[string](c, 1)), nil)
			unchanged(c, 0, payload)
		},

		"collectOpenAIResponsesToolEntries": func(c *testvec.Case) {
			collected, err := openairesponses.CollectToolEntries(openaitest.Object(c.Arg(0)))
			entries := []any{}
			for _, entry := range collected {
				entries = append(entries, jsonx.NewObject(jsonx.M("tool", entry.Tool), jsonx.M("path", entry.Path)))
			}
			c.Check(entries, err)
		},
		"collectOpenAIResponsesTools": func(c *testvec.Case) { c.Check(openairesponses.CollectTools(openaitest.Object(c.Arg(0)))) },
		"mapOpenAIResponsesTools": func(c *testvec.Case) {
			payload := openaitest.Object(c.Arg(0))
			c.Check(openairesponses.MapTools(payload, func(tool jsonx.Value, _ int, _ *jsonx.Array) (jsonx.Value, error) {
				tagged := tool.(*jsonx.Object).ShallowCopy()
				tagged.Set("tagged", true)
				return tagged, nil
			}))
			unchanged(c, 0, payload)
		},
		"fillEmptyNamespaceDescriptions": func(c *testvec.Case) {
			payload := openaitest.Object(c.Arg(0))
			c.Check(openairesponses.FillEmptyNamespaceDescriptions(payload))
			unchanged(c, 0, payload)
		},

		"isOpenAIResponsesTerminalEvent": objectPredicate(openairesponses.IsTerminalEvent),
		"isOpenAIResponsesStreamEvent":   func(c *testvec.Case) { c.Check(openairesponses.IsStreamEvent(c.Arg(0)), nil) },
		"isOpenAIResponsesErrorEvent":    func(c *testvec.Case) { c.Check(openairesponses.IsErrorEvent(c.Arg(0)), nil) },
		"isOpenAIResponsesErrorBody":     func(c *testvec.Case) { c.Check(openairesponses.IsErrorBody(c.Arg(0)), nil) },
		"openaiResponsesResultFromStreamEvent": func(c *testvec.Case) {
			response, _ := openaitest.Object(c.Arg(0)).Get("response")
			c.Check(response, nil)
		},
		"decodeOpenAIResponsesError": func(c *testvec.Case) {
			body, ok := openairesponses.DecodeError(protocoltest.BufferedBody(c.Arg(0)))
			if !ok {
				c.Check(nil, nil)
				return
			}
			c.Check(jsonx.NewObject(jsonx.M("error", body)), nil)
		},
		"openaiResponsesProtocolFrameToSSEFrame": func(c *testvec.Case) {
			c.Check(protocoltest.FrameValue(openairesponses.FrameToSSE(protocoltest.ProtocolFrame(c.Arg(0)))), nil)
		},

		"webSearchCallLifecycleEvents":       lifecycle(openairesponses.WebSearchCallEvents),
		"imageGenerationCallLifecycleEvents": lifecycle(openairesponses.ImageGenerationCallEvents),
		"openaiResponsesResultToEvents": func(c *testvec.Case) {
			raw := openaitest.Object(c.Arg(1))
			var options openairesponses.ExpandOptions
			options.GenericItems, _ = raw.Bool("genericOutputItems")
			options.Terminal, _ = raw.String("terminal")
			response := c.Arg(0)
			events, err := openairesponses.ResultToEvents(response, options)
			c.Check(eventFrames(events), err)
			unchanged(c, 0, response)
		},
		"openaiResponsesCompactionToEvents": func(c *testvec.Case) {
			events, err := openairesponses.CompactionToEvents(c.Arg(0))
			c.Check(eventFrames(events), err)
		},

		"decodeOpenAIResponsesStream": func(c *testvec.Case) {
			s, _ := protocoltest.New(c, 1)
			frames, pulled := openaitest.Counted(protocoltest.ResultSource(s, 0, protocoltest.Frame))
			events := openairesponses.DecodeStream(s.Context, frames)
			c.Check(protocoltest.CollectResults(s, events, protocoltest.Value, protocoltest.StreamErrorValue), nil)
			openaitest.CheckPulled(s, pulled)
		},
		"normalizeOpenAIResponsesStreamEvents": func(c *testvec.Case) {
			s, _ := protocoltest.New(c, 1)
			source, pulled := openaitest.Counted(protocoltest.ResultSource(s, 0, func(value any) openairesponses.ParsedEvent {
				parsed := value.(*jsonx.Object)
				event, _ := parsed.Object("event")
				raw, _ := parsed.String("raw")
				return openairesponses.ParsedEvent{Event: event, Raw: raw}
			}))
			events := openairesponses.NormalizeStream(s.Context, withKinds(source))
			c.Check(protocoltest.CollectResults(s, events, protocoltest.Value, protocoltest.StreamErrorValue), nil)
			openaitest.CheckPulled(s, pulled)
		},
		"createOpenAIResponsesEventAccumulator": accumulatorScenario,
		"reassembleOpenAIResponsesEvents": func(c *testvec.Case) {
			s, _ := protocoltest.New(c, 1)
			source, pulled := openaitest.Counted(protocoltest.Source(s, 0, protocoltest.Event))
			result, err := openairesponses.Reassemble(source)
			c.Check(result, protocoltest.Describe(err))
			openaitest.CheckPulled(s, pulled)
		},
		"collectOpenAIResponsesProtocolEventsToResult": func(c *testvec.Case) {
			s, _ := protocoltest.New(c, 1)
			source, pulled := openaitest.Counted(protocoltest.Source(s, 0, protocoltest.ProtocolFrame))
			result, err := openairesponses.CollectResult(source)
			c.Check(result, protocoltest.Describe(err))
			openaitest.CheckPulled(s, pulled)
		},

		"isJsonOmittedValue":            func(c *testvec.Case) { c.Check(c.Arg(0) == jsonx.Undefined, nil) },
		"writeArrayStartToHashStream":   writtenTag(openairesponses.TagArray),
		"writeObjectStartToHashStream":  writtenTag(openairesponses.TagObject),
		"writeContainerEndToHashStream": writtenTag(openairesponses.TagEnd),
		"writeValueToHashStream":        writtenValue,
		"writeStringToHashStream":       writtenValue,
		"writeObjectToHashStream": func(c *testvec.Case) {
			var omit []string
			callbacks, _ := c.Raw.Array("args")
			var options *jsonx.Object
			if callbacks.Len() > 1 {
				options = callbacks.At(1).(*jsonx.Object)
			}
			keys, _ := options.Array("$omitKeys")
			for _, key := range keys.All() {
				omit = append(omit, key.(string))
			}
			keyAsValue, _ := options.Bool("$writeKeyAsValue")
			value := c.Decode(callbacks.At(0)).(*jsonx.Object)
			stream := &recordingStream{}
			err := openairesponses.WriteObject(stream, value, omit, keyAsValue)
			c.Check(stream.Finalize(), err)
		},
		"advanceOpenAIResponsesCanonicalHistory":      advanceScenario,
		"createOpenAIResponsesCanonicalHistoryCursor": cursorScenario,
	})
}

// unchanged checks that a call has not modified argument i.
func unchanged(c *testvec.Case, i int, value any) {
	c.Helper()
	if !jsonx.Equal(value, c.Arg(i)) {
		c.Error("the argument was modified")
	}
}

func objectPredicate(holds func(*jsonx.Object) bool) func(*testvec.Case) {
	return func(c *testvec.Case) { c.Check(holds(openaitest.Object(c.Arg(0))), nil) }
}

// withKinds undoes the wrapping of errors that already are stream errors.
func withKinds[T any](seq iter.Seq2[T, error]) iter.Seq2[T, error] {
	return func(yield func(T, error) bool) {
		for value, err := range seq {
			var original interface{ VectorValue() any }
			if errors.As(err, &original) {
				described := openaitest.Object(original.VectorValue())
				if kind, ok := described.String("kind"); ok {
					message, _ := described.String("message")
					err = &common.StreamError{Kind: common.StreamErrorKind(kind), Message: message}
				}
			}
			if !yield(value, err) {
				return
			}
		}
	}
}

func eventFrames(events []*jsonx.Object) []any {
	frames := []any{}
	for _, event := range events {
		frames = append(frames, jsonx.NewObject(jsonx.M("type", "event"), jsonx.M("event", event)))
	}
	return frames
}

func lifecycle(events func(*jsonx.Object, int) (start, end []*jsonx.Object)) func(*testvec.Case) {
	return func(c *testvec.Case) {
		start, end := events(openaitest.Object(c.Arg(0)), testvec.IntArg(c, 1))
		value := func(events []*jsonx.Object) *jsonx.Array {
			array := jsonx.NewArray()
			for _, event := range events {
				array.Append(event)
			}
			return array
		}
		c.Check(jsonx.NewObject(jsonx.M("startFrames", value(start)), jsonx.M("endFrames", value(end))), nil)
	}
}

func accumulatorScenario(c *testvec.Case) {
	accumulator := openairesponses.NewEventAccumulator()
	for _, event := range testvec.Arg[*jsonx.Array](c, 0).All() {
		if err := accumulator.Accept(event.(*jsonx.Object)); err != nil {
			c.CheckError(err)
			return
		}
	}
	want, _ := c.Raw.Object("result")
	c.Diff("outputItems", want.Field("outputItems"), accumulator.OutputItems())
	item, _ := accumulator.OutputItem(0)
	c.Diff("outputItem0", want.Field("outputItem0"), item)

	outcome := jsonx.NewObject(jsonx.M("kind", "missing-terminal"))
	terminal, failure, err := accumulator.Outcome()
	if err != nil {
		c.Fatal(err)
	}
	if failure != nil {
		outcome = jsonx.NewObject(jsonx.M("kind", "error"), jsonx.M("error", failure))
	} else if terminal != nil {
		outcome = jsonx.NewObject(
			jsonx.M("kind", "response"), jsonx.M("event", terminal), jsonx.M("response", terminal.Field("response")),
		)
	}
	c.Diff("outcome", want.Field("outcome"), outcome)

	wantResult, _ := want.Object("result")
	result, err := accumulator.Result()
	if err == nil {
		c.Diff("result", wantResult.Field("value"), result)
		return
	}
	described, _ := wantResult.Object("error")
	c.Diff("result", jsonx.NewObject(jsonx.M("$error", described)), protocoltest.Describe(err))
}

func writtenTag(tag byte) func(*testvec.Case) {
	return func(c *testvec.Case) {
		stream := &recordingStream{}
		err := openairesponses.WriteTag(stream, tag)
		c.Check(stream.Finalize(), err)
	}
}

func writtenValue(c *testvec.Case) {
	if name, _ := c.Raw.String("name"); name == "fractional blob length" {
		// BlobRef has int64 fields and cannot hold this length.
		args, _ := c.Raw.Array("args")
		if _, err := new(testvec.Decoder).Decode(args); err == nil || !strings.Contains(err.Error(), "textByteLength is not an integer") {
			c.Errorf("decoding gave %v", err)
		}
		return
	}
	stream := &recordingStream{}
	err := openairesponses.WriteValue(stream, c.Arg(0))
	if err != nil && len(stream.content) > 0 {
		c.Errorf("wrote %x before failing", stream.content)
	}
	c.Check(stream.Finalize(), err)
}

func advanceScenario(c *testvec.Case) {
	state := openairesponses.NewHistoryState(seed(c))
	results := []any{}
	for _, turn := range testvec.Arg[*jsonx.Array](c, 1).All() {
		var items []*jsonx.Object
		for _, item := range turn.(*jsonx.Array).All() {
			items = append(items, item.(*jsonx.Object))
		}
		next, err := state.Advance(recordingHasher{}, items)
		if err != nil {
			c.Fatal(err)
		}
		finalized, err := next.Finalize(recordingHasher{})
		if err != nil {
			c.Fatal(err)
		}
		results = append(results, jsonx.NewObject(
			jsonx.M("sameState", next == state),
			jsonx.M("sealed", recordingHasher{}.Finalize(next.Sealed())),
			jsonx.M("pending", next.IsPending()),
			jsonx.M("finalized", finalized),
		))
		state = next
	}
	c.Check(results, nil)
}

func cursorScenario(c *testvec.Case) {
	cursor := openairesponses.NewHistoryCursor(recordingHasher{}, openairesponses.NewHistoryState(seed(c)))
	results := []any{}
	for _, op := range testvec.Arg[*jsonx.Array](c, 1).All() {
		call := op.(*jsonx.Array)
		var result any
		var err error
		switch call.At(0) {
		case "feed":
			err = cursor.Feed(call.At(1).(*jsonx.Object))
		case "flush":
			result, err = cursor.FlushAndFinalize()
		case "state":
			state := cursor.State()
			result = jsonx.NewObject(
				jsonx.M("sealed", recordingHasher{}.Finalize(state.Sealed())), jsonx.M("pending", state.IsPending()),
			)
		}
		if err != nil {
			c.Fatal(err)
		}
		results = append(results, result)
	}
	c.Check(results, nil)
}

func seed(c *testvec.Case) openairesponses.HashCheckpoint {
	content, err := hex.DecodeString(testvec.Arg[string](c, 0))
	if err != nil {
		c.Fatal(err)
	}
	return content
}

// recordingHasher keeps the bytes instead of hashing them. A blob with the key
// text:x has the content x.
type recordingHasher struct{}

func (recordingHasher) NewStream(initial openairesponses.HashCheckpoint) openairesponses.HashStream {
	content, _ := initial.([]byte)
	return &recordingStream{slices.Clone(content)}
}

func (recordingHasher) Finalize(checkpoint openairesponses.HashCheckpoint) string {
	return hex.EncodeToString(checkpoint.([]byte))
}

type recordingStream struct{ content []byte }

func (s *recordingStream) WriteBytes(data []byte) error {
	s.content = append(s.content, data...)
	return nil
}

func (s *recordingStream) WriteBlob(blob jsonx.BlobRef) error {
	return s.WriteBytes([]byte(strings.TrimPrefix(blob.FileKey, "text:")))
}

func (s *recordingStream) WriteCheckpoint(checkpoint openairesponses.HashCheckpoint) error {
	return s.WriteBytes(checkpoint.([]byte))
}

func (s *recordingStream) Checkpoint() openairesponses.HashCheckpoint { return slices.Clone(s.content) }
func (s *recordingStream) Finalize() string                           { return hex.EncodeToString(s.content) }

func TestUndefinedResponseFields(t *testing.T) {
	for _, kind := range []string{"function_call", "custom_tool_call"} {
		item := jsonx.NewObject(jsonx.M("type", kind), jsonx.M("arguments", "{}"))
		item.Define("id", jsonx.Undefined)
		_, err := openairesponses.ResultToEvents(jsonx.NewObject(jsonx.M("status", "completed"), jsonx.M("output", jsonx.NewArray(item))), openairesponses.ExpandOptions{})
		if err == nil || err.Error() != "OpenAI Responses "+kind+" output item is missing its id" {
			t.Fatal(err)
		}
	}
	part := jsonx.NewObject(jsonx.M("type", "input_text"), jsonx.M("text", "x"))
	part.Define("prompt_cache_breakpoint", jsonx.Undefined)
	item := jsonx.NewObject(jsonx.M("role", "user"), jsonx.M("content", jsonx.NewArray(part)))
	_, payload, err := openairesponses.CanonicalizePayload(jsonx.NewObject(jsonx.M("model", "m"), jsonx.M("input", jsonx.NewArray(item))))
	if err != nil {
		t.Fatal(err)
	}
	input, _ := payload.Array("input")
	if input.At(0).(*jsonx.Object).Field("type") != "message" {
		t.Fatal(payload)
	}
	events := func(yield func(openairesponses.ParsedEvent, error) bool) {
		first := jsonx.NewObject(jsonx.M("type", "response.created"))
		first.Define("sequence_number", jsonx.Undefined)
		if yield(openairesponses.ParsedEvent{Event: first}, nil) {
			yield(openairesponses.ParsedEvent{Event: jsonx.NewObject(jsonx.M("type", "response.in_progress"))}, nil)
		}
	}
	var n int64
	for e, err := range openairesponses.NormalizeStream(t.Context(), events) {
		if err != nil || e.Field("sequence_number") != jsonx.Int(n) {
			t.Fatal(e, err)
		}
		n++
	}
	if n != 2 {
		t.Fatal(n)
	}
}
