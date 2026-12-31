package core

import (
	"context"
	"errors"
	"io"
	"iter"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

// AttachAnthropicBetaHeaderStage replaces the anthropic-beta header by the
// features of the request.
var AttachAnthropicBetaHeaderStage = pipeline.MustStep(attachAnthropicBetaHeaderStageDef)

var attachAnthropicBetaHeaderStageDef = pipeline.StepDef{
	Name: "upstream:attach-anthropic-beta-header",
	Request: pipeline.Edge{
		Needs:    pipeline.Spec{AnthropicBeta.Required(), OutboundHTTPHeaders.Required()},
		Provides: pipeline.Spec{OutboundHTTPHeaders.Required()},
	},
	Execute: func(_ context.Context, req pipeline.Record, scope *pipeline.StepScope) (pipeline.Record, error) {
		headers := OutboundHTTPHeaders.Get(req)
		if features := AnthropicBeta.Get(req); len(features) > 0 {
			headers = headers.With(pipeline.Plain("anthropic-beta", strings.Join(features, ",")))
		} else {
			headers = headers.Without("anthropic-beta")
		}
		return scope.Next(req.With(OutboundHTTPHeaders.Of(headers))).Wait()
	},
}

// BuildInput is what a request to an upstream is built from.
type BuildInput struct {
	Upstream *shared.UpstreamSnapshot
	Model    shared.Model
	Payload  any
	Headers  pipeline.Headers // the outbound headers so far
	Action   ResponsesAction  // OpenAI Responses only
	// Extra holds the keys that the options declare as needed, as far as the
	// request has them.
	Extra pipeline.Record
}

// BuildHTTPRequestOptions customizes [NewBuildHTTPRequestStage].
type BuildHTTPRequestOptions struct {
	Name     string        // the default names the operation
	NameSet  bool          // Keep an explicitly empty name.
	Needs    pipeline.Spec // more keys for Build
	Consumes pipeline.Keys // keys that later stages do not see
	// Build returns the request. Its headers are sent as they are, apart from the
	// content type that the body can imply.
	Build func(BuildInput) (HTTPRequest, error)
}

// NewBuildHTTPRequestStage returns a stage that turns the payload of an operation
// into an HTTP request.
func NewBuildHTTPRequestStage(op ProtocolOp, options BuildHTTPRequestOptions) *pipeline.Step {
	return pipeline.MustStep(buildHTTPDef(op, options))
}

func buildHTTPDef(op ProtocolOp, options BuildHTTPRequestOptions) pipeline.StepDef {
	needs := UpstreamRequest.With(OutboundHTTPHeaders.Optional())
	if op == OpenAIResponses {
		needs = needs.With(Action.Required())
	}
	return pipeline.StepDef{
		Name: stageName(options.Name, options.NameSet, op, "build-http-request"),
		Request: pipeline.Edge{
			Needs: needs.With(options.Needs...),
			Provides: pipeline.Spec{
				OutboundHTTPURL.Required(), OutboundHTTPMethod.Required(), OutboundHTTPHeaders.Required(), OutboundHTTPBody.Required(),
			},
			Consumes: options.Consumes,
		},
		Execute: func(_ context.Context, req pipeline.Record, scope *pipeline.StepScope) (pipeline.Record, error) {
			input := BuildInput{
				Upstream: Upstream.Get(req), Model: RequestModel.Get(req), Payload: Payload.Get(req), Extra: req.Project(options.Needs),
			}
			input.Headers, _ = OutboundHTTPHeaders.Lookup(req)
			if op == OpenAIResponses {
				input.Action = Action.Get(req)
			}
			built, err := options.Build(input)
			if err != nil {
				return pipeline.Record{}, err
			}
			return scope.Next(req.With(
				OutboundHTTPURL.Of(built.URL), OutboundHTTPMethod.Of(built.Method),
				OutboundHTTPHeaders.Of(built.Headers), OutboundHTTPBody.Of(built.Body),
			).Without(options.Consumes...)).Wait()
		},
	}
}

func stageName(name string, set bool, op ProtocolOp, suffix string) string {
	if set || name != "" {
		return name
	}
	return "upstream:" + op.Slug() + ":" + suffix
}

// SendHTTPStage performs the exchange.
var SendHTTPStage = pipeline.MustTerminal(sendHTTPStageDef)

var sendHTTPStageDef = pipeline.TerminalDef{
	Name: "upstream:send-http",
	Request: pipeline.Spec{
		OutboundHTTPURL.Required(), OutboundHTTPMethod.Required(), OutboundHTTPHeaders.Required(), OutboundHTTPBody.Required(),
		Upstream.Required(),
	},
	Response: pipeline.Spec{OutboundHTTPRaw.Required(), DialStartedAt.Optional()},
	Execute: func(ctx context.Context, req pipeline.Record, scope *pipeline.StageScope) (pipeline.Record, error) {
		if ctx.Err() != nil {
			return pipeline.NewRecord(OutboundHTTPRaw.Of(pipeline.Err[RawResponse](AbortedFailure(ctx, nil)))), nil
		}
		services := ServicesOf(scope)
		retention := services.AttemptRetention
		upstream := Upstream.Get(req)
		if retention != nil {
			retention.Arm()
		}
		sent, err := SendHTTP(ctx, upstream.ID, HTTPRequest{
			URL: OutboundHTTPURL.Get(req), Method: OutboundHTTPMethod.Get(req),
			Headers: OutboundHTTPHeaders.Get(req), Body: OutboundHTTPBody.Get(req),
		}, SendOptions{Fetcher: services.Fetcher(upstream), Capture: services.Capture, Store: services.FileStore})
		if err != nil {
			return pipeline.Record{}, err
		}
		var res pipeline.Record
		if !sent.DialStartedAt.IsZero() {
			res = res.With(DialStartedAt.Of(sent.DialStartedAt))
		}
		if sent.Failure != nil {
			if retention != nil {
				retention.Disarm()
			}
			return res.With(OutboundHTTPRaw.Of(pipeline.Err[RawResponse](sent.Failure))), nil
		}
		raw := RawResponse{Head: sent.Head}
		if sent.Head.successful() {
			retention = nil
		}
		if sent.Body == nil {
			sent.Recorder.Finish()
			if retention != nil {
				retention.Disarm()
			}
		} else {
			raw.stopBody = new(atomic.Bool)
			body, err := responseBodyStream(ctx, scope, sent, retention, raw.stopBody)
			if err != nil {
				return pipeline.Record{}, err
			}
			raw.Body = &body
		}
		return res.With(OutboundHTTPRaw.Of(pipeline.OkCarrying(raw))), nil
	},
}

func responseBodyStream(ctx context.Context, scope *pipeline.StageScope, sent SendResult, retention AttemptRetention, stopBody *atomic.Bool) (pipeline.Stream[[]byte], error) {
	body, recorder := sent.Body, sent.Recorder
	return pipeline.NewStream(scope, pipeline.StreamOptions{
		OnDisposeUnopened: func() func() error {
			recorder.Cancel(abortCause(ctx))
			if retention != nil {
				retention.Disarm()
			}
			return func() error { body.Close(); return nil }
		},
	}, func(ctx context.Context, producer *pipeline.StageScope, yield pipeline.Yield[[]byte]) error {
		if retention != nil {
			defer retention.Disarm()
		}
		// Closing the body ends a Read in progress, possibly like the regular end.
		closed := make(chan struct{})
		stop := context.AfterFunc(ctx, func() {
			body.Close()
			close(closed)
		})
		defer func() {
			if stop() {
				body.Close()
			} else {
				<-closed
			}
		}()
		aborted := func() {
			failure := AbortedFailure(ctx, nil)
			recorder.Cancel(failure.Cause)
			yield.Err(failure)
		}
		if ctx.Err() != nil {
			aborted()
			return nil
		}
		var buffer chunkBuffer
		if _, uncaptured := recorder.(discardRecorder); uncaptured && sent.Head.successful() {
			ct, _, err := sent.Head.Headers.Get("content-type")
			buffer.small = err == nil && common.IsEventStreamMediaType(ct)
		}
		for {
			chunk, err := buffer.read(body)
			switch {
			case ctx.Err() != nil:
				aborted()
				return nil
			case len(chunk) > 0:
				recorder.RecordChunk(chunk)
				yield.Ok(chunk)
				// A consumer can release its call after accepting the final chunk.
				// The transport has already reached EOF in that case.
				if ctx.Err() != nil && (err != io.EOF || producer.HostAborted()) {
					aborted()
					return nil
				}
				// Discard resumes the suspended producer. A bounded diagnostic
				// already has its prefix; don't drain the remaining HTTP body.
				if stopBody.Load() && err != io.EOF {
					recorder.Cancel(nil)
					return nil
				}
			}
			switch {
			case err == io.EOF:
				recorder.Finish()
				return nil
			case err != nil && ctx.Err() == nil:
				recorder.Fail(err)
				yield.Err(&TransportFailure{Kind: FailureTransport, Cause: thrownAsError(err)})
				return nil
			}
		}
	})
}

// Keep the same Read boundaries across short reads, even though the scratch
// block can be reused as soon as Read returns.
type chunkBuffer struct {
	remaining int
	small     bool
}

const (
	chunkBlockBytes = 32768
	chunkMinBytes   = 4096
)

var chunkBlocks = sync.Pool{New: func() any { return new([chunkBlockBytes]byte) }}

var eventBlocks = sync.Pool{New: func() any { return new([chunkMinBytes]byte) }}

func (b *chunkBuffer) read(source io.Reader) ([]byte, error) {
	// Idle event streams spend most of their time in Read. Switch to the
	// normal block size when the upstream fills an entire small block.
	if b.small {
		block := eventBlocks.Get().(*[chunkMinBytes]byte)
		n, err := source.Read(block[:])
		if n == len(block) {
			b.small = false
			return block[:], err
		}
		chunk := make([]byte, n)
		copy(chunk, block[:n])
		eventBlocks.Put(block)
		return chunk, err
	}
	if b.remaining < chunkMinBytes {
		b.remaining = chunkBlockBytes
	}
	block := chunkBlocks.Get().(*[chunkBlockBytes]byte)
	n, err := source.Read(block[:b.remaining:b.remaining])
	b.remaining -= n
	// Stream consumers may retain chunks indefinitely. Transfer a full block
	// directly and give shorter chunks their own storage.
	if n == len(block) {
		return block[:], err
	}
	chunk := make([]byte, n)
	copy(chunk, block[:n])
	chunkBlocks.Put(block)
	return chunk, err
}

// ReadHTTPResponseStage reads the body of a response, except that a successful
// event stream is passed on as a stream of its events.
var ReadHTTPResponseStage = pipeline.MustStep(readHTTPResponseStageDef)
var readSpeechHTTPResponseStage = pipeline.MustStep(newReadHTTPResponseStageDef(true, false, false))

var readBoundedHTTPResponseStage = pipeline.MustStep(newReadHTTPResponseStageDef(false, true, false))
var readResponsesHTTPResponseStage = pipeline.MustStep(newReadHTTPResponseStageDef(false, true, true))

// ReadHTTPResponseStageFor keeps successful binary audio lazy and limits the
// diagnostic body for successful non-SSE replies to streaming-only operations.
func ReadHTTPResponseStageFor(op ProtocolOp) *pipeline.Step {
	switch op {
	case OpenAIAudioSpeech:
		return readSpeechHTTPResponseStage
	case OpenAIResponses:
		return readResponsesHTTPResponseStage
	case OpenAIChatCompletions, AnthropicMessages, GeminiGenerateContent:
		return readBoundedHTTPResponseStage
	}
	return ReadHTTPResponseStage
}

var readHTTPResponseStageDef = newReadHTTPResponseStageDef(false, false, false)

func newReadHTTPResponseStageDef(streamBytes, bounded, compactAware bool) pipeline.StepDef {
	def := pipeline.StepDef{
		Name: "upstream:read-http-response",
		Response: pipeline.Edge{
			Needs:    pipeline.Spec{OutboundHTTPRaw.Required()},
			Provides: pipeline.Spec{OutboundHTTPFramed.Required()},
			Consumes: pipeline.Keys{OutboundHTTPRaw},
		},
		Execute: func(_ context.Context, req pipeline.Record, scope *pipeline.StepScope) (pipeline.Record, error) {
			res, err := scope.Next(req).Wait()
			if err != nil {
				return pipeline.Record{}, err
			}
			raw := OutboundHTTPRaw.Get(res)
			res = res.Without(OutboundHTTPRaw)
			if raw.Err != nil {
				return res.With(OutboundHTTPFramed.Of(pipeline.Err[FramedResponse](raw.Err))), nil
			}
			limit := bounded && (!compactAware || Action.Get(req) != ActionCompact)
			framed, err := frameHTTPResponseLimited(&scope.StageScope, raw.Value, streamBytes, limit)
			if err != nil {
				return pipeline.Record{}, err
			}
			return res.With(OutboundHTTPFramed.Of(pipeline.OkCarrying(framed))), nil
		},
	}
	if compactAware {
		def.Request.Needs = pipeline.Spec{Action.Required()}
	}
	return def
}

func discardReader[T any](reader *pipeline.Reader[T], result *error) {
	if err := reader.Discard(); err != nil {
		*result = err
	}
}

func frameResponse(scope *pipeline.StageScope, raw RawResponse) (FramedResponse, error) {
	return frameHTTPResponse(scope, raw, false)
}

func frameHTTPResponse(scope *pipeline.StageScope, raw RawResponse, streamBytes bool) (framed FramedResponse, err error) {
	return frameHTTPResponseLimited(scope, raw, streamBytes, false)
}

func frameHTTPResponseLimited(scope *pipeline.StageScope, raw RawResponse, streamBytes, bounded bool) (framed FramedResponse, err error) {
	framed = FramedResponse{Head: raw.Head, Body: common.BufferedHTTPBody{Kind: common.BodyNone}}
	if raw.Body == nil {
		return framed, nil
	}
	contentType, _, err := raw.Head.Headers.Get("content-type")
	if err != nil {
		return framed, err
	}
	if raw.Head.successful() && common.IsEventStreamMediaType(contentType) {
		events, err := eventStream(scope, *raw.Body)
		framed.Events = &events
		return framed, err
	}
	if streamBytes && raw.Head.successful() {
		framed.Bytes = raw.Body
		return framed, nil
	}
	reader, err := raw.Body.Open(scope)
	if err != nil {
		return framed, err
	}
	defer discardReader(reader, &err)
	var data []byte
	// Three UTF-8 bytes per UTF-16 code unit, optional BOM and one sentinel.
	const maxBytes = SnippetChars*3 + 4
	bounded = bounded && raw.Head.successful()
	for item, err := range reader.All() {
		if err != nil {
			return framed, err
		}
		if item.Err != nil {
			errors.As(item.Err, &framed.Failure)
			return framed, nil
		}
		if bounded {
			remaining := maxBytes - len(data)
			data = append(data, item.Value[:min(remaining, len(item.Value))]...)
			if len(data) == maxBytes {
				// The body producer is suspended at its last yield. Tell it
				// to stop when the deferred discard resumes it, without
				// cancelling the successfully completed downstream stage.
				if raw.stopBody != nil {
					raw.stopBody.Store(true)
				}
				break
			}
			continue
		}
		if data == nil {
			data = item.Value
		} else {
			data = append(data, item.Value...)
		}
	}
	if bounded && len(data) != 0 {
		framed.Body = common.BufferedHTTPBody{Kind: common.BodyText, Text: decodeText(data)}
	} else {
		framed.Body = ParseBufferedBody(data, contentType)
	}
	return framed, nil
}

func eventStream(scope *pipeline.StageScope, body pipeline.Stream[[]byte]) (pipeline.Stream[common.SSEFrame], error) {
	return pipeline.NewStream(scope, pipeline.StreamOptions{MoveResources: []pipeline.Resource{body}},
		func(_ context.Context, scope *pipeline.StageScope, yield pipeline.Yield[common.SSEFrame]) (err error) {
			reader, err := body.Open(scope)
			if err != nil {
				return err
			}
			defer discardReader(reader, &err)
			for frame, err := range common.DecodeSSEFrames(itemValues(reader)) {
				var failed *itemFailure
				switch {
				case errors.As(err, &failed):
					yield.Err(failed.err)
					return nil
				case err != nil:
					return err
				}
				yield.Ok(frame)
			}
			return nil
		})
}

// itemFailure is the error of a failed item, as opposed to one of the reader.
type itemFailure struct{ err error }

func (e *itemFailure) Error() string { return e.err.Error() }

// itemValues iterates over the values of a stream. The error of a failed item is
// wrapped in an [*itemFailure].
func itemValues[T any](reader *pipeline.Reader[T]) iter.Seq2[T, error] {
	return func(yield func(T, error) bool) {
		for item, err := range reader.All() {
			if item.Err != nil {
				err = &itemFailure{item.Err}
			}
			if !yield(item.Value, err) || err != nil {
				return
			}
		}
	}
}
