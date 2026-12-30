package host

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func sessionBranch(_ context.Context, a []any) (any, error) {
	o := asObject(a[0])
	resolve := func(k string, input core.SessionInput) (any, error) {
		data := object("upstream", snapshot(input.Upstream), "model", input.Model)
		data.Assign(recordObject(input.Extra))
		return syncMethod(o, k, data)
	}
	return core.NewResponsesSessionBranch(core.ResponsesSessionOptions{
		Name: textField(o, "name"), Needs: spec(o.Field("needs")),
		RetentionSeconds: func(in core.SessionInput) (float64, error) {
			v, err := resolve("resolveRetentionSeconds", in)
			n, _ := jsonx.ReadFinite(v)
			return n, err
		},
		ScopeKey: func(in core.SessionInput) (string, error) {
			v, err := resolve("resolveScopeKey", in)
			return str(v), err
		},
		WebSocketEnabled: func(in core.SessionInput) (bool, error) {
			v, err := resolve("resolveWebSocketEnabled", in)
			return v == true, err
		},
	}), nil
}

func webSocketStage(_ context.Context, a []any) (any, error) {
	return core.NewSendResponsesWebSocketStage(webSocketOptions(asObject(a[0]))), nil
}

func webSocketOptions(o *jsonx.Object) core.SendResponsesWebSocketOptions {
	opts := core.SendResponsesWebSocketOptions{
		Name: textField(o, "name"), Needs: spec(o.Field("needs")), SupportsGracefulInterrupt: o.Field("supportsGracefulInterrupt") == true,
		Build: func(input core.BuildInput) (core.WebSocketMessage, error) {
			data := object("upstream", snapshot(input.Upstream), "model", input.Model, "payload", input.Payload, "headers", headerArray(input.Headers))
			data.Assign(recordObject(input.Extra))
			v, err := syncMethod(o, "build", data)
			req := asObject(v)
			return core.WebSocketMessage{URL: textField(req, "url"), Headers: headers(req.Field("headers")), Message: obj(req, "message")}, err
		},
	}
	if hasHook(o, "resolveMaxMessageBytes") {
		opts.MaxMessageBytes = func(lines []httpx.HeaderLine) (int64, bool) {
			entries := jsonx.NewArray()
			for _, h := range lines {
				entries.Append(jsonx.NewArray(h.Name, h.Value))
			}
			v, err := syncMethod(o, "resolveMaxMessageBytes", entries)
			if err != nil {
				panic(err)
			}
			return jsonx.ReadSafeInteger(v)
		}
	}
	if hasHook(o, "createControlEventHandler") {
		opts.NewControlEventHandler = func(u *shared.UpstreamSnapshot) core.ControlEventHandler {
			fn, err := syncMethod(o, "createControlEventHandler", object("upstream", snapshot(u)))
			if err != nil {
				panic(err)
			}
			if fn == nil || fn == jsonx.Undefined {
				return nil
			}
			return func(event *jsonx.Object, detach core.DetachFunc) (bool, error) {
				v, err := CallSync(context.Background(), fn, jsonx.Undefined, event, callback(func(_ context.Context, args []any) (any, error) {
					return jsonx.Undefined, detach(func() { _, _ = Call(context.Background(), args[0], jsonx.Undefined) })
				}))
				return v == true, err
			}
		}
	}
	return opts
}

func bufferedBody(o *jsonx.Object) common.BufferedHTTPBody {
	b, _ := o.Field("bytes").([]byte)
	return common.BufferedHTTPBody{Kind: common.BodyKind(textField(o, "kind")), Value: o.Field("value"), Text: textField(o, "text"), Bytes: b}
}
func bodyValue(body common.BufferedHTTPBody) *jsonx.Object {
	o := object("kind", string(body.Kind))
	switch body.Kind {
	case common.BodyJSON:
		o.Set("value", body.Value)
	case common.BodyText:
		o.Set("text", body.Text)
	case common.BodyBytes:
		o.Set("bytes", body.Bytes)
	}
	return o
}
func serviceBindings() *jsonx.Object {
	return object("session", callback(sessionBranch), "ws", callback(webSocketStage),
		"parse", callback(func(_ context.Context, a []any) (any, error) {
			typ := str(a[1])
			if data, ok := a[0].([]byte); ok {
				return bodyValue(core.ParseBufferedBody(data, typ)), nil
			}
			return bodyValue(core.ParseBufferedBody(str(a[0]), typ)), nil
		}),
		"snippet", callback(func(_ context.Context, a []any) (any, error) {
			return core.FormatBodySnippet(bufferedBody(asObject(a[0])), integer(a[1])), nil
		}),
		"decode", callback(func(_ context.Context, a []any) (any, error) {
			h := asObject(a[1])
			_, err := core.DecodeJSONObject(bufferedBody(asObject(a[0])), core.ResponseHead{Status: integer(h.Field("status")), Headers: headers(h.Field("headers"))})
			if e, ok := err.(*core.ContractError); ok {
				out := object("message", e.Message, "bodySnippet", e.BodySnippet, "contentType", nil)
				set(out, "contentType", e.ContentType)
				return out, nil
			}
			return nil, err
		}),
		"decodeOpaque", callback(func(_ context.Context, a []any) (any, error) {
			v := core.DecodeOpaqueValue(str(a[0]))
			return object("bytes", v.Bytes, "origin", string(v.Origin)), nil
		}),
		"encodeOpaque", callback(func(_ context.Context, a []any) (any, error) {
			v := core.OpaqueValue{Bytes: a[0].([]byte), Origin: core.OpaqueOrigin(str(a[1]))}
			return v.Encode()
		}),
		"append", callback(func(_ context.Context, a []any) (any, error) {
			var original *core.OpaqueValue
			if v := asObject(a[0]); v != nil {
				original = &core.OpaqueValue{Bytes: v.Field("bytes").([]byte), Origin: core.OpaqueOrigin(textField(v, "origin"))}
			}
			return core.AppendOpaqueTrailer(original, a[1].([]byte))
		}),
		"split", callback(func(_ context.Context, a []any) (any, error) {
			original, trailer, ok := core.SplitOpaqueTrailer(str(a[0]), integer(a[1]))
			if !ok {
				return nil, nil
			}
			return object("original", original, "trailer", trailer), nil
		}))
}

const serviceSource = `
function createAttemptRetentionController(options){
 const {scopeSignal,clientSignal}=options;
 const controller=new AbortController(),signal=controller.signal;
 let armed=false,retained=false,disposed=false,timer;
 function abort(reason){
  clearTimeout(timer);
  controller.abort(reason)
 }
 function scopeAborted(){
  if(!armed||!clientSignal.aborted)return abort(scopeSignal.reason);
  retained=true;
  timer=setTimeout(()=>{
   const reason=new Error("Client disconnect drain timeout");
   abort(reason);
   options.onTimeout?.(reason)
  },options.drainTimeoutMs);
  options.onRetained?.()
 }
 if(scopeSignal.aborted)scopeAborted();
 else scopeSignal.addEventListener("abort",scopeAborted,{once:true});
 const control={
  get foregroundAborted(){return clientSignal.aborted},
  arm(){if(!disposed&&!signal.aborted)armed=true},
  disarm(){
   if(disposed)return;
   armed=false;
   if(clientSignal.aborted)abort(clientSignal.reason)
  }
 };
 return {signal,control,get retained(){return retained},abort,dispose(){
  if(disposed)return;
  disposed=true;
  scopeSignal.removeEventListener("abort",scopeAborted);
  clearTimeout(timer)
 }}
}
function createGracefulInterruptController(){
 let current;
 return {control:{register(f){current=f;return ()=>{if(current===f)current=undefined}}},
 trigger(callbacks){if(!current)return false;const f=current;current=undefined;f(callbacks);return true}}
}
function createUpstreamRuntimeRepo(source){
 return {upstreams:source.upstreams,async recordUpstreamMetric(upstreamId,name,labels,value,timestamp){
  if(!Number.isFinite(value)||!Number.isSafeInteger(timestamp)||timestamp<0)throw new TypeError("Invalid upstream metric observation");
  await source.upstreamMetrics.record({upstreamId,name,labels,value,timestamp})
 }}
}
function createManageOpenAIResponsesSessionBranch(options){
 const b=go.services.session({...options,needs:slots(options.needs)});
 b.to=targets=>graph("bind",b,typeof targets==="function"?targets():targets);
 return b
}
Object.assign(U,{createAttemptRetentionController,createGracefulInterruptController,createUpstreamRuntimeRepo,createManageOpenAIResponsesSessionBranch,
 createSendOpenAIResponsesWebSocketStage:options=>go.services.ws({...options,needs:slots(options.needs)}),
 parseBufferedHttpBody:(value,contentType)=>go.services.parse(value,contentType),
 formatBufferedBodySnippet:(body,max=1024)=>go.services.snippet(body,max),
 decodeJsonObjectFromBufferedBody:(body,head)=>{
  const e=go.services.decode(body,head);
  return e?err(new UpstreamContractError(e.message,{...head,...e})):ok(body.value)
 },
 decodeOpaqueValue:value=>go.services.decodeOpaque(value),
 encodeOpaqueValue:(data,origin)=>["base64","base64url","raw"].includes(origin)?go.services.encodeOpaque(data,origin):undefined,
 appendOpaqueTrailer:(original,trailer)=>go.services.append(original,trailer),
 splitOpaqueTrailer:(value,min=1)=>go.services.split(value,min)
});
`
