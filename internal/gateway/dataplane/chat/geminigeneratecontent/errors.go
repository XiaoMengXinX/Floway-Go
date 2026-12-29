package geminigeneratecontent

import (
	c "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	translation "github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func rpc(status int, msg string) object { return c.GeminiRPCErrorPayload(status, msg, j.Undefined) }
func gatewayError(status int, msg string, extra any) core.OperationResult {
	return core.ProtocolErrorResult(wire.GoogleRPCHTTPStatusCode(j.Int(int64(status))), c.GeminiRPCErrorPayload(status, msg, extra), nil)
}
func inputError(e *translation.InputError) core.OperationResult {
	var extra any = j.Undefined
	if e.Param != nil || e.Code != nil {
		o := j.NewObject()
		if e.Param != nil {
			o.Set("param", *e.Param)
		}
		if e.Code != nil {
			o.Set("code", *e.Code)
		}
		extra = o
	}
	return gatewayError(400, e.Message, extra)
}
func missingModel(id string) core.OperationResult {
	return gatewayError(404, "Model "+id+" is not available on any configured upstream.", j.Undefined)
}
func unsupportedModel(endpoint string) func(string) core.OperationResult {
	if endpoint == "generate" {
		endpoint = "the Gemini generateContent endpoint"
	}
	return func(id string) core.OperationResult {
		return gatewayError(400, "Model "+id+" does not support "+endpoint+".", j.Undefined)
	}
}
func unavailable(msg string) core.OperationResult { return gatewayError(400, msg, j.Undefined) }
func errorEvent(e *core.OperationError) object {
	if e.Kind == core.FailureProtocol {
		return as(e.Protocol)
	}
	msg := j.Trim(c.BufferedBodyText(e.Body))
	if msg == "" {
		msg = "Upstream Gemini generateContent request failed."
	}
	return rpc(e.Head.Status, msg)
}
func renderError(e *core.OperationError) (c.HTTPResponseValue, error) {
	if e.Kind != core.FailureProtocol && (e.Kind != core.FailureRaw || e.Body.Kind == wire.BodyJSON) {
		return c.RenderOperationErrorResponse(e, nil)
	}
	head := *e.Head
	head.Headers = head.Headers.Without("content-type")
	if e.Kind == core.FailureRaw {
		head.Status = wire.GoogleRPCHTTPStatusCode(j.Int(int64(head.Status)))
	}
	return c.HTTPResponseValue{Head: head, Body: wire.BufferedHTTPBody{Kind: wire.BodyJSON, Value: errorEvent(e)}}, nil
}
