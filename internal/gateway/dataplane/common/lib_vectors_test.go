package common_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestLibraryVectors(t *testing.T) {
	for _, file := range []struct {
		name string
		run  func(*testvec.Case)
	}{
		{"errors", errorVector}, {"http-response", httpVector}, {"openai-errors", openAIVector}, {"gemini-errors", geminiVector}, {"translate-error", translationVector}, {"async-queue", queueVector}, {"image-bytes", imageVector}, {"external-image-fetcher", externalVector},
	} {
		testvec.RunFile(t, "testdata/vectors/"+file.name+".json", testvec.Options{Parallel: true}, file.run)
	}
}

func obj(kv ...any) *j.Object {
	o := j.NewObject()
	for i := 0; i < len(kv); i += 2 {
		o.Set(kv[i].(string), testvec.Normalize(kv[i+1]))
	}
	return o
}
func str(v any) string         { s, _ := v.(string); return s }
func asObject(v any) *j.Object { o, _ := v.(*j.Object); return o }
func integer(v any) int        { n, _ := j.ReadSafeInteger(v); return int(n) }
func headers(v any) pipeline.Headers {
	if v == j.Undefined {
		return nil
	}
	var h pipeline.Headers
	for _, entry := range v.(*j.Array).All() {
		pair := entry.(*j.Array)
		h = append(h, pipeline.Plain(str(pair.At(0)), str(pair.At(1))))
	}
	return h
}
func head(o *j.Object) core.ResponseHead {
	return core.ResponseHead{Status: integer(o.Field("status")), Headers: headers(o.Field("headers"))}
}
func body(o *j.Object) protocol.BufferedHTTPBody {
	b := protocol.BufferedHTTPBody{Kind: protocol.BodyKind(str(o.Field("kind"))), Value: o.Field("value"), Text: str(o.Field("text"))}
	b.Bytes, _ = o.Field("bytes").([]byte)
	return b
}
func bodyOut(b protocol.BufferedHTTPBody) *j.Object {
	o := obj("kind", b.Kind)
	switch b.Kind {
	case protocol.BodyJSON:
		o.Set("value", b.Value)
	case protocol.BodyText:
		o.Set("text", b.Text)
	case protocol.BodyBytes:
		o.Set("bytes", b.Bytes)
	}
	return o
}
func headOut(h core.ResponseHead) *j.Object {
	pairs, _ := h.Headers.PlainEntries()
	return obj("status", h.Status, "headers", pairs)
}
func responseOut(r common.HTTPResponseValue) *j.Object {
	return obj("head", headOut(r.Head), "body", bodyOut(r.Body))
}
func inboundOut(r pipeline.Record) *j.Object {
	return obj(common.InboundHTTPResponseKey.Name(), responseOut(common.InboundHTTPResponseKey.Get(r)))
}

func operation(o *j.Object) *core.OperationError {
	h := head(asObject(o.Field("head")))
	return &core.OperationError{Kind: core.FailureKind(str(o.Field("kind"))), Head: &h, Body: body(asObject(o.Field("body"))), Protocol: o.Field("error")}
}
func operationOut(r core.OperationResult) *j.Object {
	e := core.OperationErrorOf(r)
	out := obj("kind", e.Kind)
	if e.Head != nil {
		out.Set("head", headOut(*e.Head))
	}
	switch e.Kind {
	case core.FailureProtocol:
		out.Set("error", e.Protocol)
	case core.FailureRaw:
		out.Set("body", bodyOut(e.Body))
	case core.FailureTransport:
		out.Set("error", obj("kind", "transport", "error", errorOut(e.Cause)))
	case core.FailureAborted:
		out.Set("reason", errorOut(e.Cause))
	}
	return obj("ok", r.OK(), "error", out)
}

func errorOut(e error) any {
	if e == nil {
		return j.Undefined
	}
	if t, ok := e.(*pipeline.Thrown); ok {
		return t.Value
	}
	out := obj()
	if _, ok := e.(*common.AbortError); ok {
		out.Set("dom", true)
	}
	out.Set("name", testvec.ErrorName(e))
	out.Set("message", e.Error())
	out.Set("cause", errorOut(errors.Unwrap(e)))
	return out
}

func errorFrom(v any) error {
	if v == j.Undefined {
		return nil
	}
	if o, ok := v.(*j.Object); ok {
		message := str(o.Field("message"))
		switch o.Field("name") {
		case "TypeError":
			return j.TypeErrorf("%s", message)
		case "HttpTransportError":
			return httpx.NewTransportError(errorFrom(o.Field("cause")))
		default:
			return errors.New(message)
		}
	}
	return &pipeline.Thrown{Value: v}
}

func transportError() error { return httpx.NewTransportError(errors.New("connect ECONNREFUSED")) }
func panicInput(name string) any {
	switch name {
	case "plain", "plain Error", "panic plain Error -> 500":
		return errors.New("boom")
	case "contract", "panic contract -> 502":
		return &core.ContractError{Message: "bad upstream"}
	case "transport", "panic transport -> 502":
		return transportError()
	case "aggregate transport":
		return &httpx.AggregateError{Errors: []error{transportError(), transportError()}}
	case "string", "panic string":
		return "oops"
	case "null":
		return nil
	case "object":
		return obj()
	case "TypeError with cause":
		return j.WithCause(j.TypeErrorf("bad"), j.RangeErrorf("range"))
	case "Error with non-Error cause":
		return nonErrorCause{}
	case "with cause":
		return j.WithCause(errors.New("outer"), j.TypeErrorf("inner"))
	case "non-error":
		return j.Int(42)
	default:
		panic(name)
	}
}

type nonErrorCause struct{}

func (nonErrorCause) Error() string       { return "x" }
func (nonErrorCause) CauseValue() j.Value { return obj("code", 5) }

func errorVector(c *testvec.Case) {
	name := str(c.Field("name"))
	o := asObject(c.Arg(0))
	switch c.Field("symbol") {
	case "panicHttpStatus":
		c.Check(common.PanicHTTPStatus(panicInput(name)), nil)
	case "bufferedBodyText":
		c.Check(common.BufferedBodyText(body(o)), nil)
	case "filterResponseHeaders":
		strip, _ := asObject(c.Arg(1)).Bool("stripContentType")
		c.Check(common.FilterResponseHeaders(headers(c.Arg(0)), strip).PlainEntries())
	case "renderOperationErrorResponse":
		var e *core.OperationError
		if o == nil {
			e = &core.OperationError{Kind: core.FailureTransport, Cause: transportError()}
		} else if o.Field("kind") == "aborted" {
			e = &core.OperationError{Kind: core.FailureAborted, Cause: errorFrom(o.Field("reason"))}
		} else {
			e = operation(o)
		}
		r, err := common.RenderOperationErrorResponse(e, func(message string, status int) *j.Object {
			return obj("error", obj("message", message, "status", status))
		})
		if err != nil {
			if err != e.Cause {
				c.Fatal("transport error identity changed")
			}
			c.Check(errorOut(err), nil)
		} else {
			c.Check(responseOut(r), nil)
		}
	default:
		e := &protocol.StreamError{Kind: protocol.StreamErrorKind(str(o.Field("kind"))), Message: str(o.Field("message")), Cause: errorFrom(o.Field("cause"))}
		switch e.Kind {
		case protocol.StreamAborted:
			e.Cause = errorFrom(o.Field("reason"))
		case protocol.StreamTransport:
			t := asObject(o.Field("error"))
			inner := &core.TransportFailure{Kind: core.FailureKind(str(t.Field("kind"))), Cause: errorFrom(t.Field("error"))}
			if inner.Kind == core.FailureAborted {
				inner.Cause = errorFrom(t.Field("reason"))
			}
			e.Cause = inner
		}
		switch c.Field("symbol") {
		case "isAbortedOperationStreamError":
			c.Check(common.IsAbortedOperationStreamError(e), nil)
		case "abortedOperationStreamReason":
			c.Check(errorOut(common.AbortedOperationStreamReason(e)), nil)
		case "operationStreamErrorToError":
			c.Check(errorOut(common.OperationStreamErrorToError(e)), nil)
		default:
			c.Fatal(c.Field("symbol"))
		}
	}
}

func httpVector(c *testvec.Case) {
	o := asObject(c.Arg(0))
	switch c.Field("symbol") {
	case "serializeBufferedHttpResponseBody":
		data, defined, err := common.SerializeBufferedHTTPResponseBody(body(o))
		if data != nil {
			c.Check(data, err)
		} else if !defined {
			c.Check(j.Undefined, err)
		} else {
			c.Check(nil, err)
		}
	case "jsonErrorHttpResponse":
		c.Check(inboundOut(common.JSONErrorHTTPResponse(testvec.IntArg(c, 0), c.Arg(1), headers(c.Arg(2)))), nil)
	case "sseResponseHeaders":
		c.Check(common.SSEResponseHeaders(head(o)).PlainEntries())
	case "jsonResponseHeaders":
		h, err := common.JSONResponseHeaders(head(o))
		if err != nil {
			c.Fatal(err)
		}
		c.Check(h.PlainEntries())
	default:
		c.Fatal(c.Field("symbol"))
	}
}

// Stack traces are platform-specific, including stacks encoded inside SSE data.
func normalizeStacks(t testing.TB, v any) {
	switch v := v.(type) {
	case *j.Array:
		for _, entry := range v.All() {
			normalizeStacks(t, entry)
		}
	case *j.Object:
		for _, key := range v.Keys() {
			value := v.Field(key)
			switch {
			case value == j.Undefined:
				v.Delete(key)
			case key == "stack" && str(value) != "":
				v.Set(key, "<stack>")
			case key == "stackEntries" && value.(*j.Array).Len() > 0:
				v.Set(key, j.NewArray("<stack>"))
			case key == "data" && v.Field("type") == "sse":
				payload, err := j.Parse(str(value))
				if err != nil {
					t.Fatal(err)
				}
				normalizeStacks(t, payload)
				v.Set(key, protocol.JSONText(payload))
			default:
				normalizeStacks(t, value)
			}
		}
	}
}
func checkDebug(c *testvec.Case, got any) {
	normalizeStacks(c, c.Raw.Field("result"))
	normalizeStacks(c, got)
	c.Check(got, nil)
}
func openAIVector(c *testvec.Case) {
	name := str(c.Field("name"))
	switch c.Field("symbol") {
	case "openaiInternalErrorPayload":
		checkDebug(c, common.OpenAIInternalErrorPayload(panicInput(name)))
	case "renderOpenAIHostError":
		var e common.HostError
		switch name {
		case "authorization_failed":
			e.Failure = &gwruntime.AuthFailure{Status: 401, Message: "Invalid API key", Reason: "invalid_api_key"}
		case "authorization_failed 403":
			e.Failure = &gwruntime.AuthFailure{Status: 403, Message: "Forbidden", Reason: "forbidden"}
		default:
			e.Error = panicInput(name)
		}
		checkDebug(c, inboundOut(common.RenderOpenAIHostError(e)))
	case "localApiError":
		if name == "localApiError with extra" {
			c.Check(operationOut(common.LocalAPIError(400, "bad input", obj("param", "model", "code", "model_not_found"))), nil)
		} else {
			c.Check(operationOut(common.LocalAPIError(422, "unprocessable", nil)), nil)
		}
	case "openaiUnsupportedUpstreamError":
		c.Check(operationOut(common.OpenAIUnsupportedUpstreamError(core.ProtocolOp(str(c.Arg(0))))(str(c.Arg(1)))), nil)
	case "wrapNonJsonApiError":
		c.Check(common.WrapNonJSONAPIError(str(c.Arg(0)), testvec.IntArg(c, 1)), nil)
	case "operationErrorToOpenAIErrorEvent":
		c.Check(common.OperationErrorToOpenAIErrorEvent(operation(asObject(c.Arg(0)))), nil)
	case "openaiErrorHttpStatus":
		c.Check(common.OpenAIErrorHTTPStatus(asObject(c.Arg(0))), nil)
	case "encodeOpenAISseFailure":
		var d *dump.DumpAccumulator
		store := &dumpRecorder{}
		if name == "with dump" {
			var err error
			d, err = dump.NewDumpAccumulator(c.Context(), "key", dump.RequestSnapshot{}, nil, 0, dump.AccumulatorOptions{Store: store, Broker: store})
			if err != nil {
				c.Fatal(err)
			}
		}
		f := common.EncodeOpenAISSEFailure(errors.New("boom"), d)
		out := obj("type", f.Type, "data", f.Data)
		if d != nil {
			if err := d.WriteCaptured(c.Context(), dump.ResponseSnapshot{Streamed: true}); err != nil {
				c.Fatal(err)
			}
			out = obj("frame", out, "dumped", store.frames)
		}
		checkDebug(c, out)
	default:
		c.Fatal(c.Field("symbol"))
	}
}

type dumpRecorder struct {
	dump.DumpStore
	dump.DumpBroker
	frames []any
}

func (r *dumpRecorder) PrepareRequestBody(context.Context, []byte) (contracts.PreparedDumpRequestBody, error) {
	return contracts.PreparedDumpRequestBody{}, nil
}
func (r *dumpRecorder) Put(_ context.Context, _ string, record contracts.DumpWriteRecord) error {
	for _, event := range record.Response.Body.Events {
		r.frames = append(r.frames, event.Field("frame"))
	}
	return nil
}
func (r *dumpRecorder) Publish(context.Context, string, contracts.DumpMetadata) error { return nil }

func geminiVector(c *testvec.Case) {
	name, symbol := str(c.Field("name")), str(c.Field("symbol"))
	switch symbol {
	case "geminiRpcErrorPayload":
		c.Check(common.GeminiRPCErrorPayload(testvec.IntArg(c, 0), str(c.Arg(1)), c.Arg(2)), nil)
	case "internalGeminiRpcErrorPayload":
		checkDebug(c, common.InternalGeminiRPCErrorPayload(500, shared.ToInternalDebugError(panicInput(name))))
	case "renderGeminiHostError":
		c.Check(inboundOut(common.RenderGeminiHostError(common.PanicHTTPStatus)(common.HostError{Failure: &gwruntime.AuthFailure{Status: 401, Message: "bad key"}})), nil)
	default:
		status := 500
		if strings.Contains(symbol, "502") {
			status = 502
		}
		render := common.RenderGeminiHostError(func(any) int { return status })
		checkDebug(c, inboundOut(render(common.HostError{Error: panicInput(name)})))
	}
}

func translationVector(c *testvec.Case) {
	name := str(c.Field("name"))
	e := &core.OperationError{Kind: core.FailureRaw, Head: &core.ResponseHead{Status: 500}}
	switch strings.Split(name, " (")[0] {
	case "protocol error translated":
		e.Kind = core.FailureProtocol
		e.Head.Status = 404
		e.Head.Headers = pipeline.Headers{pipeline.Plain("x-a", "1")}
		e.Protocol = obj("error", obj("message", "model"))
	case "protocol error not translated -> raw error":
		e.Kind = core.FailureProtocol
		e.Protocol = obj("weird", true)
	case "raw json error translated":
		e.Head.Status = 429
		e.Head.Headers = pipeline.Headers{pipeline.Plain("retry-after", "9")}
		e.Body = protocol.BufferedHTTPBody{Kind: protocol.BodyJSON, Value: obj("error", obj("message", "slow"))}
	case "raw text with fallback trims":
		e.Head.Status = 503
		e.Body = protocol.BufferedHTTPBody{Kind: protocol.BodyText, Text: "  overloaded \n"}
	case "raw text without fallback stays raw":
		e.Head.Status = 503
		e.Body = protocol.BufferedHTTPBody{Kind: protocol.BodyText, Text: "x"}
	case "raw none with fallback uses empty message":
		e.Body.Kind = protocol.BodyNone
	case "raw bytes json with fallback uses snippet":
		e.Head.Status = 502
		e.Body = protocol.BufferedHTTPBody{Kind: protocol.BodyBytes, Bytes: []byte(`{"a":1}`)}
	case "protocol error with fallback and json text":
		e.Kind = core.FailureProtocol
		e.Head.Status = 400
		e.Protocol = obj("other", 1)
	case "transport passed through":
		e = &core.OperationError{Kind: core.FailureTransport, Cause: errors.New("reset")}
	case "aborted passed through":
		e = &core.OperationError{Kind: core.FailureAborted, Cause: errors.New("client gone")}
	default:
		c.Fatal(name)
	}
	options := common.TranslateErrorOptions{TargetAPI: "openaiResponses", TranslateError: func(status int, body j.Value) (composition.ErrorResponse, bool) {
		details, ok := asObject(body).Object("error")
		if !ok {
			return composition.ErrorResponse{}, false
		}
		if status == 404 {
			status = 400
		}
		return composition.ErrorResponse{Status: status, Body: protocol.OpenAIErrorBody("T:"+str(details.Field("message")), protocol.OpenAIInvalidRequestError, nil)}, true
	}}
	if strings.HasSuffix(name, " (fallback)") {
		options.FallbackErrorBody = func(status int, message string) *j.Object {
			return obj("error", obj("message", fmt.Sprintf("FB[%d]:%s", status, message)))
		}
	}
	rec, err := common.TranslateUpstreamError(e, options)
	if err != nil {
		c.Fatal(err)
	}
	meta := common.UpstreamTranslation.Get(rec)
	out := obj("targetApi", meta.TargetAPI)
	if env := meta.ErrorEnvelope; env != nil {
		var pairs [][2]string
		for _, h := range env.Headers {
			pairs = append(pairs, [2]string{h.Name, h.Value})
		}
		var data any
		if env.Body != nil {
			data = env.Body
		}
		out.Set("errorEnvelope", obj("status", env.Status, "headers", pairs, "body", data))
	}
	c.Check(obj("response", operationOut(core.Response.Get(rec)), "upstreamTranslation", out), nil)
}
