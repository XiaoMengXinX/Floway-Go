package host

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiaudio"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaicommon"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiimages"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/decision"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/rerank"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func partValues(parts []common.HTTPMultipartPart) *jsonx.Array {
	a := jsonx.NewArray()
	for _, part := range parts {
		var value any = part.Value
		if part.File != nil {
			value = fileValue(part.File)
		}
		o := object("name", part.Name, "value", value)
		set(o, "contentType", part.ContentType)
		a.Append(o)
	}
	return a
}

// A pass-through stage need not materialize multipart files or JSON. A JS
// builder may also have supplied a getter, owned by the replay plan.
func (r *realm) encodeRequestBody(b common.HTTPRequestBody) any {
	if b.Kind == common.BodyJSON {
		if v, ok := b.Value.(*jsonx.Object); ok {
			if body, ok := retention(v).(deferredBody); ok {
				return jsonx.NewArray("requestRef", r.encode(body.ref))
			}
		}
	}
	if b.Kind == common.BodyNone {
		return r.encode(object("kind", string(b.Kind)))
	}
	return jsonx.NewArray("requestBody", string(b.Kind), r.bind(func(context.Context, []any) (any, error) {
		if b.Kind == common.BodyMultipart {
			return partValues(b.Parts), nil
		}
		return b.Value, nil
	}, false))
}

type deferredBody struct{ ref *Reference }

func editsValue(e *openaiimages.EditsRequest) *jsonx.Object {
	convert := func(s openaiimages.EditsSource) *jsonx.Object {
		v := object("type", string(s.Kind))
		if s.File != nil {
			v.Set("file", fileValue(s.File))
		} else {
			v.Set("reference", s.Reference)
		}
		return v
	}
	list := jsonx.NewArray()
	for _, img := range e.Images {
		list.Append(convert(img))
	}
	o := object("images", list, "parameters", e.Parameters)
	if e.Mask != nil {
		o.Set("mask", convert(*e.Mask))
	}
	return o
}

func readSnapshot(o *jsonx.Object) *shared.UpstreamSnapshot {
	version, _ := jsonx.ReadSafeInteger(o.Field("version"))
	return &shared.UpstreamSnapshot{ID: textField(o, "id"), Kind: textField(o, "kind"), Version: version, Config: o.Field("config"), ProxyFallbackList: readProxies(array(o, "proxyFallbackList"))}
}

func readHead(o *jsonx.Object) core.ResponseHead {
	return core.ResponseHead{Status: integer(o.Field("status")), Headers: headers(o.Field("headers"))}
}
func failureValue(e *core.TransportFailure) *jsonx.Object {
	if e.Kind == core.FailureAborted {
		v := object("kind", "aborted")
		if e.Cause != nil {
			v.Set("reason", e.Cause)
		}
		return v
	}
	return object("kind", "transport", "error", e.Cause)
}
func readFailure(v any) *core.TransportFailure {
	o := asObject(v)
	if o == nil {
		return &core.TransportFailure{Kind: core.FailureTransport, Cause: asError(v)}
	}
	if o.Field("kind") == "aborted" {
		e := &core.TransportFailure{Kind: core.FailureAborted}
		if v := o.Field("reason"); v != jsonx.Undefined {
			e.Cause = asError(v)
		}
		return e
	}
	return &core.TransportFailure{Kind: core.FailureTransport, Cause: asError(o.Field("error"))}
}
func rawValue(r p.Result[core.RawResponse]) *jsonx.Object {
	if !r.OK() {
		return object("ok", false, "error", r.Err)
	}
	var body any
	if r.Value.Body != nil {
		body = *r.Value.Body
	}
	return object("ok", true, "value", object("head", headObject(r.Value.Head), "body", body))
}
func framedValue(r p.Result[core.FramedResponse]) *jsonx.Object {
	if !r.OK() {
		return object("ok", false, "error", r.Err)
	}
	v := r.Value
	frame := object("head", headObject(v.Head))
	if v.Failure != nil {
		frame.Set("kind", "body-error")
		frame.Set("error", v.Failure)
	} else {
		kind := "ok"
		if v.Head.Status < 200 || v.Head.Status >= 300 {
			kind = "error-body"
		}
		frame.Set("kind", kind)
		if v.Events != nil {
			frame.Set("body", object("kind", "sse", "stream", *v.Events))
		} else {
			frame.Set("body", bodyValue(v.Body))
		}
	}
	return object("ok", true, "value", frame)
}
func stageStream[T any](v any) *p.Stream[T] {
	s, ok := p.AsStream[T](v)
	if !ok {
		panic(jsonx.TypeErrorf("Expected a pipeline stream"))
	}
	return &s
}
func rawResult(o *jsonx.Object) p.Result[core.RawResponse] {
	if o.Field("ok") != true {
		return p.Err[core.RawResponse](readFailure(o.Field("error")))
	}
	v := obj(o, "value")
	r := core.RawResponse{Head: readHead(obj(v, "head"))}
	if body := v.Field("body"); body != nil && body != jsonx.Undefined {
		r.Body = stageStream[[]byte](body)
	}
	return p.OkCarrying(r)
}
func framedResult(o *jsonx.Object) p.Result[core.FramedResponse] {
	if o.Field("ok") != true {
		return p.Err[core.FramedResponse](readFailure(o.Field("error")))
	}
	v := obj(o, "value")
	r := core.FramedResponse{Head: readHead(obj(v, "head"))}
	if v.Field("kind") == "body-error" {
		r.Failure = readFailure(v.Field("error"))
	} else if b := obj(v, "body"); b.Field("kind") == "sse" {
		r.Events = stageStream[common.SSEFrame](b.Field("stream"))
	} else {
		r.Body = bufferedBody(b)
	}
	return p.OkCarrying(r)
}

// A run can originate in JS without a typed input. In that case the graph's
// declared vocabulary determines both its payload and its result type.
func protocolOp(graph interface{ HasSpace(*p.Space) bool }, input p.Record) core.ProtocolOp {
	payload, _ := input.Get(core.Payload.Name())
	switch payload.(type) {
	case *openaiaudio.TranscriptionRequest:
		return core.OpenAIAudioTranscriptions
	case *openaiimages.EditsRequest:
		return core.OpenAIImagesEdits
	case *decision.Request:
		return core.Decision
	case *rerank.Request:
		return core.Rerank
	}
	for _, op := range core.ProtocolOps {
		if graph.HasSpace(op.Space()) {
			return op
		}
	}
	return ""
}
func typedPayload(op core.ProtocolOp, v any) any {
	o := asObject(v)
	if o == nil {
		return v
	}
	switch op {
	case core.OpenAIAudioTranscriptions:
		return &openaiaudio.TranscriptionRequest{Entries: multipartParts(array(o, "entries"))}
	case core.OpenAIImagesEdits:
		return edits(o)
	case core.Decision:
		return decisionRequest(o)
	case core.Rerank:
		return rerankRequest(o)
	}
	return v
}
func typedResponse(op core.ProtocolOp, v any) any {
	o := asObject(v)
	if o == nil {
		return v
	}
	switch op {
	case core.Decision:
		return decisionResponse(o)
	case core.Rerank:
		return rerankResponse(o)
	case core.OpenAIAudioTranscriptions, core.AlphaSearch:
		return bufferedBody(o)
	}
	return v
}
func mediaItem(item *jsonx.Object) openaicommon.StreamItem {
	return openaicommon.StreamItem{Frame: stageItem(obj(item, "frame")), Event: obj(item, "event")}
}
func stageItem(frame *jsonx.Object) common.SSEFrame {
	return common.SSEFrame{Type: common.SSEFrameType(textField(frame, "type")), Event: frame.Field("event"), Data: textField(frame, "data")}
}

func stageWireValue(v any) (any, bool) {
	switch x := v.(type) {
	case common.BufferedHTTPBody:
		return bodyValue(x), true
	case p.Result[core.RawResponse]:
		return rawValue(x), true
	case p.Result[core.FramedResponse]:
		return framedValue(x), true
	case common.SSEFrame:
		return sseValue(x), true
	case openaicommon.StreamItem:
		return object("frame", sseValue(x.Frame), "event", x.Event), true
	case *openaiaudio.TranscriptionRequest:
		return object("entries", partValues(x.Entries)), true
	case *openaiimages.EditsRequest:
		return editsValue(x), true
	case *decision.Request:
		o, _ := decisionRequestValue("", x, nil)
		return obj(asObject(o), "request"), true
	case *decision.Response:
		o, _ := decisionResponseValue(x, nil)
		return o, true
	case *rerank.Request:
		return rerankRequestValue(x), true
	case *rerank.Response:
		return rerankResponseValue(x), true
	}
	return nil, false
}

type carriedField struct {
	value     any
	resources []any
}

func carryField(value any, resources []any) any {
	var err error
	switch v := value.(type) {
	case p.Result[core.RawResponse]:
		err = p.CarryResources(&v, resources)
		value = v
	case p.Result[core.FramedResponse]:
		err = p.CarryResources(&v, resources)
		value = v
	case core.OperationResult:
		err = p.CarryResources(&v, resources)
		value = v
	default:
		err = p.CarryResources(value, resources)
	}
	if err != nil {
		panic(err)
	}
	return value
}
