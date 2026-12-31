package host

import (
	"context"
	"errors"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

type sidecarCodec struct {
	ctx context.Context
	obj *jsonx.Object
}

func (c sidecarCodec) Encode(payload any) (string, error) {
	v, err := method(c.ctx, c.obj, "encode", payload)
	return str(v), err
}
func (c sidecarCodec) Decode(encoded string) (any, bool, error) {
	v, err := method(c.ctx, c.obj, "decode", encoded)
	return v, v != jsonx.Undefined, err
}

func translator(route composition.Translator) asyncCallback {
	return func(ctx context.Context, args []any) (any, error) {
		input := asObject(args[0])
		options := asObject(args[1])
		opts := composition.Options{FallbackModel: str(options.Field("fallbackModel"))}
		opts.SidecarCodec = sidecarCodec{ctx, asObject(options.Field("sidecarCodec"))}
		limit := options.Field("fallbackMaxOutputTokens")
		opts.FallbackMaxOutputTokens = limit
		opts.FallbackMaxOutputTokensSet = limit != jsonx.Undefined
		trip, err := route(ctx, input, opts)
		if err != nil {
			var failure *shared.InputError
			if !errors.As(err, &failure) {
				return nil, err
			}
			o := object("type", "input-error", "message", failure.Message)
			set(o, "param", failure.Param)
			set(o, "code", failure.Code)
			return o, nil
		}
		return tripValue(trip.Target, trip.Error, trip.Events), nil
	}
}

func frameValue(f eventFrame) any {
	if f.Done {
		return object("type", "done")
	}
	return object("type", "event", "event", f.Event)
}
func tripValue(target any, translate func(int, any) (composition.ErrorResponse, bool), events func(composition.Frames) composition.Frames) *jsonx.Object {
	return object("type", "trip", "target", target,
		"error", callback(func(_ context.Context, a []any) (any, error) {
			e, ok := translate(integer(a[0]), a[1])
			if !ok {
				return jsonx.Undefined, nil
			}
			return object("status", e.Status, "body", e.Body), nil
		}),
		"events", callback(func(ctx context.Context, a []any) (any, error) {
			return outputIterator(events(iteratorBridge(ctx, asObject(a[0]), readFrame)), frameValue), nil
		}))
}
func translators() *jsonx.Object {
	return object(
		"routeAnthropicMessagesViaGeminiGenerateContent", translator(protocols.RouteAnthropicMessagesViaGeminiGenerateContent),
		"routeAnthropicMessagesViaOpenAIChatCompletions", translator(protocols.RouteAnthropicMessagesViaOpenAIChatCompletions),
		"routeAnthropicMessagesViaOpenAIResponses", translator(protocols.RouteAnthropicMessagesViaOpenAIResponses),
		"routeGeminiGenerateContentViaAnthropicMessages", translator(protocols.RouteGeminiGenerateContentViaAnthropicMessages),
		"routeGeminiGenerateContentViaOpenAIChatCompletions", translator(protocols.RouteGeminiGenerateContentViaOpenAIChatCompletions),
		"routeGeminiGenerateContentViaOpenAIResponses", translator(protocols.RouteGeminiGenerateContentViaOpenAIResponses),
		"routeOpenAIChatCompletionsViaOpenAIChatCompletions", translator(protocols.RouteOpenAIChatCompletionsViaOpenAIChatCompletions),
		"routeOpenAIChatCompletionsViaAnthropicMessages", translator(protocols.RouteOpenAIChatCompletionsViaAnthropicMessages),
		"routeOpenAIChatCompletionsViaGeminiGenerateContent", translator(protocols.RouteOpenAIChatCompletionsViaGeminiGenerateContent),
		"routeOpenAIChatCompletionsViaOpenAIResponses", translator(protocols.RouteOpenAIChatCompletionsViaOpenAIResponses),
		"routeOpenAIResponsesViaAnthropicMessages", translator(protocols.RouteOpenAIResponsesViaAnthropicMessages),
		"routeOpenAIResponsesViaGeminiGenerateContent", translator(protocols.RouteOpenAIResponsesViaGeminiGenerateContent),
		"routeOpenAIResponsesViaOpenAIChatCompletions", translator(protocols.RouteOpenAIResponsesViaOpenAIChatCompletions),
	)
}
