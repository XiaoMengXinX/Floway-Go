package core

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

// UpstreamSpace is the vocabulary of every upstream pipeline. The keys of
// [Space] come on top of it.
var UpstreamSpace = pipeline.DefineSpace()

// Request keys.
var (
	InboundHTTPHeaders      = pipeline.NewKey[pipeline.Headers]("inbound.http.headers")
	OutboundHTTPURL         = pipeline.NewKey[string]("outbound.http.url") // absolute
	OutboundHTTPMethod      = pipeline.NewKey[string]("outbound.http.method")
	OutboundHTTPHeaders     = pipeline.NewKey[pipeline.Headers]("outbound.http.headers")
	OutboundHTTPBody        = pipeline.NewKey[common.HTTPRequestBody]("outbound.http.body")
	OutboundWSConnectionKey = pipeline.NewKey[string]("outbound.ws.connectionKey")
	Upstream                = pipeline.NewKey[*shared.UpstreamSnapshot]("upstream")
	RequestModel            = pipeline.NewKey[shared.Model]("model")
	// Payload is the request in the format of the operation, without a model. It
	// is a *jsonx.Object, for which there is ObjectPayload, unless the package of
	// the protocol defines a type.
	Payload       = pipeline.NewKey[any]("payload")
	ObjectPayload = pipeline.NewKey[*jsonx.Object](Payload.Name())
	AnthropicBeta = pipeline.NewKey[[]string]("anthropicBeta") // Anthropic operations only
	Action        = pipeline.NewKey[ResponsesAction]("action") // OpenAI Responses only
)

// Response keys.
var (
	OutboundHTTPRaw    = pipeline.NewKey[pipeline.Result[RawResponse]]("outbound.http.raw")
	OutboundHTTPFramed = pipeline.NewKey[pipeline.Result[FramedResponse]]("outbound.http.framed")
	// DialStartedAt is when the request was sent, whether or not that succeeded.
	DialStartedAt = pipeline.NewKey[time.Time]("outbound.dialStartedAt")
	Response      = pipeline.NewKey[OperationResult]("response")
)

// Declarations of the pipelines of a [Registration].
var (
	UpstreamRequest                = pipeline.Spec{Upstream.Required(), RequestModel.Required(), Payload.Required()}
	UpstreamAnthropicRequest       = UpstreamRequest.With(AnthropicBeta.Required())
	UpstreamOpenAIResponsesRequest = UpstreamRequest.With(Action.Required())
	OperationResponseSpec          = pipeline.Spec{Response.Required(), DialStartedAt.Optional()}
)

// ResponsesAction is what an OpenAI Responses request asks for.
type ResponsesAction string

const (
	ActionGenerate ResponsesAction = "generate"
	ActionCompact  ResponsesAction = "compact"
)

// RawResponse is a response with any status. The chunks of the body are not
// empty; an item that failed is a [*TransportFailure].
type RawResponse struct {
	Head ResponseHead
	Body *pipeline.Stream[[]byte] // nil if there is none
	// stopBody is local transport control, independent of downstream stage completion.
	stopBody *atomic.Bool
}

// CarriedResources implements [pipeline.Carrier].
func (r RawResponse) CarriedResources() []pipeline.Resource {
	if r.Body == nil {
		return nil
	}
	return []pipeline.Resource{*r.Body}
}

// FramedResponse is a response whose body has been split into events or read
// completely. The body of an unsuccessful response is always read.
type FramedResponse struct {
	Head ResponseHead
	// Events is set for a successful event stream. An item that failed is a
	// [*TransportFailure].
	Events *pipeline.Stream[common.SSEFrame]
	Bytes  *pipeline.Stream[[]byte] // raw bytes of a successful speech response
	Body   common.BufferedHTTPBody  // of any other response
	// Failure is why the body could not be read, regardless of the status.
	Failure *TransportFailure
}

// CarriedResources implements [pipeline.Carrier].
func (r FramedResponse) CarriedResources() []pipeline.Resource {
	if r.Events != nil {
		return []pipeline.Resource{*r.Events}
	}
	if r.Bytes != nil {
		return []pipeline.Resource{*r.Bytes}
	}
	return nil
}

// UpstreamServices is what the gateway provides to upstream pipelines. Fields are
// nil where noted.
type UpstreamServices struct {
	AttemptRetention AttemptRetention // optional
	ImageProcessor   platform.ImageProcessor
	// Fetcher returns a fetcher that reaches the upstream the configured way.
	Fetcher func(*shared.UpstreamSnapshot) httpx.Fetcher
	Capture Capture // may be nil
	// WebSocket and GracefulInterrupt are nil unless the client uses a WebSocket.
	WebSocket         UpstreamWebSocketService
	GracefulInterrupt GracefulInterruptControl
	Repo              *RuntimeRepo
	ResponsesSession  ResponsesSessionStore // may be nil
	SessionNow        func() time.Time      // session clock, defaults to time.Now
	FileStore         jsonx.BlobStore       // may be nil
}

// Upstreams returns s.
func (s *UpstreamServices) Upstreams() *UpstreamServices { return s }

// ServicesOf returns the services of a stage. Those of the pipeline must have the
// Upstreams method of [*UpstreamServices], for example by embedding it.
func ServicesOf(scope interface{ Services() any }) *UpstreamServices {
	return pipeline.ServicesOf[interface{ Upstreams() *UpstreamServices }](scope).Upstreams()
}

// abortCause returns why ctx has ended, or nil if it has not.
func abortCause(ctx context.Context) error {
	if ctx.Err() == nil {
		return nil
	}
	return httpx.AbortReason(ctx)
}

// thrownAsError turns a value thrown by a plugin into a transport failure.
func thrownAsError(err error) error {
	if thrown, ok := err.(*pipeline.Thrown); ok {
		return httpx.NewTransportError(thrown)
	}
	return err
}
