package images

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiimages"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	generate "github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols/geminigeneratecontent"
	chat "github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols/openaichatcompletions"
)

type ErrorTranslator func(status int, body jsonx.Value) (composition.ErrorResponse, bool)

// Trip holds the target request and both paths for translating its response.
type Trip[T any] struct {
	Target T
	Error  ErrorTranslator
	Events func(Frames) Frames
}

func composeErrorTranslator(read func(jsonx.Value) (*jsonx.Object, bool), write func(*jsonx.Object, int) composition.ErrorResponse) ErrorTranslator {
	return func(status int, body jsonx.Value) (composition.ErrorResponse, bool) {
		payload, ok := read(body)
		if !ok {
			return composition.ErrorResponse{}, false
		}
		return write(payload, status), true
	}
}

func ReadGeminiError(body jsonx.Value) (*jsonx.Object, bool) { return generate.ReadErrorBody(body) }
func ReadOpenAIError(body jsonx.Value) (*jsonx.Object, bool) { return chat.ReadErrorBody(body) }
func WriteGeminiError(payload *jsonx.Object, status int) composition.ErrorResponse {
	rpc := generate.ErrorFromIR(payload, status)
	code, _ := jsonx.ReadSafeInteger(rpc.Field("code"))
	return composition.ErrorResponse{Status: int(code), Body: jsonx.NewObject(jsonx.M("error", rpc))}
}

func WriteOpenAIError(payload *jsonx.Object, status int) composition.ErrorResponse {
	return composition.ErrorResponse{Status: status, Body: jsonx.NewObject(jsonx.M("error", chat.ErrorFromIR(payload)))}
}

var geminiToOpenAIError = composeErrorTranslator(ReadGeminiError, WriteOpenAIError)
var openAIToGeminiError = composeErrorTranslator(ReadOpenAIError, WriteGeminiError)

func ParseGeminiRequest(payload jsonx.Value) (Result[*ParsedGeminiRequest], error) {
	return captureInputError(ReadGeminiRequest(payload))
}

// ParseOpenAIEditsForGemini checks compatibility before the caller loads images.
func ParseOpenAIEditsForGemini(request *openaiimages.EditsRequest) (Result[*ParsedOpenAIRequest], error) {
	parsed, err := ReadOpenAIEditsRequest(request)
	if err == nil {
		err = CheckGeminiRequest(parsed.Request)
	}
	return captureInputError(parsed, err)
}

func routeViaGemini(parsed *ParsedOpenAIRequest, resolved []InlineImage, options OpenAIEventOptions) (Result[*Trip[*jsonx.Object]], error) {
	target, err := WriteGeminiPayload(parsed.Request, parsed.Prompt, resolved)
	if err != nil {
		return captureInputError[*Trip[*jsonx.Object]](nil, err)
	}
	options.Echo = parsed.Echo
	trip := &Trip[*jsonx.Object]{Target: target, Error: geminiToOpenAIError, Events: func(frames Frames) Frames {
		return WriteOpenAIEvents(ReadGeminiEvents(frames), options)
	}}
	return Result[*Trip[*jsonx.Object]]{Value: trip}, nil
}

func RouteOpenAIGenerationsViaGemini(payload *jsonx.Object, options RouteOptions) (Result[*Trip[*jsonx.Object]], error) {
	parsed, err := ReadOpenAIGenerationsRequest(payload)
	if err != nil {
		return captureInputError[*Trip[*jsonx.Object]](nil, err)
	}
	return routeViaGemini(parsed, nil, OpenAIEventOptions{Operation: "generate", RouteOptions: options})
}

func RouteOpenAIEditsViaGemini(parsed *ParsedOpenAIRequest, resolved []InlineImage, options RouteOptions) (Result[*Trip[*jsonx.Object]], error) {
	return routeViaGemini(parsed, resolved, OpenAIEventOptions{Operation: "edit", RouteOptions: options})
}

func routeViaOpenAI[T any](target T, modelVersion string) *Trip[T] {
	return &Trip[T]{Target: target, Error: openAIToGeminiError, Events: func(frames Frames) Frames {
		return WriteGeminiEvents(ReadOpenAIEvents(frames), modelVersion)
	}}
}

func RouteViaOpenAIGenerations(req Request, prompt, modelVersion string) *Trip[*jsonx.Object] {
	return routeViaOpenAI(WriteOpenAIGenerationsPayload(req, prompt), modelVersion)
}

func RouteViaOpenAIEdits(req Request, prompt string, files []*common.UploadedFile, modelVersion string) *Trip[*openaiimages.EditsRequest] {
	return routeViaOpenAI(WriteOpenAIEditsRequest(req, prompt, files), modelVersion)
}
