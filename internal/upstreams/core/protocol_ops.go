package core

import (
	"context"
	"errors"
	"iter"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/anthropicmessages"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/geminigeneratecontent"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiaudio"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaichatcompletions"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaicompletions"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiimages"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

// ProtocolOp is an operation of a wire protocol. The body of its
// [OperationResponse] is, depending on what the upstream returns:
//
//	OpenAIResponses                      Stream[*jsonx.Object]
//	OpenAIChatCompletions                Stream[*jsonx.Object]
//	AnthropicMessages                    Stream[*jsonx.Object]
//	GeminiGenerateContent                Stream[*jsonx.Object]
//	OpenAICompletions                    Stream[*jsonx.Object] or *jsonx.Object
//	OpenAIImagesGenerations, ...Edits    Stream[openaiimages.StreamItem] or *jsonx.Object
//	OpenAIAudioSpeech                    Stream[openaiaudio.SpeechItem]
//	OpenAIAudioTranscriptions            Stream[openaiaudio.StreamItem] or common.BufferedHTTPBody
//	AlphaSearch                          common.BufferedHTTPBody
//	...CountTokens, OpenAIEmbeddings     *jsonx.Object
//	Rerank, Decision                     the results of ParseRerankResponse and ParseDecisionResponse
type ProtocolOp string

const (
	OpenAIChatCompletions            ProtocolOp = "openaiChatCompletions"
	OpenAIResponses                  ProtocolOp = "openaiResponses"
	OpenAIResponsesInputTokens       ProtocolOp = "openaiResponsesInputTokens"
	AnthropicMessages                ProtocolOp = "anthropicMessages"
	AnthropicMessagesCountTokens     ProtocolOp = "anthropicMessagesCountTokens"
	GeminiGenerateContent            ProtocolOp = "geminiGenerateContent"
	GeminiGenerateContentCountTokens ProtocolOp = "geminiGenerateContentCountTokens"
	OpenAICompletions                ProtocolOp = "openaiCompletions"
	OpenAIEmbeddings                 ProtocolOp = "openaiEmbeddings"
	OpenAIImagesGenerations          ProtocolOp = "openaiImagesGenerations"
	OpenAIImagesEdits                ProtocolOp = "openaiImagesEdits"
	OpenAIAudioTranscriptions        ProtocolOp = "openaiAudioTranscriptions"
	OpenAIAudioSpeech                ProtocolOp = "openaiAudioSpeech"
	Rerank                           ProtocolOp = "rerank"
	Decision                         ProtocolOp = "decision"
	AlphaSearch                      ProtocolOp = "alphaSearch"
)

// ProtocolOps lists the operations.
var ProtocolOps = []ProtocolOp{
	OpenAIChatCompletions, OpenAIResponses, OpenAIResponsesInputTokens, AnthropicMessages, AnthropicMessagesCountTokens, GeminiGenerateContent,
	GeminiGenerateContentCountTokens, OpenAICompletions, OpenAIEmbeddings, OpenAIImagesGenerations, OpenAIImagesEdits,
	OpenAIAudioSpeech, OpenAIAudioTranscriptions, Rerank, Decision, AlphaSearch,
}

// Slug returns the name of the operation in the names of stages and pipelines.
func (op ProtocolOp) Slug() string { return protocolOps[op].slug }

// Space returns the vocabulary of the operation: Payload, Response and the keys
// that only its requests have.
func (op ProtocolOp) Space() *pipeline.Space { return protocolOps[op].space }

// protocolOp says how to interpret the responses to an operation. Functions are
// nil for what the operation does not support.
type protocolOp struct {
	slug   string
	space  *pipeline.Space
	stream *StreamDecoder // successful event streams
	scalar scalarDecoder  // other successful responses
	error  func(common.BufferedHTTPBody) (*jsonx.Object, bool)
}

// DecodeRequest is the request to which a response is decoded.
type DecodeRequest struct {
	Record  pipeline.Record // Original input for custom stream decoders.
	Model   shared.Model
	Payload any
}

// scalarDecoder decodes a complete body. A failure of the upstream is part of the
// result.
type scalarDecoder func(req DecodeRequest, head ResponseHead, body common.BufferedHTTPBody) (OperationResult, error)

var protocolOps = map[ProtocolOp]protocolOp{
	OpenAIChatCompletions: {
		slug: "openai-chat-completions", stream: NewStreamDecoder(decodeChatCompletions), error: common.DecodeOpenAIError,
	},
	OpenAIResponses: {
		slug: "openai-responses", stream: plainStreamDecoder(openairesponses.DecodeStream), error: openairesponses.DecodeError,
	},
	OpenAIResponsesInputTokens: {slug: "openai-responses-input-tokens", scalar: decodeObject, error: openairesponses.DecodeError},
	AnthropicMessages: {
		slug: "anthropic-messages", error: anthropicmessages.DecodeError,
		stream: plainStreamDecoder(func(ctx context.Context, frames iter.Seq2[common.SSEFrame, error]) iter.Seq2[*jsonx.Object, error] {
			return anthropicmessages.DecodeStream(ctx, frames, nil)
		}),
	},
	AnthropicMessagesCountTokens: {
		slug: "anthropic-messages-count-tokens", scalar: decodeObject, error: anthropicmessages.DecodeError,
	},
	GeminiGenerateContent: {
		slug: "gemini-generate-content", stream: plainStreamDecoder(geminigeneratecontent.DecodeStream), error: geminigeneratecontent.DecodeError,
	},
	GeminiGenerateContentCountTokens: {
		slug: "gemini-generate-content-count-tokens", scalar: decodeObject, error: geminigeneratecontent.DecodeError,
	},
	OpenAICompletions: {
		slug: "openai-completions", stream: plainStreamDecoder(openaicompletions.DecodeStream), scalar: decodeObject, error: common.DecodeOpenAIError,
	},
	OpenAIEmbeddings: {
		slug: "openai-embeddings", scalar: decodeObject, error: common.DecodeOpenAIError,
	},
	OpenAIImagesGenerations: {
		slug: "openai-images-generations", stream: plainStreamDecoder(openaiimages.DecodeStream), scalar: decodeObject, error: common.DecodeOpenAIError,
	},
	OpenAIImagesEdits: {
		slug: "openai-images-edits", stream: plainStreamDecoder(openaiimages.DecodeStream), scalar: decodeObject, error: common.DecodeOpenAIError,
	},
	OpenAIAudioTranscriptions: {
		slug: "openai-audio-transcriptions", stream: plainStreamDecoder(openaiaudio.DecodeStream), scalar: passBody, error: common.DecodeOpenAIError,
	},
	OpenAIAudioSpeech: {slug: "openai-audio-speech", stream: plainStreamDecoder(openaiaudio.DecodeSpeechStream), error: common.DecodeOpenAIError},
	Rerank:            {slug: "rerank", scalar: decodeRerank},
	Decision:          {slug: "decision", scalar: decodeDecision},
	AlphaSearch:       {slug: "alpha-search", scalar: passBody, error: common.DecodeOpenAIError},
}

func init() {
	for op, spec := range protocolOps {
		spec.space = pipeline.DefineSpace()
		protocolOps[op] = spec
	}
}

// StreamDecoder turns the event stream of a response into the stream of an
// operation.
type StreamDecoder struct {
	start func(req DecodeRequest, head ResponseHead) func(scope *pipeline.StageScope, source pipeline.Stream[common.SSEFrame]) (any, error)
}

// NewStreamDecoder returns a decoder with items of type T. start is called while
// the request is still at hand; the function that it returns decodes the stream
// later and must not hold on to the payload, which can be large. That function
// yields a [*common.StreamError] for a failure of the upstream.
func NewStreamDecoder[T any](start func(req DecodeRequest, head ResponseHead) func(context.Context, iter.Seq2[common.SSEFrame, error]) iter.Seq2[T, error]) *StreamDecoder {
	return &StreamDecoder{func(req DecodeRequest, head ResponseHead) func(*pipeline.StageScope, pipeline.Stream[common.SSEFrame]) (any, error) {
		decode := start(req, head)
		return func(scope *pipeline.StageScope, source pipeline.Stream[common.SSEFrame]) (any, error) {
			return decodeStream(scope, source, decode)
		}
	}}
}

func plainStreamDecoder[T any](decode func(context.Context, iter.Seq2[common.SSEFrame, error]) iter.Seq2[T, error]) *StreamDecoder {
	return NewStreamDecoder(func(DecodeRequest, ResponseHead) func(context.Context, iter.Seq2[common.SSEFrame, error]) iter.Seq2[T, error] {
		return decode
	})
}

func decodeChatCompletions(req DecodeRequest, _ ResponseHead) func(context.Context, iter.Seq2[common.SSEFrame, error]) iter.Seq2[*jsonx.Object, error] {
	expectedChoices := 1
	if n, ok := jsonx.ReadSafeInteger(req.Payload.(*jsonx.Object).Field("n")); ok {
		expectedChoices = int(n)
	}
	return func(ctx context.Context, frames iter.Seq2[common.SSEFrame, error]) iter.Seq2[*jsonx.Object, error] {
		return openaichatcompletions.DecodeStream(ctx, frames, expectedChoices)
	}
}

func decodeObject(_ DecodeRequest, head ResponseHead, body common.BufferedHTTPBody) (OperationResult, error) {
	object, err := DecodeJSONObject(body, head)
	if _, ok := err.(*ContractError); ok {
		return TransportErrorResult(err, &head), nil
	}
	if err != nil {
		return OperationResult{}, err
	}
	return OperationOK(head, object), nil
}

func passBody(_ DecodeRequest, head ResponseHead, body common.BufferedHTTPBody) (OperationResult, error) {
	return OperationOK(head, body), nil
}

func decodeDecision(req DecodeRequest, head ResponseHead, body common.BufferedHTTPBody) (OperationResult, error) {
	target, err := shared.RequireDecisionTarget(req.Model)
	if err != nil {
		return OperationResult{}, err
	}
	if body.Kind != common.BodyJSON {
		return invalidBody(head, body, errors.New("Decision response body must be valid JSON"), nil)
	}
	object, ok := body.Value.(*jsonx.Object)
	if !ok {
		return invalidBody(head, body, errors.New("Decision response body must be an object"), nil)
	}
	decoded, err := ParseDecisionResponse(target.Protocol, object)
	if err != nil {
		return invalidBody(head, body, err, err)
	}
	if input, cached, cacheWrite := decoded.InputUsage(); input != jsonx.Undefined {
		if _, err := common.SplitInclusiveInputTokens(input, cached, cacheWrite); err != nil {
			return invalidBody(head, body, err, err)
		}
	}
	return OperationOK(head, decoded), nil
}

func decodeRerank(req DecodeRequest, head ResponseHead, body common.BufferedHTTPBody) (OperationResult, error) {
	target, err := shared.RequireRerankTarget(req.Model)
	if err != nil {
		return OperationResult{}, err
	}
	if body.Kind != common.BodyJSON {
		return invalidBody(head, body, errors.New("Rerank response body must be valid JSON"), nil)
	}
	decoded, err := ParseRerankResponse(target.Protocol, body.Value)
	if err != nil {
		return invalidBody(head, body, err, err)
	}
	return OperationOK(head, decoded), nil
}

// invalidBody reports a body that violates the protocol with the text of problem.
func invalidBody(head ResponseHead, body common.BufferedHTTPBody, problem, cause error) (OperationResult, error) {
	return contractFailure(head, problem.Error(), FormatBodySnippet(body, SnippetChars), cause)
}

func contractFailure(head ResponseHead, message, snippet string, cause error) (OperationResult, error) {
	contentType, err := head.contentType()
	if err != nil {
		return OperationResult{}, err
	}
	return invalidResponse(head, contentType, message, snippet, cause), nil
}

func invalidResponse(head ResponseHead, contentType *string, message, snippet string, cause error) OperationResult {
	return TransportErrorResult(&ContractError{
		Message: message, Status: head.Status, ContentType: contentType, BodySnippet: snippet, Headers: head.Headers, Cause: cause,
	}, &head)
}

// DecodeProtocolErrorBody interprets the body of an unsuccessful response.
func DecodeProtocolErrorBody(op ProtocolOp, head ResponseHead, body common.BufferedHTTPBody) OperationResult {
	if decode := protocolOps[op].error; decode != nil {
		if object, ok := decode(body); ok {
			return ProtocolErrorResult(head.Status, object, head.Headers)
		}
	}
	return RawErrorResult(head, body)
}
