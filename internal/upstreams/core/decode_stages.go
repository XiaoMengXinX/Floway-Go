package core

import (
	"context"
	"errors"
	"iter"
	"strconv"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiaudio"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
)

const (
	eventStreamSnippet = "<event-stream>"
	eventStreamType    = "text/event-stream"
)

// DecodeResponseOptions customizes [NewDecodeProtocolResponseStage].
type DecodeResponseOptions struct {
	Name    string         // the default names the operation
	NameSet bool           // Keep an explicitly empty name.
	Stream  *StreamDecoder // replaces that of the operation
}

// NewDecodeProtocolResponseStage returns a stage that interprets the response to
// any operation but OpenAIResponses. How the response is decoded depends on what
// the upstream returns, not on what the request asks for.
func NewDecodeProtocolResponseStage(op ProtocolOp, options DecodeResponseOptions) *pipeline.Step {
	return pipeline.MustStep(decodeProtocolDef(op, options))
}

func decodeProtocolDef(op ProtocolOp, options DecodeResponseOptions) pipeline.StepDef {
	spec := protocolOps[op]
	if options.Stream != nil {
		spec.stream = options.Stream
	}
	return decodeStageDef(op, options.Name, options.NameSet, nil, func(_ context.Context, scope *pipeline.StepScope, req pipeline.Record, framed FramedResponse) (OperationResult, error) {
		request := DecodeRequest{RequestModel.Get(req), Payload.Get(req)}
		if op == OpenAIAudioSpeech && framed.Events == nil {
			ct, err := framed.Head.contentType()
			if err != nil {
				return OperationResult{}, err
			}
			if ct == nil || !common.IsEventStreamMediaType(*ct) {
				body, err := speechBytes(&scope.StageScope, framed.Bytes)
				return OperationOK(framed.Head, body), err
			}
		}
		switch {
		case framed.Events != nil && spec.stream == nil:
			return rejectEventStream(scope, framed, `for non-SSE operation "`+string(op)+`"`)
		case framed.Events != nil || spec.scalar == nil:
			return decodeStreamOnly(op, spec.stream, scope, request, framed)
		}
		if framed.Body.Kind == common.BodyNone && spec.stream != nil {
			ct, err := framed.Head.contentType()
			if err != nil {
				return OperationResult{}, err
			}
			if ct != nil && common.IsEventStreamMediaType(*ct) {
				return emptyStreamFailure(framed.Head, ct), nil
			}
		}
		return spec.scalar(request, framed.Head, framed.Body)
	})
}

func speechBytes(scope *pipeline.StageScope, raw *pipeline.Stream[[]byte]) (pipeline.Stream[openaiaudio.SpeechItem], error) {
	if raw == nil {
		return pipeline.NewStream(scope, pipeline.StreamOptions{}, func(context.Context, *pipeline.StageScope, pipeline.Yield[openaiaudio.SpeechItem]) error { return nil })
	}
	return pipeline.TransformStream(scope, *raw, func(chunk []byte, out *pipeline.Emitter[openaiaudio.SpeechItem]) error {
		if len(chunk) != 0 {
			out.Emit(openaiaudio.SpeechItem{Bytes: chunk})
		}
		return nil
	})
}

// DecodeOpenAIResponsesOptions customizes [NewDecodeOpenAIResponsesStage].
type DecodeOpenAIResponsesOptions struct {
	Name    string
	NameSet bool // Keep an explicitly empty name.
	// Compact, if set, decodes the response to a compaction. The payload has no
	// LazyText. A failure of the upstream is returned as an [*OperationError].
	Compact func(body common.BufferedHTTPBody, req DecodeRequest, head ResponseHead) (jsonx.Value, error)
}

// NewDecodeOpenAIResponsesStage returns a stage that interprets the response to
// OpenAIResponses. A compaction becomes a stream of events, too.
func NewDecodeOpenAIResponsesStage(options DecodeOpenAIResponsesOptions) *pipeline.Step {
	return pipeline.MustStep(decodeResponsesDef(options))
}

func decodeResponsesDef(options DecodeOpenAIResponsesOptions) pipeline.StepDef {
	return decodeStageDef(OpenAIResponses, options.Name, options.NameSet, pipeline.Spec{Action.Required()},
		func(ctx context.Context, scope *pipeline.StepScope, req pipeline.Record, framed FramedResponse) (OperationResult, error) {
			request := DecodeRequest{RequestModel.Get(req), Payload.Get(req)}
			if Action.Get(req) != ActionCompact {
				return decodeStreamOnly(OpenAIResponses, protocolOps[OpenAIResponses].stream, scope, request, framed)
			}
			if framed.Events != nil {
				return rejectEventStream(scope, framed, "for OpenAI Responses compaction")
			}
			compaction, err := decodeCompaction(ctx, scope, options, request, framed)
			var failure *OperationError
			if errors.As(err, &failure) {
				return failed(failure), nil
			}
			if err != nil {
				return OperationResult{}, err
			}
			body, err := pipeline.NewStream(&scope.StageScope, pipeline.StreamOptions{},
				func(ctx context.Context, _ *pipeline.StageScope, yield pipeline.Yield[*jsonx.Object]) error {
					if ctx.Err() != nil {
						return nil
					}
					events, err := openairesponses.CompactionToEvents(compaction)
					if err != nil {
						return err
					}
					for _, event := range events {
						if ctx.Err() != nil {
							break
						}
						yield.Ok(event)
					}
					return nil
				})
			return OperationOK(framed.Head, body), err
		})
}

func decodeCompaction(ctx context.Context, scope *pipeline.StepScope, options DecodeOpenAIResponsesOptions, req DecodeRequest, framed FramedResponse) (jsonx.Value, error) {
	if options.Compact == nil {
		result, err := decodeObject(req, framed.Head, framed.Body)
		if err != nil {
			return nil, err
		}
		return result.Value.Body, result.Err
	}
	payload, err := jsonx.UnspillAll(ctx, req.Payload, ServicesOf(scope).FileStore, nil)
	if err != nil {
		return nil, err
	}
	return options.Compact(framed.Body, DecodeRequest{req.Model, payload}, framed.Head)
}

// decodeStageDef returns a stage that handles failures itself and leaves
// successful responses to decode.
func decodeStageDef(
	op ProtocolOp, name string, nameSet bool, needs pipeline.Spec,
	decode func(ctx context.Context, scope *pipeline.StepScope, req pipeline.Record, framed FramedResponse) (OperationResult, error),
) pipeline.StepDef {
	return pipeline.StepDef{
		Name:    stageName(name, nameSet, op, "decode-protocol-response"),
		Request: pipeline.Edge{Needs: pipeline.Spec{RequestModel.Required(), Payload.Required()}.With(needs...)},
		Response: pipeline.Edge{
			Needs:    pipeline.Spec{OutboundHTTPFramed.Required()},
			Provides: pipeline.Spec{Response.Required()},
			Consumes: pipeline.Keys{OutboundHTTPFramed},
		},
		Execute: func(ctx context.Context, req pipeline.Record, scope *pipeline.StepScope) (pipeline.Record, error) {
			res, err := scope.Next(req).Wait()
			if err != nil {
				return pipeline.Record{}, err
			}
			result, ok := decodeFailure(op, OutboundHTTPFramed.Get(res))
			if !ok {
				if result, err = decode(ctx, scope, req, OutboundHTTPFramed.Get(res).Value); err != nil {
					return pipeline.Record{}, err
				}
			}
			return res.Without(OutboundHTTPFramed).With(Response.Of(result)), nil
		},
	}
}

// decodeFailure returns ok=false for a successful response.
func decodeFailure(op ProtocolOp, framed pipeline.Result[FramedResponse]) (result OperationResult, ok bool) {
	var failure *TransportFailure
	response := framed.Value
	switch {
	case errors.As(framed.Err, &failure):
		return failed(OperationErrorFrom(failure, nil)), true
	case response.Failure != nil:
		return failed(OperationErrorFrom(response.Failure, &response.Head)), true
	case !response.Head.successful():
		return DecodeProtocolErrorBody(op, response.Head, response.Body), true
	}
	return OperationResult{}, false
}

// decodeStreamOnly decodes a response that has to be an event stream.
func decodeStreamOnly(op ProtocolOp, decoder *StreamDecoder, scope *pipeline.StepScope, req DecodeRequest, framed FramedResponse) (OperationResult, error) {
	head := framed.Head
	if framed.Events != nil {
		body, err := decoder.start(req, head)(&scope.StageScope, *framed.Events)
		return OperationOK(head, body), err
	}
	declared, err := head.contentType()
	if err != nil {
		return OperationResult{}, err
	}
	contentType := "unknown"
	if declared != nil {
		if framed.Body.Kind == common.BodyNone && common.IsEventStreamMediaType(*declared) {
			return emptyStreamFailure(head, declared), nil
		}
		contentType = *declared
	}
	snippet := FormatBodySnippet(framed.Body, SnippetChars)
	return invalidResponse(head, declared, "Upstream returned "+strconv.Itoa(head.Status)+` with content-type "`+contentType+
		`" instead of `+eventStreamType+` for streaming operation "`+string(op)+`". Body: `+snippet, snippet, nil), nil
}

func emptyStreamFailure(head ResponseHead, contentType *string) OperationResult {
	return invalidResponse(head, contentType, "Upstream returned "+strconv.Itoa(head.Status)+" "+eventStreamType+" with empty body", emptySnippet, nil)
}

// rejectEventStream reports an event stream where none is possible.
func rejectEventStream(scope *pipeline.StepScope, framed FramedResponse, where string) (OperationResult, error) {
	if err := scope.Discard(*framed.Events); err != nil {
		return OperationResult{}, err
	}
	return contractFailure(framed.Head, "Upstream returned "+strconv.Itoa(framed.Head.Status)+" "+eventStreamType+" "+where, eventStreamSnippet, nil)
}

// decodeStream returns the stream of what decode makes of source.
func decodeStream[T any](
	scope *pipeline.StageScope, source pipeline.Stream[common.SSEFrame],
	decode func(context.Context, iter.Seq2[common.SSEFrame, error]) iter.Seq2[T, error],
) (pipeline.Stream[T], error) {
	return pipeline.NewStream(scope, pipeline.StreamOptions{MoveResources: []pipeline.Resource{source}},
		func(ctx context.Context, scope *pipeline.StageScope, yield pipeline.Yield[T]) (err error) {
			reader, err := source.Open(scope)
			if err != nil {
				return err
			}
			defer discardReader(reader, &err)
			frames := func(yield func(common.SSEFrame, error) bool) {
				for frame, err := range itemValues(reader) {
					if !yield(frame, asStreamError(err)) {
						return
					}
				}
			}
			return yieldDecoded(yield, decode(ctx, frames))
		})
}

// yieldDecoded delivers events up to the first error, which becomes a failed item
// if it is the fault of the upstream.
func yieldDecoded[T any](yield pipeline.Yield[T], events iter.Seq2[T, error]) error {
	for event, err := range events {
		var failure *common.StreamError
		switch {
		case errors.As(err, &failure):
			yield.Err(failure)
			return nil
		case err != nil:
			return err
		}
		yield.Ok(event)
	}
	return nil
}

// asStreamError converts the error of a failed item. Others are returned as they
// are.
func asStreamError(err error) error {
	var item *itemFailure
	var failure *TransportFailure
	if !errors.As(err, &item) || !errors.As(item.err, &failure) {
		return err
	}
	if failure.Kind == FailureAborted {
		return &common.StreamError{Kind: common.StreamAborted, Cause: failure.Cause}
	}
	return common.TransportStreamError(failure)
}
