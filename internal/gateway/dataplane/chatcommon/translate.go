package chatcommon

import (
	"errors"
	"fmt"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	translation "github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type PairwiseTranslationOptions struct {
	SourceAPI, TargetAPI core.ProtocolOp
	Model                shared.Model
	Payload              *j.Object
	Scope                *p.StageScope
	Translate            composition.Translator
	RenderInputError     func(*translation.InputError) core.OperationResult
	CallTarget           func(*j.Object) (p.Record, error)
}

func TranslationOptions(services *common.GatewayServices, source, target core.ProtocolOp, model shared.Model) (composition.Options, error) {
	factory, err := SidecarCodecFactoryFor(services.Auth)
	if err != nil {
		return composition.Options{}, err
	}
	limitsValue := model.Field("limits")
	if limitsValue == nil {
		return composition.Options{}, j.TypeErrorf("Cannot read properties of null (reading 'max_output_tokens')")
	}
	if limitsValue == j.Undefined {
		return composition.Options{}, j.TypeErrorf("Cannot read properties of undefined (reading 'max_output_tokens')")
	}
	limits, _ := limitsValue.(*j.Object)
	limitValue := limits.Field("max_output_tokens")
	maxTokens := limitValue
	if number, ok := limitValue.(j.Number); ok {
		maxTokens = j.Float(number.Float64())
	}
	modelOptions, _ := model.Field("options").(*j.Object)
	thresholds, _ := modelOptions.Object("budgetToEffortThresholds")
	opts := composition.Options{
		SidecarCodec: factory.CodecFor(TranslatedAssistantTurn), FileStore: services.FileStore,
		FallbackModel: text(model, "id"), FallbackMaxOutputTokens: maxTokens, FallbackMaxOutputTokensSet: limitValue != j.Undefined,
		OmitGeminiThoughtSignatureSentinel: modelOptions.Field("geminiGenerateContentMissingThoughtSignature") == "omit",
		BudgetToEffort:                     thresholds,
		InlineChatToolMedia:                modelOptions.Field("openaiChatCompletionsToolResultMedia") == "inline",
	}
	if target == core.AnthropicMessages {
		fallback, _ := modelOptions.Object("anthropicMessagesFallbackMaxTokens")
		if raw, ok := fallback.String("value"); ok {
			if number, err := j.Parse(raw); err == nil {
				if n, valid := j.ReadSafeInteger(number); valid && n > 0 {
					opts.FallbackMaxOutputTokens = number
					opts.FallbackMaxOutputTokensSet = true
				}
			}
		}
	}
	if source == core.OpenAIChatCompletions && services.Auth != nil && services.Auth.ClientSettings != nil {
		settings := services.Auth.ClientSettings
		opts.ChatReasoningTextField = settings.OpenAIChatCompletionsReasoningTextField.Value
		opts.ChatSidecarCarrier = settings.OpenAIChatCompletionsRoundTripSidecar.Value
	}
	return opts, nil
}

func ExecutePairwiseTranslation(o PairwiseTranslationOptions) (p.Record, error) {
	services := p.ServicesOf[*common.GatewayServices](o.Scope)
	opts, err := TranslationOptions(services, o.SourceAPI, o.TargetAPI, o.Model)
	if err != nil {
		return p.Record{}, err
	}
	trip, err := o.Translate(o.Scope.Context(), o.Payload, opts)
	if input, ok := errors.AsType[*translation.InputError](err); ok {
		return p.NewRecord(core.Response.Of(o.RenderInputError(input))), nil
	}
	if err != nil {
		return p.Record{}, err
	}
	target, err := o.CallTarget(trip.Target)
	if err != nil {
		return p.Record{}, err
	}
	r := core.Response.Get(target)
	api := string(o.TargetAPI)
	if !r.OK() {
		if o.SourceAPI == o.TargetAPI {
			return target, nil
		}
		translated, err := common.TranslateUpstreamError(core.OperationErrorOf(r), common.TranslateErrorOptions{TargetAPI: api, TranslateError: trip.Error})
		if err != nil {
			return p.Record{}, err
		}
		return target.With(core.Response.Of(core.Response.Get(translated)), common.UpstreamTranslation.Of(common.UpstreamTranslation.Get(translated))), nil
	}
	stream, ok := p.AsStream[*j.Object](r.Value.Body)
	if !ok {
		return p.Record{}, fmt.Errorf("expected %s stream response", api)
	}
	identity := func(e *j.Object) *j.Object { return e }
	translated, err := common.BridgeTranslatedStream(o.Scope, stream, common.TranslateStreamOptions[*j.Object, *j.Object]{TranslateEvents: trip.Events, UnwrapTargetEvent: identity, WrapSourceEvent: identity})
	if err != nil {
		return p.Record{}, err
	}
	return target.With(core.Response.Of(core.OperationOK(r.Value.Head, translated)), common.UpstreamTranslation.Of(common.UpstreamTranslationMeta{TargetAPI: api})), nil
}

type TranslatedCountTokensOptions struct {
	TargetAPI            core.ProtocolOp
	TranslateError       func(int, any) (composition.ErrorResponse, bool)
	FallbackErrorBody    func(int, string) *j.Object
	InvalidResponseError func(string) *j.Object
	EncodeCount          func(int64) any
}

func extractTargetTokenCount(api core.ProtocolOp, body *j.Object) (int64, bool) {
	if api == core.GeminiGenerateContent {
		return j.ReadSafeInteger(body.Field("totalTokens"))
	}
	if api == core.OpenAIResponses {
		return j.ReadSafeInteger(body.Field("input_tokens"))
	}
	if n, ok := j.ReadSafeInteger(body.Field("input_tokens")); ok {
		return n, true
	}
	return j.ReadSafeInteger(body.Field("total_tokens"))
}

func ReshapeTranslatedCountTokens(target p.Record, o TranslatedCountTokensOptions) (p.Record, error) {
	r := core.Response.Get(target)
	api := string(o.TargetAPI)
	if !r.OK() {
		return common.TranslateUpstreamError(core.OperationErrorOf(r), common.TranslateErrorOptions{TargetAPI: api, TranslateError: o.TranslateError, FallbackErrorBody: o.FallbackErrorBody, FallbackEmptyMessage: new("Upstream token counting request failed.")})
	}
	body, _ := r.Value.Body.(*j.Object)
	if r.Value.Body == nil || r.Value.Body == j.Undefined || r.Value.Body == (*j.Object)(nil) {
		key := "input_tokens"
		if o.TargetAPI == core.GeminiGenerateContent {
			key = "totalTokens"
		}
		value := "null"
		if r.Value.Body == j.Undefined {
			value = "undefined"
		}
		return p.Record{}, j.TypeErrorf("Cannot destructure property '%s' of 'body' as it is %s.", key, value)
	}
	count, ok := extractTargetTokenCount(o.TargetAPI, body)
	var response core.OperationResult
	if !ok {
		response = core.ProtocolErrorResult(502, o.InvalidResponseError("Invalid upstream token counting response."), r.Value.Head.Headers)
	} else {
		response = core.OperationOK(r.Value.Head, o.EncodeCount(count))
	}
	return p.NewRecord(core.Response.Of(response), common.UpstreamTranslation.Of(common.UpstreamTranslationMeta{TargetAPI: api})), nil
}
