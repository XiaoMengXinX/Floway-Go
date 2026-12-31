package common

import (
	"bytes"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

type HostError struct {
	Gateway *HTTPResponseValue
	Error   any
	Failure *gwruntime.AuthFailure
}

type HostErrorRenderer func(HostError) pipeline.Record

type GatewayHTTPRoute struct {
	WithStages      func(RoutePluginAnchors) *pipeline.Pipeline
	Pipeline        *pipeline.Pipeline
	RenderHostError HostErrorRenderer
	SpillSchema     *jsonx.SpillSchema
}

type CompiledGatewayHTTPRoute struct {
	RawBody         bool
	Entry           *pipeline.Compiled
	RenderHostError HostErrorRenderer
	SpillSchema     *jsonx.SpillSchema
}

func DefineHTTPRoute(p *pipeline.Pipeline, render HostErrorRenderer) GatewayHTTPRoute {
	return GatewayHTTPRoute{Pipeline: p, RenderHostError: render}
}

func (r GatewayHTTPRoute) WithSpillSchema(schema *jsonx.SpillSchema) GatewayHTTPRoute {
	r.SpillSchema = schema
	return r
}

func PanicHTTPStatus(value any) int {
	err, _ := value.(error)
	if _, ok := err.(*core.ContractError); ok || httpx.IsFailoverTransportError(err) {
		return 502
	}
	return 500
}

func BufferedBodyText(b protocol.BufferedHTTPBody) string {
	switch b.Kind {
	case protocol.BodyJSON:
		if s, ok := b.Value.(string); ok {
			return s
		}
		return protocol.JSONText(b.Value)
	case protocol.BodyText:
		return b.Text
	case protocol.BodyBytes:
		return shared.DecodeUTF8Lossy(bytes.TrimPrefix(b.Bytes, []byte("\uFEFF")))
	default:
		return ""
	}
}

func FilterResponseHeaders(headers pipeline.Headers, stripContentType bool) pipeline.Headers {
	return headers.Filter(func(h pipeline.Header) bool {
		switch strings.ToLower(h.Name) {
		case "connection", "keep-alive", "proxy-authenticate", "proxy-authorization", "te", "trailer", "transfer-encoding", "upgrade", "content-length", "content-encoding", "set-cookie", "set-cookie2":
			return false
		case "content-type":
			return !stripContentType
		default:
			return true
		}
	})
}

func ProtocolError(status int, body jsonx.Value, headers pipeline.Headers) core.OperationResult {
	return core.ProtocolErrorResult(status, body, headers)
}

func RenderOperationErrorResponse(e *core.OperationError, wrapNonJSON func(string, int) *jsonx.Object) (HTTPResponseValue, error) {
	switch e.Kind {
	case core.FailureTransport:
		return HTTPResponseValue{}, e.Cause
	case core.FailureAborted:
		return HTTPResponseValue{Head: core.ResponseHead{Status: 499}, Body: protocol.BufferedHTTPBody{Kind: protocol.BodyNone}}, nil
	case core.FailureRaw:
		if e.Body.Kind == protocol.BodyJSON {
			return HTTPResponseValue{Head: *e.Head, Body: e.Body}, nil
		}
	}
	head := *e.Head
	head.Headers = head.Headers.Without("content-type")
	body := e.Protocol
	if e.Kind == core.FailureRaw {
		body = wrapNonJSON(BufferedBodyText(e.Body), head.Status)
	}
	return HTTPResponseValue{Head: head, Body: protocol.BufferedHTTPBody{Kind: protocol.BodyJSON, Value: body}}, nil
}

func ToOwnedBytes(data []byte) []byte { return data[:len(data):len(data)] }

// SerializeBufferedHTTPResponseBody returns (nil, true, nil) for an absent body.
// A streaming body has no buffered representation and returns defined=false.
func SerializeBufferedHTTPResponseBody(b protocol.BufferedHTTPBody) (data []byte, defined bool, err error) {
	switch b.Kind {
	case protocol.BodyNone:
		return nil, true, nil
	case protocol.BodyJSON:
		data, err = jsonx.Encode(b.Value)
		return data, true, err
	case protocol.BodyText:
		return shared.UTF8Bytes(b.Text), true, nil
	case protocol.BodyBytes:
		return ToOwnedBytes(b.Bytes), true, nil
	default:
		return nil, false, nil
	}
}

func InboundHTTPResponseValue(head core.ResponseHead, body protocol.BufferedHTTPBody, stream *pipeline.Stream[protocol.SSEFrame]) HTTPResponseValue {
	return HTTPResponseValue{Head: head, Body: body, Stream: stream}
}

func JSONErrorHTTPResponse(status int, body jsonx.Value, headers pipeline.Headers) pipeline.Record {
	head := core.ResponseHead{Status: status, Headers: FilterResponseHeaders(headers, true).With(pipeline.Plain("content-type", "application/json"))}
	value := InboundHTTPResponseValue(head, protocol.BufferedHTTPBody{Kind: protocol.BodyJSON, Value: body}, nil)
	return pipeline.NewRecord(InboundHTTPResponseKey.Of(value))
}

func SSEResponseHeaders(head core.ResponseHead) pipeline.Headers {
	return FilterResponseHeaders(head.Headers, true).With(pipeline.Plain("content-type", "text/event-stream; charset=utf-8")).With(pipeline.Plain("cache-control", "no-cache"))
}

func JSONResponseHeaders(head core.ResponseHead) (pipeline.Headers, error) {
	headers := FilterResponseHeaders(head.Headers, false)
	contentType, ok, err := headers.Get("content-type")
	if err != nil {
		return nil, err
	}
	if ok && protocol.IsJSONMediaType(contentType) {
		return headers, nil
	}
	return headers.With(pipeline.Plain("content-type", "application/json")), nil
}
