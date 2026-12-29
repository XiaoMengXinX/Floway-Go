package anthropicmessages_test

import (
	"errors"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/anthropicmessages"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/protocoltest"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

// object returns argument i, or nil if it is missing.
func object(c *testvec.Case, i int) *jsonx.Object {
	value, _ := c.Arg(i).(*jsonx.Object)
	return value
}

func TestVectors(t *testing.T) {
	t.Parallel()
	usageDelta := func(convert func(*jsonx.Object) *jsonx.Object) func(*testvec.Case) {
		return func(c *testvec.Case) {
			delta := convert(object(c, 0))
			if result, _ := c.Raw.Object("result"); result.Has("$json") {
				c.Check(jsonx.Parse(common.JSONText(delta)))
				return
			}
			c.CheckJS(delta)
		}
	}
	constant := func(value any) func(*testvec.Case) {
		return func(c *testvec.Case) { c.Check(value, nil) }
	}
	isError := func(c *testvec.Case) { c.Check(anthropicmessages.IsErrorBody(c.Arg(0)), nil) }

	testvec.RunWith(t, testvec.Options{Markers: protocoltest.Markers, Parallel: true}, testvec.Handlers{
		"ANTHROPIC_MESSAGES_FALLBACK_MAX_TOKENS":      constant(anthropicmessages.FallbackMaxTokens),
		"ANTHROPIC_MESSAGES_MISSING_TERMINAL_MESSAGE": constant(anthropicmessages.MissingTerminalMessage),
		"ANTHROPIC_MESSAGES_WEB_SEARCH_ERROR_CODES":   constantStrings(anthropicmessages.WebSearchErrorCodes),
		"PROMPT_TOO_LONG_MESSAGE":                     constant(anthropicmessages.PromptTooLongMessage),
		"usageDeltaKeys":                              constantStrings(anthropicmessages.UsageDeltaKeys),
		"buildPromptTooLongBody":                      constant(anthropicmessages.PromptTooLongBody()),
		"parseAnthropicBetaHeader": func(c *testvec.Case) {
			header, _ := c.Arg(0).(string)
			c.Check(anthropicmessages.ParseBetaHeader(header), nil)
		},
		"generateAnthropicId": func(c *testvec.Case) {
			random := [12]byte(testvec.Field[[]byte](c, "random"))
			c.Check(anthropicmessages.FormatID(anthropicmessages.IDPrefix(testvec.Arg[string](c, 0)), random), nil)
		},

		"isAnthropicErrorBody":          isError,
		"isAnthropicMessagesErrorEvent": isError,
		"decodeAnthropicError": func(c *testvec.Case) {
			body, ok := anthropicmessages.DecodeError(protocoltest.BufferedBody(c.Arg(0)))
			if !ok {
				c.Check(nil, nil)
				return
			}
			c.Check(jsonx.NewObject(jsonx.M("error", body)), nil)
		},

		"decodeAnthropicMessagesStream": func(c *testvec.Case) {
			s, options := protocoltest.New(c, 1)
			frames := protocoltest.ResultSource(s, 0, protocoltest.Frame)
			events := anthropicmessages.DecodeStream(s.Context, frames, s.OnSSEFrame(options))
			c.Check(protocoltest.CollectResults(s, events, protocoltest.Value, protocoltest.StreamErrorValue), nil)
			s.CheckObserved()
		},
		"collectAnthropicMessagesProtocolEventsToResult": func(c *testvec.Case) {
			s, _ := protocoltest.New(c, 1)
			result, err := anthropicmessages.CollectResult(protocoltest.Source(s, 0, protocoltest.ProtocolFrame))
			c.Check(result, protocoltest.Describe(err))
			s.CheckObserved()
		},
		"reassembleAnthropicMessagesEvents": func(c *testvec.Case) {
			s, _ := protocoltest.New(c, 1)
			result, err := anthropicmessages.Reassemble(protocoltest.Source(s, 0, protocoltest.Event))
			c.Check(result, protocoltest.Describe(err))
			s.CheckObserved()
		},
		"anthropicMessagesProtocolFrameToSSEFrame": func(c *testvec.Case) {
			frame, ok := anthropicmessages.FrameToSSE(protocoltest.ProtocolFrame(c.Arg(0)))
			if !ok {
				c.Check(nil, nil)
				return
			}
			c.Check(protocoltest.FrameValue(frame), nil)
		},
		"createAnthropicMessagesEventAccumulator": func(c *testvec.Case) {
			accumulator := anthropicmessages.NewEventAccumulator()
			protocoltest.RunOps(c, func(method string, args []any) (any, error) {
				switch method {
				case "accept":
					return jsonx.Undefined, accumulator.Accept(protocoltest.Event(args[0]))
				case "contentBlock":
					index, _ := jsonx.ReadSafeInteger(args[0])
					if block, ok := accumulator.ContentBlock(index); ok {
						return block, nil
					}
					return jsonx.Undefined, nil
				case "result":
					return accumulator.Result()
				}
				c.Fatalf("unknown method %s", method)
				return nil, nil
			})
		},

		"cloneAnthropicMessagesUsageIterations": func(c *testvec.Case) { c.Check(jsonx.Clone(c.Arg(0)), nil) },
		"createAnthropicMessagesUsage": func(c *testvec.Case) {
			c.Check(anthropicmessages.NewUsage(c.Arg(0), c.Arg(1)), nil)
		},
		"toAnthropicMessagesUsageDelta":   usageDelta(anthropicmessages.UsageDelta),
		"toAnthropicMessagesUsageDeltaEx": usageDelta(anthropicmessages.UsageDeltaEx),
		"anthropicMessagesUsageSnapshot":  func(c *testvec.Case) { c.Check(anthropicmessages.NewUsageSnapshot(object(c, 0))) },
		"mergeAnthropicMessagesUsageSnapshot": func(c *testvec.Case) {
			current, delta := object(c, 0), object(c, 1)
			c.Check(anthropicmessages.MergeUsageSnapshot(current, delta))
			if !jsonx.Equal(current, object(c, 0)) || !jsonx.Equal(delta, object(c, 1)) {
				c.Error("an argument was modified")
			}
		},
		"splitAnthropicMessagesCacheCreationTokens": func(c *testvec.Case) {
			split, err := anthropicmessages.SplitCacheCreationTokens(object(c, 0))
			c.Check(jsonx.NewObject(
				jsonx.M("cacheWrite", jsonx.Int(split.FiveMinutes)), jsonx.M("cacheWrite1h", jsonx.Int(split.OneHour)),
			), err)
		},
	})
}

// constantStrings converts the list, which has to be serializable.
func constantStrings(list []string) func(*testvec.Case) {
	array := jsonx.NewArray()
	for _, item := range list {
		array.Append(item)
	}
	return func(c *testvec.Case) { c.Check(array, nil) }
}

func TestGenerateID(t *testing.T) {
	t.Parallel()
	first, second := anthropicmessages.GenerateID(anthropicmessages.MessageID), anthropicmessages.GenerateID(anthropicmessages.MessageID)
	if len(first) != len("msg_")+24 || first == second {
		t.Errorf("got %q and %q", first, second)
	}
}

func TestEventAccumulatorResultIsStable(t *testing.T) {
	t.Parallel()
	accumulator := anthropicmessages.NewEventAccumulator()
	accept := func(text string) {
		t.Helper()
		event, err := jsonx.Parse(text)
		if err != nil {
			t.Fatal(err)
		}
		if err := accumulator.Accept(event.(*jsonx.Object)); err != nil {
			t.Fatal(err)
		}
	}
	accept(`{"type":"message_start","message":{"id":"m","model":"x"}}`)
	accept(`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`)
	accept(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"a"}}`)
	result, err := accumulator.Result()
	if err != nil {
		t.Fatal(err)
	}
	before := common.JSONText(result)
	accept(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"b"}}`)
	accept(`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":"c"}}`)
	if after := common.JSONText(result); after != before {
		t.Errorf("result changed from %s to %s", before, after)
	}
}

func TestMergeUsageSnapshotDropsNullCacheCreation(t *testing.T) {
	t.Parallel()
	current := jsonx.NewObject(jsonx.M("output_tokens", jsonx.Int(5)), jsonx.M("cache_creation", nil))
	merged, err := anthropicmessages.MergeUsageSnapshot(current, jsonx.NewObject(jsonx.M("output_tokens", jsonx.Int(6))))
	if err != nil || common.JSONText(merged) != `{"output_tokens":6}` {
		t.Errorf("got %s, %v", common.JSONText(merged), err)
	}
}

func TestClearedBlockMembersKeepTheirPosition(t *testing.T) {
	t.Parallel()
	for _, test := range []struct{ start, clear, set, cleared, want string }{
		{
			`{"type":"thinking","signature":"a","thinking":"x","z":1}`,
			`{"type":"signature_delta"}`, `{"type":"signature_delta","signature":"b"}`,
			`{"type":"thinking","thinking":"x","z":1}`,
			`{"type":"thinking","signature":"b","thinking":"x","z":1}`,
		},
		{
			`{"type":"compaction","content":"a","z":1}`,
			`{"type":"compaction_delta","encrypted_content":"e"}`, `{"type":"compaction_delta","content":null}`,
			`{"type":"compaction","z":1,"encrypted_content":"e"}`,
			`{"type":"compaction","content":null,"z":1,"encrypted_content":"e"}`,
		},
		{
			`{"type":"compaction","z":1}`,
			`{"type":"compaction_delta","encrypted_content":"e"}`, `{"type":"compaction_delta","content":"b"}`,
			`{"type":"compaction","z":1,"encrypted_content":"e"}`,
			`{"type":"compaction","z":1,"content":"b","encrypted_content":"e"}`,
		},
	} {
		accumulator := anthropicmessages.NewEventAccumulator()
		accept := func(kind, member, value, want string) {
			t.Helper()
			event, err := jsonx.Parse(`{"type":"` + kind + `","index":0,"` + member + `":` + value + `}`)
			if err != nil {
				t.Fatal(err)
			}
			if err := accumulator.Accept(event.(*jsonx.Object)); err != nil {
				t.Fatal(err)
			}
			if block, _ := accumulator.ContentBlock(0); common.JSONText(block) != want {
				t.Errorf("after %s: got %s, want %s", value, common.JSONText(block), want)
			}
		}
		accept("content_block_start", "content_block", test.start, test.start)
		accept("content_block_delta", "delta", test.clear, test.cleared)
		accept("content_block_delta", "delta", test.set, test.want)
	}
}

func TestTextCitationsIterableSpread(t *testing.T) {
	t.Parallel()
	acceptTextBlock := func(t *testing.T, citations string) (*jsonx.Object, error) {
		t.Helper()
		event, err := jsonx.Parse(`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"hi"` + citations + `}}`)
		if err != nil {
			t.Fatal(err)
		}
		accumulator := anthropicmessages.NewEventAccumulator()
		if err := accumulator.Accept(event.(*jsonx.Object)); err != nil {
			return nil, err
		}
		block, ok := accumulator.ContentBlock(0)
		if !ok {
			t.Fatal("missing block")
		}
		return block, nil
	}
	for citations, want := range map[string]string{
		`,"citations":"ab"`:             `["a","b"]`,
		`,"citations":"a😀"`:             `["a","😀"]`,
		`,"citations":null`:             `null`,
		``:                              `null`,
		`,"citations":[1,{"type":"x"}]`: `[1,{"type":"x"}]`,
	} {
		t.Run("value "+citations, func(t *testing.T) {
			t.Parallel()
			block, err := acceptTextBlock(t, citations)
			if err != nil {
				t.Fatal(err)
			}
			if got := common.JSONText(block.Field("citations")); got != want {
				t.Errorf("got %s, want %s", got, want)
			}
		})
	}
	for _, citations := range []string{`,"citations":{}`, `,"citations":5`, `,"citations":true`} {
		t.Run("error "+citations, func(t *testing.T) {
			t.Parallel()
			_, err := acceptTextBlock(t, citations)
			var typeError *jsonx.TypeError
			if !errors.As(err, &typeError) || err.Error() != "value is not iterable" {
				t.Errorf("got error %v", err)
			}
		})
	}
	// The citations array is copied before deltas append to it.
	event, err := jsonx.Parse(`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"hi","citations":[1]}}`)
	if err != nil {
		t.Fatal(err)
	}
	start := event.(*jsonx.Object)
	startBlock, _ := start.Object("content_block")
	citations, _ := startBlock.Array("citations")
	accumulator := anthropicmessages.NewEventAccumulator()
	if err := accumulator.Accept(start); err != nil {
		t.Fatal(err)
	}
	delta, err := jsonx.Parse(`{"type":"content_block_delta","index":0,"delta":{"type":"citations_delta","citation":{"type":"x"}}}`)
	if err != nil {
		t.Fatal(err)
	}
	if err := accumulator.Accept(delta.(*jsonx.Object)); err != nil {
		t.Fatal(err)
	}
	block, _ := accumulator.ContentBlock(0)
	if got := common.JSONText(block.Field("citations")); got != `[1,{"type":"x"}]` {
		t.Errorf("got citations %s", got)
	}
	if got := common.JSONText(citations); got != `[1]` {
		t.Errorf("the start event citations changed to %s", got)
	}
}

func TestMessageWireValues(t *testing.T) {
	a := anthropicmessages.NewEventAccumulator()
	accept := func(input string) error {
		v, err := jsonx.Parse(input)
		if err != nil {
			t.Fatal(err)
		}
		return a.Accept(v.(*jsonx.Object))
	}
	for _, input := range []string{`{"type":"message_start","message":{"usage":[1]}}`, `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":1}}`, `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":2}}`} {
		if err := accept(input); err != nil {
			t.Fatal(err)
		}
	}
	result, err := a.Result()
	if err != nil {
		t.Fatal(err)
	}
	if got := common.JSONText(result.Field("usage")); got != `{"0":1}` {
		t.Error(got)
	}
	block, _ := a.ContentBlock(0)
	if got := block.Field("text"); got != jsonx.Int(3) {
		t.Errorf("text = %#v", got)
	}
	if err := accept(`{"type":"message_delta","delta":false}`); err == nil || err.Error() != "Cannot use 'in' operator to search for 'stop_details' in false" {
		t.Error(err)
	}
}
func TestUsageDeltaOwnProperties(t *testing.T) {
	d := anthropicmessages.UsageDeltaEx(jsonx.NewObject())
	if d.Len() != 9 || common.JSONText(d) != "{}" {
		t.Errorf("got %d keys, JSON %s", d.Len(), common.JSONText(d))
	}
	for _, key := range []string{"input_tokens", "output_tokens", "cache_creation_input_tokens", "cache_read_input_tokens", "output_tokens_details", "server_tool_use", "cache_creation", "service_tier", "inference_geo"} {
		if v, ok := d.Get(key); !ok || v != jsonx.Undefined {
			t.Errorf("%s = %v, present %t", key, v, ok)
		}
	}
}

func TestUsageDeltaCacheCreation(t *testing.T) {
	d := anthropicmessages.UsageDeltaEx(anthropicmessages.NewUsage(jsonx.Int(1), jsonx.Int(2)))
	if d.Len() != 6 || d.Has("cache_creation") || d.Has("service_tier") || d.Has("inference_geo") {
		t.Fatal(d.Keys())
	}
	creation := jsonx.NewObject(jsonx.M("ephemeral_5m_input_tokens", jsonx.Int(3)), jsonx.M("ephemeral_1h_input_tokens", jsonx.Int(7)))
	usage := jsonx.NewObject(jsonx.M("cache_creation", creation), jsonx.M("cache_creation_input_tokens", jsonx.Int(10)))
	for _, explicit := range []bool{false, true} {
		if explicit {
			d.Define("cache_creation", jsonx.Undefined)
		}
		snapshot, err := anthropicmessages.MergeUsageSnapshot(usage, d)
		if err != nil || snapshot.Field("cache_creation") != creation {
			t.Fatal(snapshot, err)
		}
		a := anthropicmessages.NewEventAccumulator()
		if err := a.Accept(jsonx.NewObject(jsonx.M("type", "message_start"), jsonx.M("message", jsonx.NewObject(jsonx.M("usage", usage))))); err != nil {
			t.Fatal(err)
		}
		if err := a.Accept(jsonx.NewObject(jsonx.M("type", "message_delta"), jsonx.M("delta", jsonx.NewObject()), jsonx.M("usage", d))); err != nil {
			t.Fatal(err)
		}
		result, err := a.Result()
		if err != nil {
			t.Fatal(err)
		}
		u, _ := result.Object("usage")
		split, err := anthropicmessages.SplitCacheCreationTokens(u)
		if err != nil || split.FiveMinutes != 3 || split.OneHour != 7 {
			t.Fatal(split, err)
		}
	}
	u := jsonx.NewObject()
	u.Define("cache_creation_input_tokens", jsonx.Undefined)
	if split, err := anthropicmessages.SplitCacheCreationTokens(u); err != nil || split != (anthropicmessages.CacheWriteTokens{}) {
		t.Fatal(split, err)
	}
}
func TestStringStartAndCompaction(t *testing.T) {
	a := anthropicmessages.NewEventAccumulator()
	delta := jsonx.NewObject(jsonx.M("type", "compaction_delta"))
	delta.Define("encrypted_content", jsonx.Undefined)
	for _, event := range []*jsonx.Object{
		jsonx.NewObject(jsonx.M("type", "message_start"), jsonx.M("message", "ab")),
		jsonx.NewObject(jsonx.M("type", "content_block_start"), jsonx.M("index", jsonx.Int(0)), jsonx.M("content_block", "ab")),
		jsonx.NewObject(jsonx.M("type", "content_block_start"), jsonx.M("index", jsonx.Int(1)), jsonx.M("content_block", jsonx.NewObject(jsonx.M("type", "compaction"), jsonx.M("encrypted_content", "abc")))),
		jsonx.NewObject(jsonx.M("type", "content_block_delta"), jsonx.M("index", jsonx.Int(1)), jsonx.M("delta", delta)),
	} {
		if err := a.Accept(event); err != nil {
			t.Fatal(err)
		}
	}
	r, err := a.Result()
	b, _ := a.ContentBlock(0)
	c, _ := a.ContentBlock(1)
	if err != nil || r.Field("0") != "a" || b.Field("1") != "b" || c.Field("encrypted_content") != "abc" {
		t.Fatal(r, b, c, err)
	}
}
