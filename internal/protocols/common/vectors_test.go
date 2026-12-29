package common_test

import (
	"errors"
	"math"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/protocoltest"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

// text returns argument i, where null and missing are the empty string.
func text(c *testvec.Case, i int) string {
	value, _ := c.Arg(i).(string)
	return value
}

func optionalText(c *testvec.Case, i int) *string {
	if value, ok := c.Arg(i).(string); ok {
		return &value
	}
	return nil
}

func orUndefined(value any, ok bool) any {
	if !ok {
		return jsonx.Undefined
	}
	return value
}

func orNull(value any, ok bool) any {
	if !ok {
		return nil
	}
	return value
}

func protocolFrameValue(frame common.ProtocolFrame[any]) any {
	if frame.Done {
		return jsonx.NewObject(jsonx.M("type", "done"))
	}
	return jsonx.NewObject(jsonx.M("type", "event"), jsonx.M("event", frame.Event))
}

func targetFrameValue(frame common.TargetFrame) any {
	if frame.Done {
		return jsonx.NewObject(jsonx.M("type", "done"))
	}
	kind := "sse-json"
	if frame.Frame.Type == common.SSERaw {
		kind = "sse-raw"
	}
	return jsonx.NewObject(jsonx.M("type", kind), jsonx.M("data", frame.Data), jsonx.M("frame", protocoltest.FrameValue(frame.Frame)))
}

func TestVectors(t *testing.T) {
	t.Parallel()
	ofText := func(test func(string) bool) func(*testvec.Case) {
		return func(c *testvec.Case) { c.Check(test(text(c, 0)), nil) }
	}
	ofValue := func(test func(jsonx.Value) bool) func(*testvec.Case) {
		return func(c *testvec.Case) { c.Check(test(c.Arg(0)), nil) }
	}
	// A Go stream result is a (value, error) pair, which StreamResult values are
	// converted to and from.
	streamResult := func(ok bool, key string) func(*testvec.Case) {
		return func(c *testvec.Case) {
			c.Check(jsonx.NewObject(jsonx.M("ok", ok), jsonx.M(key, c.Arg(0))), nil)
		}
	}

	testvec.RunWith(t, testvec.Options{Markers: protocoltest.Markers, Parallel: true}, testvec.Handlers{
		"streamOk":  streamResult(true, "value"),
		"streamErr": streamResult(false, "error"),
		"abortedProtocolStreamError": func(c *testvec.Case) {
			ctx := protocoltest.SignalContext(c, c.Arg(0))
			c.Check(protocoltest.StreamErrorValue(common.AbortedStreamError(ctx)), nil)
		},
		"decodeSSEFrames": func(c *testvec.Case) {
			s, _ := protocoltest.New(c, 1)
			chunks := protocoltest.ResultSource(s, 0, func(item any) []byte { return item.([]byte) })
			c.Check(protocoltest.CollectResults(s, common.DecodeSSEFrames(chunks), protocoltest.FrameValue, protocoltest.TransportCause), nil)
			s.CheckObserved()
		},
		"decodeTargetStreamFrames": func(c *testvec.Case) {
			s, options := protocoltest.New(c, 1)
			frames := protocoltest.ResultSource(s, 0, protocoltest.Frame)
			target := common.TargetStreamOptions{OnSSEFrame: s.OnSSEFrame(options)}
			target.Protocol, _ = options.String("protocol")
			target.MalformedJSONEventName, _ = options.String("malformedJsonEventName")
			target.RawFrames, _ = options.Bool("onRawFrame")
			decoded := common.DecodeTargetStreamFrames(s.Context, frames, target)
			c.Check(protocoltest.CollectResults(s, decoded, targetFrameValue, protocoltest.StreamErrorValue), nil)
			s.CheckObserved()
		},
		"parseSSEStream": func(c *testvec.Case) {
			s, _ := protocoltest.New(c, 1)
			body := protocoltest.NewBody(s, 0)
			var closeErr error
			got := protocoltest.Collect(s, func(yield func(common.SSEFrame, error) bool) {
				defer func() {
					if failure := recover(); failure != nil {
						closeErr = failure.(error)
					}
				}()
				common.ParseSSEStream(s.Context, body)(yield)
			}, protocoltest.FrameValue)
			if closeErr != nil {
				got.Err = testvec.ErrorOf(closeErr)
			}
			want := c.Expect(c.Raw.Field("result")).(*testvec.Stream)
			if diff := testvec.Diff(want, got); diff != "" {
				c.Error(diff)
			}
			body.CheckObserved()
		},

		"sseFrame": func(c *testvec.Case) {
			c.Check(protocoltest.FrameValue(common.NewNamedSSEFrame(text(c, 0), c.Arg(1))), nil)
		},
		"sseRawFrame": func(c *testvec.Case) {
			c.Check(protocoltest.FrameValue(common.NewSSERawFrame(text(c, 0))), nil)
		},
		"sseCommentFrame": func(c *testvec.Case) {
			c.Check(protocoltest.FrameValue(common.NewSSECommentFrame(text(c, 0))), nil)
		},
		"eventFrame": func(c *testvec.Case) { c.Check(protocolFrameValue(common.EventFrame(c.Arg(0))), nil) },
		"doneFrame":  func(c *testvec.Case) { c.Check(protocolFrameValue(common.DoneFrame[any]()), nil) },
		"serializeSseFrame": func(c *testvec.Case) {
			c.Check(protocoltest.Frame(c.Arg(0)).Serialize())
		},

		"parseMediaType": func(c *testvec.Case) {
			parsed, ok := common.ParseMediaType(text(c, 0))
			c.Check(orNull(jsonx.NewObject(
				jsonx.M("essence", parsed.Essence), jsonx.M("type", parsed.Type), jsonx.M("subtype", parsed.Subtype),
			), ok), nil)
		},
		"mediaTypeEssence": func(c *testvec.Case) {
			essence := common.MediaTypeEssence(text(c, 0))
			c.Check(orNull(essence, essence != ""), nil)
		},
		"isJsonMediaType":              ofText(common.IsJSONMediaType),
		"isXmlMediaType":               ofText(common.IsXMLMediaType),
		"isTextualMediaType":           ofText(common.IsTextualMediaType),
		"isEventStreamMediaType":       ofText(common.IsEventStreamMediaType),
		"isImageMediaType":             ofText(common.IsImageMediaType),
		"isMultipartFormDataMediaType": ofText(common.IsMultipartFormDataMediaType),
		"parseBase64ImageDataUrl": func(c *testvec.Case) {
			image, ok := common.ParseBase64ImageDataURL(text(c, 0))
			c.Check(orNull(jsonx.NewObject(jsonx.M("mimeType", image.MimeType), jsonx.M("base64", image.Base64)), ok), nil)
		},
		"isBase64ImageDataUrl": func(c *testvec.Case) {
			result, err := common.IsBase64ImageDataURL(c.Arg(0))
			c.Check(result, err)
		},

		"isLazyUploadedFile": func(c *testvec.Case) {
			raw, _ := c.Raw.Array("args")
			file := &common.UploadedFile{}
			if raw.At(0).(*jsonx.Object).Has("lazyBase64") {
				file.Lazy = &common.LazyFileContent{}
			}
			c.Check(file.IsLazy(), nil)
		},
		"isFastServiceTier": ofText(common.IsFastServiceTier),
		"FAST_SERVICE_TIER": func(c *testvec.Case) { c.Check(common.FastServiceTier, nil) },

		"splitInclusiveInputTokens": func(c *testvec.Case) {
			split, err := common.SplitInclusiveInputTokens(c.Arg(0), c.Arg(1), c.Arg(2))
			c.Check(jsonx.NewObject(
				jsonx.M("input", jsonx.Float(split.Input)),
				jsonx.M("cacheRead", jsonx.Int(split.CacheRead)),
				jsonx.M("cacheWrite", jsonx.Int(split.CacheWrite)),
			), err)
		},
		"splitInclusiveOutputTokens": func(c *testvec.Case) {
			split, err := common.SplitInclusiveOutputTokens(c.Arg(0), c.Arg(1))
			c.Check(jsonx.NewObject(
				jsonx.M("output", jsonx.Float(split.Output)), jsonx.M("reasoning", jsonx.Int(split.Reasoning)),
			), err)
		},

		"isOpenAIErrorBody": ofValue(common.IsOpenAIErrorBody),
		"decodeOpenAIError": func(c *testvec.Case) {
			body, ok := common.DecodeOpenAIError(protocoltest.BufferedBody(c.Arg(0)))
			c.Check(orNull(jsonx.NewObject(jsonx.M("error", body)), ok), nil)
		},
		"openaiErrorBody": func(c *testvec.Case) {
			errorType := common.OpenAIInvalidRequestError
			if given := optionalText(c, 1); given != nil {
				errorType = *given
			}
			extra, _ := c.Arg(2).(*jsonx.Object)
			c.Check(common.OpenAIErrorBody(text(c, 0), errorType, extra), nil)
		},
		"googleRpcStatusForHttpStatus": func(c *testvec.Case) {
			status := testvec.Arg[jsonx.Number](c, 0).Float64()
			if math.IsNaN(status) {
				status = 0 // an int cannot be NaN
			}
			name, ok := common.GoogleRPCStatusForHTTPStatus(int(status))
			c.Check(orUndefined(name, ok), nil)
		},
		"googleRpcHttpStatusCode": func(c *testvec.Case) { c.Check(common.GoogleRPCHTTPStatusCode(c.Arg(0)), nil) },
		"openaiErrorPayloadMessage": func(c *testvec.Case) {
			message, ok := common.OpenAIErrorPayloadMessage(c.Arg(0))
			c.Check(orNull(message, ok), nil)
		},
		"isOpenAIUsageOnlyEventShape": ofValue(common.IsOpenAIUsageOnlyEventShape),

		"captureExtras": func(c *testvec.Case) {
			var known []string
			for _, key := range testvec.Arg[*jsonx.Array](c, 1).All() {
				known = append(known, key.(string))
			}
			into := testvec.Arg[*jsonx.Object](c, 2)
			sources := testvec.Arg[*jsonx.Array](c, 0)
			for _, source := range sources.All() {
				common.CaptureExtras(source.(*jsonx.Object), known, into)
			}
			c.Check(into, nil)
			if !jsonx.Equal(sources, c.Arg(0)) {
				c.Error("a source was modified")
			}
		},
	})
}

func TestIsBase64ImageDataURLNonText(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		value jsonx.Value
		want  string
	}{
		"number":    {jsonx.Float(5), "Cannot read properties of undefined (reading '0')"},
		"boolean":   {true, "Cannot read properties of undefined (reading '0')"},
		"object":    {jsonx.NewObject(), "Cannot read properties of undefined (reading '0')"},
		"null":      {nil, "Cannot read properties of null (reading 'chunks')"},
		"undefined": {jsonx.Undefined, "Cannot read properties of undefined (reading 'chunks')"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ok, err := common.IsBase64ImageDataURL(test.value)
			var typeError *jsonx.TypeError
			if ok || !errors.As(err, &typeError) || err.Error() != test.want {
				t.Errorf("got %v, %v", ok, err)
			}
		})
	}
	for text, want := range map[string]bool{
		"data:image/png;base64,":  true,
		"data:text/plain;base64,": false,
	} {
		value, err := jsonx.Parse(`{"chunks":[{"kind":"inline","text":"` + text + `"}]}`)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := common.IsBase64ImageDataURL(value); err != nil || got != want {
			t.Errorf("%s: got %v, %v", text, got, err)
		}
	}
}

func TestUndefinedStreamFields(t *testing.T) {
	event := jsonx.NewObject(jsonx.M("choices", jsonx.NewArray()))
	event.Define("usage", jsonx.Undefined)
	if common.IsOpenAIUsageOnlyEventShape(event) {
		t.Fatal("undefined usage counted as usage")
	}
	entry := jsonx.NewObject(jsonx.M("index", jsonx.Int(0)), jsonx.M("x", "a"))
	into := jsonx.NewObject(jsonx.M("x", "a"), jsonx.M("items", jsonx.NewArray(entry)))
	update := jsonx.NewObject(jsonx.M("index", jsonx.Int(0)))
	update.Define("x", jsonx.Undefined)
	source := jsonx.NewObject(jsonx.M("items", jsonx.NewArray(update)))
	source.Define("x", jsonx.Undefined)
	common.CaptureExtras(source, nil, into)
	items, _ := into.Array("items")
	if into.Field("x") != "a" || items.At(0).(*jsonx.Object).Field("x") != "a" {
		t.Fatal(common.JSONText(into))
	}
}

func TestUndefinedPlaceholder(t *testing.T) {
	for _, key := range []string{"finish_reason", "delta"} {
		choice := jsonx.NewObject()
		choice.Define(key, jsonx.Undefined)
		if !common.IsOpenAIUsageOnlyEventShape(jsonx.NewObject(jsonx.M("usage", jsonx.NewObject()), jsonx.M("choices", jsonx.NewArray(choice)))) {
			t.Error(key)
		}
	}
}

func TestUndefinedInclusiveTotals(t *testing.T) {
	input, err := common.SplitInclusiveInputTokens(jsonx.Undefined, jsonx.Int(2), jsonx.Undefined)
	if err != nil || !math.IsNaN(input.Input) || input.CacheRead != 2 {
		t.Fatalf("input=%v err=%v", input, err)
	}
	output, err := common.SplitInclusiveOutputTokens(jsonx.Undefined, jsonx.Undefined)
	if err != nil || !math.IsNaN(output.Output) {
		t.Fatalf("output=%v err=%v", output, err)
	}
}

func TestInclusiveNegativeZero(t *testing.T) {
	zero := jsonx.Float(math.Copysign(0, -1))
	in, err := common.SplitInclusiveInputTokens(zero, jsonx.Undefined, jsonx.Undefined)
	if err != nil || !math.Signbit(in.Input) {
		t.Fatal(in, err)
	}
	out, err := common.SplitInclusiveOutputTokens(zero, jsonx.Undefined)
	if err != nil || !math.Signbit(out.Output) {
		t.Fatal(out, err)
	}
}
