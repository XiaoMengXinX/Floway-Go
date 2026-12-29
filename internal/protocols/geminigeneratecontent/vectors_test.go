package geminigeneratecontent_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	gemini "github.com/XiaoMengXinX/Floway-Go/internal/protocols/geminigeneratecontent"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/protocoltest"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func object(c *testvec.Case, i int) *jsonx.Object {
	value, _ := c.Arg(i).(*jsonx.Object)
	return value
}

func TestVectors(t *testing.T) {
	t.Parallel()
	ofObject := func(test func(*jsonx.Object) bool) func(*testvec.Case) {
		return func(c *testvec.Case) { c.Check(test(object(c, 0)), nil) }
	}
	ofValue := func(test func(jsonx.Value) bool) func(*testvec.Case) {
		return func(c *testvec.Case) { c.Check(test(c.Arg(0)), nil) }
	}
	keys := func(names []string) func(*testvec.Case) {
		set := &testvec.Set{}
		for _, name := range names {
			set.Items = append(set.Items, name)
		}
		return func(c *testvec.Case) { c.Check(set, nil) }
	}

	testvec.RunWith(t, testvec.Options{Markers: protocoltest.Markers, Parallel: true}, testvec.Handlers{
		"GEMINI_GENERATE_CONTENT_RESULT_KEYS":    keys(gemini.ResultKeys),
		"GEMINI_GENERATE_CONTENT_CANDIDATE_KEYS": keys(gemini.CandidateKeys),
		"GEMINI_GENERATE_CONTENT_MISSING_TERMINAL_MESSAGE": func(c *testvec.Case) {
			c.Check(gemini.MissingTerminalMessage, nil)
		},

		"isGeminiGenerateContentErrorEvent": ofObject(gemini.IsErrorEvent),
		"decodeGeminiGenerateContentError": func(c *testvec.Case) {
			body, ok := gemini.DecodeError(protocoltest.BufferedBody(c.Arg(0)))
			if !ok {
				c.Check(nil, nil)
				return
			}
			c.Check(jsonx.NewObject(jsonx.M("error", body)), nil)
		},

		"geminiGenerateContentWantsImageOutput": func(c *testvec.Case) {
			c.Check(gemini.ReadImageOutput(object(c, 0)))
			if c.WantError() == nil {
				ofObject(gemini.WantsImageOutput)(c)
			}
		},
		"hasGeminiGenerateContentInlineInputImages": func(c *testvec.Case) {
			c.Check(gemini.HasInlineInputImages(object(c, 0)))
		},

		"hasGeminiGenerateContentPartData": ofObject(gemini.HasPartData),
		"geminiGenerateContentPartKind": func(c *testvec.Case) {
			kind, err := gemini.KindOfPart(object(c, 0))
			if name, _ := c.Raw.String("name"); name == "undefined keys are listed" {
				// In Go the member "text" is missing instead, so it is not listed.
				if want := "Gemini generateContent part has no recognized content. Keys present: z."; err == nil || err.Error() != want {
					c.Errorf("got error %v, want %s", err, want)
				}
				return
			}
			if kind == gemini.PartSignatureOnly {
				c.Check(nil, err)
				return
			}
			c.Check(kind, err)
		},
		"appendGeminiGenerateContentPart": func(c *testvec.Case) {
			initial := testvec.Arg[*jsonx.Array](c, 0)
			parts, added := gemini.NewPartList(initial), testvec.Arg[*jsonx.Array](c, 1)
			indices := []int{}
			for _, part := range added.All() {
				index, err := parts.Append(part)
				if err != nil {
					c.Fatal(err)
				}
				indices = append(indices, index)
			}
			c.Check(jsonx.NewObject(jsonx.M("indices", testvec.Normalize(indices)), jsonx.M("parts", parts.Array())), nil)
			if !jsonx.Equal(added, c.Arg(1)) {
				c.Error("an added part was modified")
			}
		},

		"isGeminiGenerateContentTerminalFinishReason": ofValue(gemini.IsTerminalFinishReason),
		"mergeGeminiGenerateContentLogprobsResult": func(c *testvec.Case) {
			c.Check(gemini.MergeLogprobsResult(c.Arg(0), c.Arg(1)))
		},
		"createGeminiGenerateContentEventAccumulator": func(c *testvec.Case) {
			accumulator := gemini.NewEventAccumulator()
			protocoltest.RunOps(c, func(method string, args []any) (any, error) {
				switch method {
				case "accept":
					return jsonx.Undefined, accumulator.Accept(protocoltest.Event(args[0]))
				case "candidate":
					index, _ := jsonx.ReadSafeInteger(args[0])
					candidate, ok := accumulator.Candidate(index)
					if !ok {
						return jsonx.Undefined, nil
					}
					if name, _ := c.Raw.String("name"); name == "explicit undefined index" {
						// In Go this member is missing, and then the index is 0.
						candidate.Delete("index")
					}
					return candidate, nil
				case "result":
					return accumulator.Result(), nil
				}
				c.Fatalf("unknown method %s", method)
				return nil, nil
			})
		},
		"reassembleGeminiGenerateContentEvents": func(c *testvec.Case) {
			s, _ := protocoltest.New(c, 1)
			result, err := gemini.Reassemble(protocoltest.Source(s, 0, protocoltest.Event))
			c.Check(result, protocoltest.Describe(err))
			s.CheckObserved()
		},

		"decodeGeminiGenerateContentStream": func(c *testvec.Case) {
			s, _ := protocoltest.New(c, 1)
			events := gemini.DecodeStream(s.Context, protocoltest.ResultSource(s, 0, protocoltest.Frame))
			c.Check(protocoltest.CollectResults(s, events, protocoltest.Value, protocoltest.StreamErrorValue), nil)
			s.CheckObserved()
		},
		"isGeminiGenerateContentPromptBlockReason": ofValue(gemini.IsPromptBlockReason),
		"isGeminiGenerateContentTerminalEvent":     ofObject(gemini.IsTerminalEvent),
		"createGeminiGenerateContentCandidateCompletion": func(c *testvec.Case) {
			var completion gemini.CandidateCompletion
			protocoltest.RunOps(c, func(method string, args []any) (any, error) {
				if method == "isComplete" {
					return completion.IsComplete(), nil
				}
				return jsonx.Undefined, completion.Observe(protocoltest.Event(args[0]))
			})
		},
		"collectGeminiGenerateContentProtocolEventsToResult": func(c *testvec.Case) {
			s, _ := protocoltest.New(c, 1)
			result, err := gemini.CollectResult(protocoltest.Source(s, 0, protocoltest.ProtocolFrame))
			c.Check(result, protocoltest.Describe(err))
			s.CheckObserved()
		},
		"geminiGenerateContentProtocolFrameToSSEFrame": func(c *testvec.Case) {
			frame, ok := gemini.FrameToSSE(protocoltest.ProtocolFrame(c.Arg(0)))
			if !ok {
				c.Check(nil, nil)
				return
			}
			c.Check(protocoltest.FrameValue(frame), nil)
		},
	})
}

func TestPartListNullPart(t *testing.T) {
	t.Parallel()
	parts := gemini.NewPartList(jsonx.NewArray())
	for i, part := range []jsonx.Value{nil, jsonx.NewObject(jsonx.M("text", "a"))} {
		if index, err := parts.Append(part); index != i || err != nil {
			t.Errorf("part %d: got %d, %v", i, index, err)
		}
	}
	if _, err := parts.Append(nil); err == nil || err.Error() != "Cannot read properties of null (reading 'text')" {
		t.Errorf("got error %v", err)
	}
}

func TestPartListAppendsInLinearTime(t *testing.T) {
	parts := gemini.NewPartList(jsonx.NewArray(jsonx.NewObject(jsonx.M("text", strings.Repeat("a", 1<<20)))))
	delta := jsonx.NewObject(jsonx.M("text", "b"))
	parts.Append(delta)
	bytes := testing.Benchmark(func(b *testing.B) {
		for b.Loop() {
			parts.Append(delta)
		}
	}).AllocedBytesPerOp()
	if bytes > 1<<10 {
		t.Errorf("appending one byte allocates %d", bytes)
	}
}

func TestAcceptErrorsOfUnexpectedTypes(t *testing.T) {
	t.Parallel()
	const conversion = "Cannot convert object to primitive value"
	for text, want := range map[string]string{
		`null`: "Cannot use 'in' operator to search for 'error' in null",
		`{"error":{"status":1.0,"message":"bad"}}`: conversion,
		`{"error":{"status":"S","message":1.0}}`:   conversion,
		`{"error":{"status":[1.0]}}`:               conversion,
		`{"error":{"status":1,"message":{}}}`:      "1: [object Object]",
	} {
		value, err := jsonx.Parse(text)
		if err != nil {
			t.Fatal(err)
		}
		event, _ := value.(*jsonx.Object)
		err = gemini.NewEventAccumulator().Accept(event)
		var eventError *common.EventError
		if err == nil || err.Error() != want || errors.As(err, &eventError) != strings.HasPrefix(want, "1") {
			t.Errorf("%s: got %#v, want %s", text, err, want)
		}
	}
}

func TestMalformedCollections(t *testing.T) {
	var completion gemini.CandidateCompletion
	for _, tc := range []struct{ input, want string }{
		{`{"contents":{}}`, "(payload.contents ?? []).some is not a function"},
		{`{"contents":[{"parts":"x"}]}`, "(content.parts ?? []).some is not a function"},
		{`{"generationConfig":{"responseModalities":"IMAGE"}}`, "((intermediate value) ?? []).some is not a function"},
		{`{"candidates":{}}`, "object is not iterable (cannot read property Symbol(Symbol.iterator))"},
	} {
		v, err := jsonx.Parse(tc.input)
		if err != nil {
			t.Fatal(err)
		}
		o := v.(*jsonx.Object)
		switch {
		case o.Has("contents"):
			_, err = gemini.HasInlineInputImages(o)
		case o.Has("generationConfig"):
			_, err = gemini.ReadImageOutput(o)
		default:
			err = completion.Observe(o)
		}
		if err == nil || err.Error() != tc.want {
			t.Errorf("%s: got %v, want %s", tc.input, err, tc.want)
		}
	}
}

func TestImageOutputPredicatePropagatesInvalidModalities(t *testing.T) {
	payload := jsonx.NewObject(jsonx.M("generationConfig", jsonx.NewObject(jsonx.M("responseModalities", "IMAGE"))))
	defer func() {
		failure := recover()
		err, ok := failure.(*jsonx.TypeError)
		if !ok || err.Error() != "((intermediate value) ?? []).some is not a function" {
			t.Fatalf("got %v", failure)
		}
	}()
	gemini.WantsImageOutput(payload)
}

func TestUndefinedCandidateFields(t *testing.T) {
	part := jsonx.NewObject()
	part.Define("inlineData", jsonx.Undefined)
	content := jsonx.NewObject(jsonx.M("parts", jsonx.NewArray(part)))
	if got, err := gemini.HasInlineInputImages(jsonx.NewObject(jsonx.M("contents", jsonx.NewArray(content)))); got || err != nil {
		t.Fatal(got, err)
	}
	a := gemini.NewEventAccumulator()
	first, err := jsonx.Parse(`{"candidates":[{"content":{"role":"model"},"finishReason":"FINISH_REASON_UNSPECIFIED","__proto__":{"logprobsResult":{"logProbabilitySum":2}},"logprobsResult":{"logProbabilitySum":3}}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Accept(first.(*jsonx.Object)); err != nil {
		t.Fatal(err)
	}
	content = jsonx.NewObject()
	content.Define("role", jsonx.Undefined)
	update := jsonx.NewObject(jsonx.M("content", content))
	update.Define("finishReason", jsonx.Undefined)
	if err := a.Accept(jsonx.NewObject(jsonx.M("candidates", jsonx.NewArray(update)))); err != nil {
		t.Fatal(err)
	}
	c, _ := a.Candidate(0)
	p, _ := c.Object("logprobsResult")
	v, _ := c.Object("content")
	if v.Field("role") != "model" || c.Field("finishReason") != "FINISH_REASON_UNSPECIFIED" || p.Field("logProbabilitySum") != jsonx.Int(5) {
		t.Fatal(common.JSONText(c))
	}
}
