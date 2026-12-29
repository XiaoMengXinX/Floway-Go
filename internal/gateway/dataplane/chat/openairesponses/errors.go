package openairesponses

import (
	"fmt"

	c "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	api "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func inputErrorBody(d *j.Object) *j.Object {
	t := d.Field("errorType")
	if nullish(t) {
		t = "invalid_request_error"
	}
	param := d.Field("param")
	if param == j.Undefined {
		param = "input"
	}
	code := d.Field("code")
	if code == j.Undefined {
		code = nil
	}
	return j.NewObject(j.M("error", j.NewObject(j.M("message", d.Field("message")), j.M("type", t), j.M("param", param), j.M("code", code))))
}
func InputError(d *j.Object) core.OperationResult {
	return c.ProtocolError(400, inputErrorBody(d), nil)
}
func missingModelError(id string) core.OperationResult {
	return c.LocalAPIError(404, "Model "+id+" is not available on any configured upstream.", nil)
}
func unsupportedModelError(id string) core.OperationResult {
	return c.LocalAPIError(400, "Model "+id+" does not support the /responses endpoint.", nil)
}
func routingUnavailableError(message string) core.OperationResult {
	return c.LocalAPIError(400, message, j.NewObject(j.M("param", "input"), j.M("code", "responses_item_routing_unavailable")))
}
func defaultErrorType(status int) string {
	if status >= 500 {
		return "server_error"
	}
	return "invalid_request_error"
}
func defaultErrorMessage(status int) string {
	return fmt.Sprintf("OpenAI Responses request failed with status %d.", status)
}
func wrapNonJSON(text string, status int) *j.Object {
	t := defaultErrorType(status)
	if text == "" {
		text = defaultErrorMessage(status)
	}
	return j.NewObject(j.M("error", j.NewObject(j.M("type", t), j.M("code", t), j.M("message", text), j.M("param", nil))))
}
func StreamErrorMessage(err error) string {
	if c.IsAbortedOperationStreamError(err) {
		reason := c.AbortedOperationStreamReason(err)
		if _, ok := reason.(*p.Thrown); ok || reason == nil {
			return "OpenAI Responses stream aborted"
		}
		return reason.Error()
	}
	return c.OperationStreamErrorToError(err).Error()
}
func errorEvent(seq int64, failure *j.Object) *j.Object {
	return j.NewObject(j.M("type", "error"), j.M("sequence_number", j.Int(seq)), j.M("code", failure.Field("code")), j.M("message", failure.Field("message")), j.M("param", nil), j.M("error", failure))
}
func operationErrorEvent(e *core.OperationError) *j.Object {
	res, err := c.RenderOperationErrorResponse(e, wrapNonJSON)
	if err != nil {
		panic(err)
	}
	v, _ := res.Body.Value.(*j.Object)
	code := fmt.Sprintf("http_%d", res.Head.Status)
	message := ""
	var failure *j.Object
	if nested := obj(v, "error"); nested != nil {
		if s, ok := nested.String("code"); ok {
			code = s
		} else if s, ok := nested.String("type"); ok {
			code = s
		}
		message = str(nested, "message")
		failure = with(nested, "code", code)
	} else if m, ok := v.String("message"); ok {
		message = m
		if s, ok := v.String("code"); ok {
			code = s
		}
	}
	if message == "" {
		message = c.BufferedBodyText(res.Body)
		if message == "" {
			message = fmt.Sprintf("HTTP %d", res.Head.Status)
		}
	}
	if failure == nil {
		failure = j.NewObject(j.M("code", code))
	}
	failure.Set("message", message)
	return errorEvent(0, failure)
}
func parseJSONBody(body protocol.HTTPRequestBody) (string, *j.Object, *j.Object) {
	if body.Kind != protocol.BodyJSON || !j.IsObject(body.Value) {
		message := "OpenAI Responses request body must be a JSON object."
		if body.Kind == protocol.BodyText || body.Kind == protocol.BodyMultipart {
			message = "OpenAI Responses request body must be valid JSON."
		}
		return "", nil, inputErrorBody(j.NewObject(j.M("message", message), j.M("param", nil), j.M("code", "invalid_json")))
	}
	id, payload, err := api.CanonicalizePayload(body.Value)
	if err == nil {
		return id, payload, nil
	}
	d := j.NewObject(j.M("message", err.Error()))
	if e, ok := err.(*api.PayloadError); ok {
		if e.Param != "" {
			d.Set("param", e.Param)
		}
		if e.Code != "" {
			d.Set("code", e.Code)
		}
	}
	return "", nil, inputErrorBody(d)
}
