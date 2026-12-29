package images_test

import (
	"context"
	"errors"
	"iter"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/images"
)

func frameValue(f images.Frame) any {
	if f.Done {
		return jsonx.NewObject(jsonx.M("type", "done"))
	}
	return jsonx.NewObject(jsonx.M("type", "event"), jsonx.M("event", f.Event))
}

func frame(o *object) images.Frame {
	return images.Frame{Done: o.Field("type") == "done", Event: obj(o, "event")}
}

func checkStream[I, O any](c *testvec.Case, raw *object, input *testvec.Stream,
	decode func(*object) I, convert func(iter.Seq2[I, error]) iter.Seq2[O, error], encode func(O) any) {
	c.Helper()
	pulled := 0
	closed := false
	source := func(yield func(I, error) bool) {
		defer func() { closed = true }()
		for _, item := range input.Items {
			pulled++
			if !yield(decode(item.(*object)), nil) {
				return
			}
		}
		if input.Err != nil {
			var zero I
			yield(zero, errors.New(input.Err.Message))
		}
	}
	result := convert(source)
	if pulled != 0 || closed {
		c.Fatal("eager read of source")
	}
	out := &testvec.Stream{}
	at := jsonx.NewArray()
	for value, err := range result {
		if err != nil {
			out.Err = testvec.ErrorOf(err)
			break
		}
		at.Append(jsonx.Int(int64(pulled)))
		out.Items = append(out.Items, encode(value))
	}
	c.Diff("stream", raw.Field("result"), out)
	c.Diff("pulledAt", raw.Field("pulledAt"), at)
	c.Diff("pulled", raw.Field("pulled"), pulled)
	c.Diff("closed", raw.Field("closed"), closed)
}

func readEvents(c *testvec.Case, read func(images.Frames) images.Records) {
	checkStream(c, c.Raw, testvec.Arg[*testvec.Stream](c, 0), frame, read, func(o *object) any { return o })
}

func writeEvents(c *testvec.Case, write func(images.Records) images.Frames) {
	checkStream(c, c.Raw, testvec.Arg[*testvec.Stream](c, 0), func(o *object) *object { return o }, write, frameValue)
}

func checkTrip[T any](c *testvec.Case, trip *images.Trip[T], target *object) {
	c.Helper()
	c.Check(jsonx.NewObject(jsonx.M("type", "trip"), jsonx.M("target", target)), nil)
	for _, v := range array(c.Raw, "events").All() {
		scenario := v.(*object)
		checkStream(c, scenario, c.Decode(scenario.Field("frames")).(*testvec.Stream), frame, trip.Events, frameValue)
	}
	for _, v := range array(c.Raw, "errors").All() {
		scenario := v.(*object)
		response, ok := trip.Error(int(*integer(scenario, "status")), c.Decode(scenario.Field("body")))
		result := jsonx.Undefined
		if ok {
			result = jsonx.NewObject(jsonx.M("status", jsonx.Int(int64(response.Status))), jsonx.M("body", response.Body))
		}
		c.Diff("error translator", scenario.Field("result"), result)
	}
}

func TestEarlyStop(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name  string
		event *object
		read  func(images.Frames) images.Records
	}{
		{"gemini error", jsonx.NewObject(jsonx.M("error", jsonx.NewObject(jsonx.M("code", jsonx.Int(429)), jsonx.M("message", "slow")))), images.ReadGeminiEvents},
		{"partial", jsonx.NewObject(jsonx.M("type", "image_generation.partial_image"), jsonx.M("b64_json", "a")), images.ReadOpenAIEvents},
		{"completed", jsonx.NewObject(jsonx.M("type", "image_edit.completed"), jsonx.M("b64_json", "b")), images.ReadOpenAIEvents},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			closed := false
			frames := func(yield func(images.Frame, error) bool) {
				defer func() { closed = true }()
				if yield(common.EventFrame(test.event), nil) {
					t.Fatal("source advanced past early stop")
				}
			}
			received := false
			for _, err := range test.read(frames) {
				received = true
				if err != nil {
					t.Fatal(err)
				}
				break
			}
			if !received {
				t.Fatal("missing first record")
			}
			if !closed {
				t.Fatal("source still open")
			}
		})
	}
}

func TestOpenAIImagesMissingCreated(t *testing.T) {
	t.Parallel()
	frames, err := images.OpenAIImagesResultToProtocolFrames(payload(t, `{"data":[{"b64_json":"X"}]}`), "generate")
	if err != nil || len(frames) != 2 {
		t.Fatalf("frames: %v, %v", frames, err)
	}
	event := frames[0].Event
	if value, ok := event.Get("created_at"); !ok || value != jsonx.Undefined {
		t.Fatalf("created_at: %v, present: %v", value, ok)
	}
	if got := common.JSONText(event); got != `{"type":"image_generation.completed","b64_json":"X"}` {
		t.Errorf("serialized event: %s", got)
	}
}

func TestRouteCancellation(t *testing.T) {
	t.Parallel()
	trip := images.RouteViaOpenAIGenerations(images.Request{Operation: "generate", N: 1}, "cat", "m")
	frames := func(yield func(images.Frame, error) bool) {
		if yield(common.EventFrame(jsonx.NewObject(jsonx.M("type", "image_generation.completed"), jsonx.M("b64_json", "x"))), nil) {
			yield(images.Frame{}, context.Canceled)
		}
	}
	for _, err := range trip.Events(frames) {
		if err != context.Canceled {
			t.Fatalf("expected cancellation before buffered images, got %v", err)
		}
		return
	}
	t.Fatal("missing cancellation")
}

func TestOpenAIFramesConsumedOnce(t *testing.T) {
	frames := images.WriteOpenAIEvents(func(func(*jsonx.Object, error) bool) {}, images.OpenAIEventOptions{})
	for _, want := range []int{2, 0} {
		count := 0
		for _, err := range frames {
			if err != nil {
				t.Fatal(err)
			}
			count++
		}
		if count != want {
			t.Fatalf("got %d frames, want %d", count, want)
		}
	}
}

func TestGeminiReadsFinalImage(t *testing.T) {
	image := jsonx.NewObject(jsonx.M("b64Json", "A"), jsonx.M("mimeType", "image/png"))
	records := func(yield func(*jsonx.Object, error) bool) {
		if yield(jsonx.NewObject(jsonx.M("type", "image"), jsonx.M("image", image)), nil) {
			image.Set("b64Json", "B")
		}
	}
	for f, err := range images.WriteGeminiEvents(records, "m") {
		if err != nil {
			t.Fatal(err)
		}
		candidates, _ := f.Event.Array("candidates")
		if common.JSONText(candidates) != `[{"index":0,"content":{"role":"model","parts":[{"inlineData":{"mimeType":"image/png","data":"B"}}]},"finishReason":"STOP"}]` {
			t.Fatal(common.JSONText(candidates))
		}
		return
	}
	t.Fatal("missing event")
}
