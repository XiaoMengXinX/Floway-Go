package common

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

type InboundBodyKind string

const (
	BodyNone             InboundBodyKind = "none"
	BodyJSON             InboundBodyKind = "json"
	BodyMultipart        InboundBodyKind = "multipart"
	BodyInvalidJSON      InboundBodyKind = "invalid-json"
	BodyInvalidMultipart InboundBodyKind = "invalid-multipart"
)

// HTTPRequestBody keeps malformed input local to the gateway.
type HTTPRequestBody struct {
	Kind  InboundBodyKind
	Value jsonx.Value
	Parts []protocol.HTTPMultipartPart
}

var (
	GatewaySpace          = pipeline.DefineSpace()
	GatewayWebSocketSpace = pipeline.DefineSpace()

	InboundHTTPURL    = pipeline.NewKey[string]("inbound.http.url")
	InboundHTTPMethod = pipeline.NewKey[string]("inbound.http.method")
	InboundHTTPRaw    = pipeline.NewKey[*pipeline.Stream[[]byte]]("inbound.http.raw")
	MaxBodyBytes      = pipeline.NewKey[any]("inbound.http.maxBodyBytes")
	InboundHTTPBody   = pipeline.NewKey[HTTPRequestBody]("inbound.http.body")
	InboundWSMessages = pipeline.NewKey[pipeline.Stream[httpx.Message]]("inbound.ws.messages")
	Stream            = pipeline.NewKey[bool]("stream")
	ModelID           = pipeline.NewKey[string]("modelId")
	Candidates        = pipeline.NewKey[[]catalog.ModelCandidate]("candidates")
	Candidate         = pipeline.NewKey[catalog.ModelCandidate]("candidate")

	InboundResponse                 = pipeline.NewKey[core.OperationResult]("inbound.response")
	InboundHTTPFramed               = pipeline.NewKey[HTTPResponseValue]("inbound.http.framed")
	InboundHTTPEarlyStreamCommitted = pipeline.NewKey[bool]("inbound.http.earlyStreamCommitted")
	InboundHTTPResponseKey          = pipeline.NewKey[HTTPResponseValue]("inbound.http.response")
	InboundWSResponseKey            = pipeline.NewKey[WSResponseValue]("inbound.ws.response")
	UpstreamTranslation             = pipeline.NewKey[UpstreamTranslationMeta]("upstreamTranslation")

	InboundHTTPRequest   = pipeline.Spec{InboundHTTPURL.Required(), InboundHTTPMethod.Required(), core.InboundHTTPHeaders.Required(), InboundHTTPBody.Required()}
	InboundHTTPResponse  = pipeline.Spec{InboundHTTPResponseKey.Required()}
	InboundWSRequest     = pipeline.Spec{InboundHTTPURL.Required(), core.InboundHTTPHeaders.Required(), InboundWSMessages.Required()}
	InboundWSResponse    = pipeline.Spec{InboundWSResponseKey.Required()}
	GatewayCoreRequest   = pipeline.Spec{core.InboundHTTPHeaders.Required(), ModelID.Required(), core.Payload.Required()}
	GatewayCoreResponse  = pipeline.Spec{core.Response.Required()}
	GatewayTargetRequest = pipeline.Spec{core.InboundHTTPHeaders.Required(), core.Upstream.Required(), core.RequestModel.Required(), core.Payload.Required()}
)

type HTTPResponseValue struct {
	GatewayError   *string
	Head           core.ResponseHead
	Body           protocol.BufferedHTTPBody
	Stream         *pipeline.Stream[protocol.SSEFrame]
	Bytes          *pipeline.Stream[[]byte]
	KeepAliveFrame *protocol.SSEFrame
}

func (r HTTPResponseValue) CarriedResources() []pipeline.Resource {
	if r.Stream != nil {
		return []pipeline.Resource{*r.Stream}
	}
	if r.Bytes != nil {
		return []pipeline.Resource{*r.Bytes}
	}
	return nil
}

type WSResponseValue struct {
	Headers  pipeline.Headers
	Messages pipeline.Stream[httpx.Message]
}

func (r WSResponseValue) CarriedResources() []pipeline.Resource {
	return []pipeline.Resource{r.Messages}
}

type UpstreamTranslationMeta struct {
	TargetAPI     string
	ErrorEnvelope *ErrorEnvelope
}

type ErrorEnvelope struct {
	Status  int
	Headers []contracts.DumpHeader
	Body    []byte
}

func TranslatedResponseEdge() pipeline.Edge {
	return pipeline.Edge{Needs: GatewayCoreResponse, Provides: GatewayCoreResponse.With(UpstreamTranslation.Optional())}
}
