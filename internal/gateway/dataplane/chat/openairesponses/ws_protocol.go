package openairesponses

import (
	"fmt"
	"strings"

	c "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func extractEventID(o *j.Object) *string {
	if id, ok := o.String("event_id"); ok {
		return &id
	}
	return nil
}
func interruptMessage(m httpx.Message) *j.Object {
	const limit = 65536
	if m.Binary {
		if len(m.Data) > limit {
			return nil
		}
	} else if len(m.Text) > 3*limit || j.UTF16Len(m.Text) > limit {
		return nil
	}
	return parseInterrupt(c.WebSocketMessageText(m))
}
func firstTypeIsNotInterrupt(prefix string) bool {
	for _, token := range []string{"{", `"type"`, ":", `"`} {
		rest, ok := strings.CutPrefix(strings.TrimLeftFunc(prefix, j.IsSpace), token)
		if !ok {
			return false
		}
		prefix = rest
	}
	n := strings.IndexAny(prefix, `"\`)
	return n > 0 && prefix[n] == '"' && prefix[:n] != "response.interrupt"
}
func parseInterrupt(text string) *j.Object {
	if firstTypeIsNotInterrupt(text) {
		return nil
	}
	v, err := j.Parse(text)
	o, _ := v.(*j.Object)
	if err != nil || o.Field("type") != "response.interrupt" {
		return nil
	}
	return o
}

type createFrame struct {
	eventID          *string
	model            string
	payload, failure *j.Object
}

func wsFailure(t, code, message string) *j.Object {
	return j.NewObject(j.M("type", t), j.M("code", code), j.M("message", message))
}
func createPayloadSource(o *j.Object) *j.Object {
	payload := without(o, "type", "event_id")
	payload.Set("stream", true)
	return payload
}
func parseCreateFrame(text string) createFrame {
	return validateCreateFrame(j.Parse(text))
}
func validateCreateFrame(v j.Value, err error) createFrame {
	o, _ := v.(*j.Object)
	f := createFrame{eventID: extractEventID(o)}
	const invalid = "invalid_request_error"
	fail := func(message string) createFrame { f.failure = wsFailure(invalid, invalid, message); return f }
	if err != nil {
		return fail("WebSocket message must be valid JSON: " + err.Error())
	}
	typ, ok := o.String("type")
	if !ok {
		return fail("WebSocket message must be a JSON object with a string type.")
	}
	if typ != "response.create" {
		return fail(fmt.Sprintf("Unsupported WebSocket event type '%s'.", typ))
	}
	var failure *j.Object
	f.model, f.payload, failure = parseJSONBody(c.HTTPRequestBody{Kind: c.BodyJSON, Value: createPayloadSource(o)})
	if failure != nil {
		details := obj(failure, "error")
		code := str(details, "code")
		if code == "" {
			code = invalid
		}
		f.failure = wsFailure(invalid, code, str(details, "message"))
		f.failure.Set("param", details.Field("param"))
	}
	return f
}
func bufferedErrorPayload(b protocol.BufferedHTTPBody) any {
	if b.Kind == protocol.BodyJSON {
		return b.Value
	}
	if text := c.BufferedBodyText(b); text != "" {
		return j.NewObject(j.M("message", text))
	}
	return j.NewObject()
}
func operationErrorPayload(e *core.OperationError) any {
	if e.Kind == core.FailureProtocol {
		return e.Protocol
	}
	return bufferedErrorPayload(e.Body)
}
func normalizeErrorBody(body any, status int) *j.Object {
	source, _ := body.(*j.Object)
	if o := obj(source, "error"); o != nil {
		source = o
	}
	t, ok := source.String("type")
	if !ok {
		t = defaultErrorType(status)
	}
	code, ok := source.String("code")
	if !ok {
		code = t
	}
	message, ok := source.String("message")
	if !ok {
		message = defaultErrorMessage(status)
	}
	out := source.ShallowCopy()
	out.Assign(wsFailure(t, code, message))
	return out
}
func serverErrorEnvelope(err error) *j.Object {
	d := shared.ToInternalDebugError(err)
	out := wsFailure("internal_error", "internal_error", str(d, "message"))
	out.Set("provider_specific_fields", shared.InternalDebugErrorFields(d))
	return out
}
func serializeWS(value any, eventID *string) (string, error) {
	if o, ok := value.(*j.Object); ok && eventID != nil {
		value = with(o, "event_id", *eventID)
	}
	b, err := j.Encode(value)
	return string(b), err
}
func wsErrorFrame(status int, details *j.Object, retry *string) *j.Object {
	o := j.NewObject(j.M("type", "error"), j.M("status", j.Int(int64(status))), j.M("error", details))
	if retry != nil {
		o.Set("headers", j.NewObject(j.M("retry-after", *retry)))
	}
	return o
}

type sequence struct{ shift, next float64 }

func (s *sequence) take() j.Number { n := s.next; s.shift++; s.next++; return j.Float(n) }
func (s *sequence) renumber(e *j.Object) *j.Object {
	n, ok := j.ReadSafeInteger(e.Field("sequence_number"))
	if !ok {
		return e
	}
	shifted := float64(n) + s.shift
	s.next = shifted + 1
	return with(e, "sequence_number", j.Float(shifted))
}
func emitJSON(ctx c.WebSocketSessionContext, value *j.Object, eventID *string, d *dump.DumpAccumulator) (bool, error) {
	text, err := serializeWS(value, eventID)
	if err != nil {
		return false, err
	}
	ok := ctx.Emit(c.WSTextMessage(text))
	if ok && d != nil {
		d.RecordSentPayloadBytes(int64(len(text)))
	}
	return ok, nil
}
func emitError(ctx c.WebSocketSessionContext, status int, details *j.Object, eventID *string, d *dump.DumpAccumulator, retry *string) error {
	_, err := emitJSON(ctx, wsErrorFrame(status, details, retry), eventID, d)
	return err
}
