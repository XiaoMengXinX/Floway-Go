package protocols

import (
	"crypto/rand"
	"strings"
	"testing"
	"time"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/translatetest"
)

var routes = map[string]composition.Translator{
	"routeAnthropicMessagesViaGeminiGenerateContent":     RouteAnthropicMessagesViaGeminiGenerateContent,
	"routeAnthropicMessagesViaOpenAIChatCompletions":     RouteAnthropicMessagesViaOpenAIChatCompletions,
	"routeAnthropicMessagesViaOpenAIResponses":           RouteAnthropicMessagesViaOpenAIResponses,
	"routeGeminiGenerateContentViaAnthropicMessages":     RouteGeminiGenerateContentViaAnthropicMessages,
	"routeGeminiGenerateContentViaOpenAIChatCompletions": RouteGeminiGenerateContentViaOpenAIChatCompletions,
	"routeGeminiGenerateContentViaOpenAIResponses":       RouteGeminiGenerateContentViaOpenAIResponses,
	"routeOpenAIChatCompletionsViaAnthropicMessages":     RouteOpenAIChatCompletionsViaAnthropicMessages,
	"routeOpenAIChatCompletionsViaGeminiGenerateContent": RouteOpenAIChatCompletionsViaGeminiGenerateContent,
	"routeOpenAIChatCompletionsViaOpenAIResponses":       RouteOpenAIChatCompletionsViaOpenAIResponses,
	"routeOpenAIResponsesViaAnthropicMessages":           RouteOpenAIResponsesViaAnthropicMessages,
	"routeOpenAIResponsesViaGeminiGenerateContent":       RouteOpenAIResponsesViaGeminiGenerateContent,
	"routeOpenAIResponsesViaOpenAIChatCompletions":       RouteOpenAIResponsesViaOpenAIChatCompletions,
}

func routeObject(t *testing.T, raw string) *j.Object {
	t.Helper()
	v, err := j.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return v.(*j.Object)
}

func TestRoutes(t *testing.T) {
	testvec.RunFile(t, "../testdata/vectors/routes.json", testvec.Options{}, checkRoute)
	testvec.RunFile(t, "../testdata/vectors/routeErrors.json", testvec.Options{}, checkRouteError)
}

func checkRouteError(c *testvec.Case) {
	symbol := testvec.Field[string](c, "symbol")
	payload := j.NewObject(j.M("model", "src"), j.M("stream", true))
	switch strings.Split(symbol, "Via")[0] {
	case "routeOpenAIResponses":
		payload.Set("input", j.NewArray(j.NewObject(j.M("type", "message"), j.M("role", "user"), j.M("content", "hello"))))
	case "routeGeminiGenerateContent":
		payload.Set("contents", j.NewArray(j.NewObject(j.M("role", "user"), j.M("parts", j.NewArray(j.NewObject(j.M("text", "hello")))))))
	default:
		payload.Set("messages", j.NewArray(j.NewObject(j.M("role", "user"), j.M("content", "hello"))))
	}
	trip, err := routes[symbol](c.Context(), payload, composition.Options{FallbackMaxOutputTokens: j.Int(1024), FallbackMaxOutputTokensSet: true})
	if err != nil {
		c.Fatal(err)
	}
	response, ok := trip.Error(testvec.IntArg(c, 0), c.Arg(1))
	if !ok {
		c.Check(j.Undefined, nil)
		return
	}
	c.Check(j.NewObject(j.M("status", j.Int(int64(response.Status))), j.M("body", response.Body)), nil)
}

func checkRoute(c *testvec.Case) {
	route := routes[testvec.Field[string](c, "symbol")]
	config := testvec.Arg[*j.Object](c, 1)
	secret, _ := config.String("serverSecret")
	opts := composition.Options{SidecarCodec: translatetest.NewSignedCodec(secret)}
	opts.FallbackModel, _ = config.String("fallbackModel")
	opts.FallbackMaxOutputTokens, opts.FallbackMaxOutputTokensSet = config.Get("fallbackMaxOutputTokens")
	trip, err := route(c.Context(), testvec.Arg[*j.Object](c, 0), opts)
	if c.Raw.Has("inputError") {
		input, ok := err.(*shared.InputError)
		if !ok {
			c.Fatalf("expected InputError, got %v", err)
		}
		got := j.NewObject(j.M("type", "input-error"), j.M("message", input.Message))
		if input.Param != nil {
			got.Set("param", *input.Param)
		}
		if input.Code != nil {
			got.Set("code", *input.Code)
		}
		c.Diff("inputError", c.Field("inputError"), got)
		return
	}
	if err != nil {
		c.Fatal(err)
	}
	c.Diff("target", c.Field("target"), trip.Target)
	frames := testvec.Field[*j.Array](c, "frames")
	previous := rand.Reader
	rand.Reader = new(routeRandom)
	c.Cleanup(func() { rand.Reader = previous })
	start := time.Now().Unix()
	events := trip.Events(func(yield func(common.ProtocolFrame[*j.Object], error) bool) {
		for _, v := range frames.All() {
			f := v.(*j.Object)
			event, _ := f.Object("event")
			if !yield(common.ProtocolFrame[*j.Object]{Event: event, Done: f.Field("type") == "done"}, nil) {
				return
			}
		}
	})
	var got testvec.Stream
	for f, err := range events {
		if err != nil {
			got.Err = testvec.ErrorOf(err)
			break
		}
		frame := j.NewObject(j.M("type", "done"))
		if !f.Done {
			f.Event = j.Clone(f.Event).(*j.Object)
			normalizeTime(f.Event, start)
			frame.Set("type", "event")
			frame.Set("event", f.Event)
		}
		got.Items = append(got.Items, frame)
	}
	c.Diff("events", c.Expect(c.Raw.Field("events")), &got)
	if c.Raw.Has("replay") {
		replay := testvec.Field[*j.Object](c, "replay")
		next, err := route(c.Context(), replay.Field("args").(*j.Object), opts)
		if err != nil {
			c.Fatal(err)
		}
		c.Diff("replay.target", replay.Field("target"), next.Target)
	}
}

// The call ID is part of the signed turn digest, so generate it before signing.
type routeRandom byte

func (n *routeRandom) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = byte(*n)
	}
	*n++
	return len(p), nil
}

func normalizeTime(event *j.Object, start int64) {
	response, _ := event.Object("response")
	for key, obj := range map[string]*j.Object{"created": event, "created_at": response} {
		if n, ok := j.ReadSafeInteger(obj.Field(key)); ok && n >= start && n <= time.Now().Unix() {
			obj.Set(key, j.Int(1700000000))
		}
	}
}
