package images_test

import (
	"errors"
	"math"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiimages"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/images"
)

func payload(t *testing.T, raw string) *object {
	t.Helper()
	v, err := jsonx.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return v.(*object)
}

func checkTypeError(t *testing.T, err error, message string) {
	t.Helper()
	var typeError *jsonx.TypeError
	if !errors.As(err, &typeError) || err.Error() != message {
		t.Fatalf("got %T %v, want TypeError %q", err, err, message)
	}
}

func TestGeminiConfigFallback(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"imageSize", "aspectRatio", "mimeType"} {
		body := payload(t, `{"generationConfig":{"responseFormat":{"image":{}}}}`)
		image := obj(obj(obj(body, "generationConfig"), "responseFormat"), "image")
		image.Set(key, nil)
		_, err := images.ParseGeminiRequest(body)
		checkTypeError(t, err, "Cannot read properties of null (reading 'trim')")
		image.Define(key, jsonx.Undefined)
		if result, err := images.ParseGeminiRequest(body); err != nil || result.Failure != nil {
			t.Errorf("%s: %v, %v", key, result.Failure, err)
		}
	}
	for _, ratio := range []string{"AſPECT_RATIO_16_9", "ASPECT_RATıO_16_9"} {
		body := payload(t, `{"generationConfig":{"imageConfig":{}}}`)
		obj(obj(body, "generationConfig"), "imageConfig").Set("aspectRatio", ratio)
		result, err := images.ParseGeminiRequest(body)
		if err != nil || result.Failure == nil || result.Failure.Message != "Unsupported generationConfig.imageConfig.aspectRatio '"+ratio+"'." {
			t.Errorf("%s: %v, %v", ratio, result.Failure, err)
		}
	}
}

func TestUndefinedImageOptions(t *testing.T) {
	t.Parallel()
	body := payload(t, `{"generationConfig":{"imageConfig":{"imageOutputOptions":{}},"responseFormat":{"image":{"imageSize":"10x5","aspectRatio":"2:1","mimeType":"image/png"}}}}`)
	config := obj(body, "generationConfig")
	ic := obj(config, "imageConfig")
	config.Define("candidateCount", jsonx.Undefined)
	ic.Define("imageSize", jsonx.Undefined)
	ic.Define("aspectRatio", jsonx.Undefined)
	opts := obj(ic, "imageOutputOptions")
	opts.Define("compressionQuality", jsonx.Undefined)
	opts.Define("mimeType", jsonx.Undefined)
	g, err := images.ReadGeminiRequest(body)
	if err != nil {
		t.Fatal(err)
	}
	if r := g.Request; r.N != 1 || r.Size == nil || r.Size.Raw != "10x5" || r.AspectRatio == nil || r.AspectRatio.Label != "2:1" || r.OutputFormat != "png" || r.OutputCompression != nil {
		t.Fatalf("unexpected request: %+v", r)
	}
	params := jsonx.NewObject(jsonx.M("prompt", "p"))
	for _, key := range []string{"n", "quality", "response_format", "stream", "background", "output_format", "output_compression", "size"} {
		params.Define(key, jsonx.Undefined)
	}
	o, err := images.ReadOpenAIGenerationsRequest(params)
	if err != nil || o.Request != (images.Request{N: 1, Operation: "generate"}) || o.Echo != (images.Echo{}) || o.Stream {
		t.Fatalf("unexpected generation parameters: %+v, %v", o, err)
	}
}

func TestEditsNegativeZero(t *testing.T) {
	t.Parallel()
	edit := &openaiimages.EditsRequest{Images: []openaiimages.EditsSource{{Kind: openaiimages.EditsUpload}},
		Parameters: payload(t, `{"prompt":"p","output_format":"jpeg","output_compression":"-0"}`)}
	parsed, err := images.ReadOpenAIEditsRequest(edit)
	if err != nil {
		t.Fatal(err)
	}
	if n := parsed.Request.OutputCompression; n == nil || *n != 0 || !math.Signbit(*n) {
		t.Fatalf("expected negative zero, got %+v", parsed.Request)
	}
	out := images.WriteOpenAIGenerationsPayload(parsed.Request, "p")
	if n, ok := out.Number("output_compression"); !ok || !math.Signbit(n.Float64()) {
		t.Errorf("output_compression: %v", out.Field("output_compression"))
	}
}

func singleFrame(event *object) images.Frames {
	return func(yield func(images.Frame, error) bool) { yield(common.EventFrame(event), nil) }
}

func TestGeminiPartKeys(t *testing.T) {
	t.Parallel()
	body := payload(t, `{"contents":[{"parts":[{"text":"X"}]}]}`)
	parts := array(array(body, "contents").At(0).(*object), "parts")
	parts.At(0).(*object).Define("inlineData", jsonx.Undefined)
	request, err := images.ReadGeminiRequest(body)
	if err != nil || len(request.PromptSegments) != 1 || request.PromptSegments[0] != "X" {
		t.Fatalf("text with undefined inlineData: %+v, %v", request, err)
	}
	check := func(key string) {
		t.Helper()
		result, err := images.ParseGeminiRequest(body)
		want := "Gemini generateContent part has no recognized content. Keys present: " + key + "."
		if err != nil || result.Failure == nil || result.Failure.Message != want || *result.Failure.Param != "contents" {
			t.Errorf("want %q, got %v, %v", want, result.Failure, err)
		}
	}
	for _, key := range []string{"text", "thoughtSignature"} {
		part := jsonx.NewObject()
		part.Define(key, jsonx.Undefined)
		parts.Set(0, part)
		check(key)
	}
	for _, token := range []string{"9007199254740993", "-0"} {
		body = payload(t, `{"contents":[{"parts":[`+token+`]}]}`)
		check("rawJSON")
	}
}

func TestGeminiInlineMIME(t *testing.T) {
	t.Parallel()
	for _, value := range []jsonx.Value{jsonx.Int(1), true, jsonx.NewObject()} {
		inline := jsonx.NewObject(jsonx.M("mimeType", value), jsonx.M("data", "X"))
		parts := jsonx.NewArray(jsonx.NewObject(jsonx.M("inlineData", inline)))
		content := jsonx.NewObject(jsonx.M("parts", parts))
		body := jsonx.NewObject(jsonx.M("contents", jsonx.NewArray(content)))
		_, err := images.ParseGeminiRequest(body)
		const message = "header.charCodeAt is not a function"
		checkTypeError(t, err, message)
		event := jsonx.NewObject(jsonx.M("candidates", jsonx.NewArray(jsonx.NewObject(jsonx.M("content", content)))))
		checkGeminiEventError(t, singleFrame(event), 0, message)
	}
}

func checkGeminiEventError(t *testing.T, frames images.Frames, imagesBeforeError int, message string) {
	t.Helper()
	count := 0
	var failure error
	for item, err := range images.ReadGeminiEvents(frames) {
		if failure != nil {
			t.Fatal("unexpected record after failure")
		}
		if err != nil {
			failure = err
		} else if item.Field("type") == "image" {
			count++
		} else {
			t.Fatalf("unexpected record: %v", item)
		}
	}
	if count != imagesBeforeError {
		t.Fatalf("got %d images, want %d", count, imagesBeforeError)
	}
	checkTypeError(t, failure, message)
}

func TestGeminiInvalidCollectionsStopStream(t *testing.T) {
	t.Parallel()
	for raw, kind := range map[string]string{
		`{"candidates":{}}`:                        "object",
		`{"candidates":[{"content":{"parts":5}}]}`: "number 5",
	} {
		frames := func(yield func(images.Frame, error) bool) {
			if yield(common.EventFrame(payload(t, raw)), nil) {
				t.Fatal("source advanced past invalid collection")
			}
		}
		checkGeminiEventError(t, frames, 0, kind+" is not iterable (cannot read property Symbol(Symbol.iterator))")
	}
}

const imageEvent = `{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"image/png","data":"X"}}]}}]}`

func TestGeminiInvalidLogprobsStopStream(t *testing.T) {
	t.Parallel()
	for key, value := range map[string]jsonx.Value{"chosenCandidates": jsonx.Int(2), "topCandidates": jsonx.NewObject()} {
		event := payload(t, imageEvent)
		candidate := array(event, "candidates").At(0).(*object)
		candidate.Set("logprobsResult", jsonx.NewObject(jsonx.M(key, value)))
		frames := func(yield func(images.Frame, error) bool) {
			if yield(common.EventFrame(event), nil) {
				t.Fatal("source advanced past invalid logprobs")
			}
		}
		checkGeminiEventError(t, frames, 0, "(later."+key+" ?? []) is not iterable")
	}
}

func TestGeminiUndefinedCandidateFields(t *testing.T) {
	t.Parallel()
	for key, want := range map[string]string{"index": "image", "content": "error"} {
		event := payload(t, imageEvent)
		array(event, "candidates").At(0).(*object).Define(key, jsonx.Undefined)
		count := 0
		for item, err := range images.ReadGeminiEvents(singleFrame(event)) {
			count++
			if err != nil || item.Field("type") != want || want == "error" && item.Field("status") != jsonx.Int(502) {
				t.Fatalf("%s: got %v, %v", key, item, err)
			}
		}
		if count != 1 {
			t.Fatalf("%s: got %d records", key, count)
		}
	}
}

func TestGeminiUsageDetailsAfterImages(t *testing.T) {
	t.Parallel()
	for raw, message := range map[string]string{
		`{"promptTokenCount":3,"promptTokensDetails":[{"modality":5,"tokenCount":2}]}`: "entry.modality?.toUpperCase is not a function",
		`{"totalTokenCount":5,"promptTokensDetails":[null]}`:                           "Cannot read properties of null (reading 'tokenCount')",
		`{"promptTokenCount":3,"candidatesTokensDetails":[null]}`:                      "Cannot read properties of null (reading 'tokenCount')",
	} {
		event := payload(t, imageEvent)
		event.Set("usageMetadata", payload(t, raw))
		checkGeminiEventError(t, singleFrame(event), 1, message)
	}
}

func TestGeminiUsageOverflow(t *testing.T) {
	t.Parallel()
	event := payload(t, imageEvent)
	event.Set("usageMetadata", payload(t, `{"promptTokenCount":1e308,"toolUsePromptTokenCount":1e308}`))
	check := func(frames images.Frames, field, input, total, wire string) {
		t.Helper()
		for frame, err := range frames {
			if err != nil {
				t.Fatal(err)
			}
			usage := obj(frame.Event, field)
			for _, key := range []string{input, total} {
				if n, ok := usage.Number(key); !ok || !math.IsInf(n.Float64(), 1) {
					t.Errorf("%s: %v", key, usage.Field(key))
				}
			}
			if text := common.JSONText(usage); text != wire {
				t.Errorf("serialized %s: %s", field, text)
			}
			return
		}
		t.Fatal("missing completed event")
	}
	check(images.WriteOpenAIEvents(images.ReadGeminiEvents(singleFrame(event)), images.OpenAIEventOptions{}),
		"usage", "input_tokens", "total_tokens", `{"input_tokens":null,"total_tokens":null}`)
	check(images.WriteGeminiEvents(images.ReadGeminiEvents(singleFrame(event)), "m"),
		"usageMetadata", "promptTokenCount", "totalTokenCount", `{"promptTokenCount":null,"totalTokenCount":null}`)
}

func TestGeminiFractionalStatus(t *testing.T) {
	t.Parallel()
	for message, want := range map[string]string{
		"x":                           `{"code":400.5,"status":"UNKNOWN","message":"x"}`,
		"maximum context length is 1": `{"code":400,"status":"INVALID_ARGUMENT","message":"maximum context length is 1"}`,
	} {
		item := payload(t, `{"type":"error","error":{},"status":400.5}`)
		obj(item, "error").Set("message", message)
		records := func(yield func(*object, error) bool) { yield(item, nil) }
		var got string
		for frame, err := range images.WriteGeminiEvents(records, "m") {
			if err != nil {
				t.Fatal(err)
			}
			got = common.JSONText(frame.Event.Field("error"))
			break
		}
		if got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
}

func TestGeminiExplicitZeroStatus(t *testing.T) {
	t.Parallel()
	item := payload(t, `{"type":"error","error":{"message":"x"},"status":0}`)
	check := func(body *object) {
		t.Helper()
		if got := common.JSONText(body); got != `{"error":{"code":0,"status":"UNKNOWN","message":"x"}}` {
			t.Fatalf("unexpected RPC error: %s", got)
		}
	}
	trip := images.RouteViaOpenAIGenerations(images.Request{N: 1}, "p", "m")
	response, ok := trip.Error(0, jsonx.NewObject(jsonx.M("error", obj(item, "error"))))
	if !ok || response.Status != 0 {
		t.Fatalf("unexpected response: %+v", response)
	}
	check(response.Body)
	records := func(yield func(*object, error) bool) { yield(item, nil) }
	for frame, err := range images.WriteGeminiEvents(records, "m") {
		if err != nil {
			t.Fatal(err)
		}
		check(frame.Event)
		return
	}
	t.Fatal("missing error frame")
}
