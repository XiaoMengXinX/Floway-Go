package host

import (
	gwcatalog "github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	dp "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

const pipelineStagesSource = `
{
 const blocked=new Set(["connection","keep-alive","proxy-authenticate","proxy-authorization","te","trailer","transfer-encoding","upgrade","content-length","content-encoding","set-cookie","set-cookie2"]);
 const filterResponseHeaders=(headers,options={})=>P.filterHeaders(headers,name=>{
  const key=name.toLowerCase();
  return !blocked.has(key)&&!(options.stripContentType===true&&key==="content-type")
 });
 const inboundHttpResponseValue=(head,body)=>carryResources({head,body},streams.has(body)?body:undefined);
 Object.assign(modules["@floway-dev/gateway-data-plane/pipeline-stages"],{
  filterResponseHeaders,
  gatewayHttpError:(status,message,headers=[])=>inboundHttpResponseValue({status,headers},{kind:"gateway_error",message}),
  gatewayOperationError:(status,message,headers=[])=>U.rawError({status,headers},{kind:"text",text:message}),
  inboundHttpResponseValue,
  jsonErrorHttpResponse:(status,body,headers=[])=>{
   const filtered=filterResponseHeaders(headers,{stripContentType:true});
   const head={status,headers:setHeader(filtered,"content-type","application/json")};
   return {"inbound.http.response":inboundHttpResponseValue(head,new TextEncoder().encode(JSON.stringify(body)))}
  },
  protocolError:U.protocolError,
  withInboundHttpResponseHeaders:(response,headers)=>inboundHttpResponseValue({...response.head,headers},response.body)
 })
}
`

func inboundBodyValue(b dp.HTTPRequestBody) *jsonx.Object {
	o := object("kind", string(b.Kind))
	switch b.Kind {
	case dp.BodyJSON:
		o.Define("value", b.Value)
	case dp.BodyMultipart:
		o.Set("parts", partValues(b.Parts))
	}
	return o
}

func inboundBody(o *jsonx.Object) dp.HTTPRequestBody {
	b := dp.HTTPRequestBody{Kind: dp.InboundBodyKind(textField(o, "kind"))}
	switch b.Kind {
	case dp.BodyJSON:
		b.Value = o.Field("value")
	case dp.BodyMultipart:
		b.Parts = multipartParts(array(o, "parts"))
	}
	return b
}

func inboundResponseValue(r dp.HTTPResponseValue) (*jsonx.Object, error) {
	var body any
	switch {
	case r.GatewayError != nil:
		body = object("kind", "gateway_error", "message", *r.GatewayError)
	case r.Bytes != nil:
		body = *r.Bytes
	default:
		data, _, err := dp.SerializeBufferedHTTPResponseBody(r.Body)
		if err != nil {
			return nil, err
		}
		if data != nil {
			body = data
		}
	}
	return object("head", headObject(r.Head), "body", body), nil
}

func inboundResponse(o *jsonx.Object) dp.HTTPResponseValue {
	r := dp.HTTPResponseValue{Head: readHead(obj(o, "head"))}
	switch body := o.Field("body").(type) {
	case nil:
		r.Body.Kind = common.BodyNone
	case *jsonx.Object:
		message := textField(body, "message")
		r.GatewayError = &message
	case []byte:
		r.Body = common.BufferedHTTPBody{Kind: common.BodyBytes, Bytes: body}
	default:
		r.Bytes = stageStream[[]byte](body)
	}
	return r
}

func candidateValue(c gwcatalog.ModelCandidate) *jsonx.Object {
	o := object("upstream", snapshot(c.Upstream), "model", c.Model)
	if c.Rules != nil {
		o.Set("rules", c.Rules)
	}
	return o
}

func stageCandidate(o *jsonx.Object) gwcatalog.ModelCandidate {
	return gwcatalog.ModelCandidate{Upstream: readSnapshot(obj(o, "upstream")), Model: obj(o, "model"), Rules: obj(o, "rules")}
}

func stageCandidates(a *jsonx.Array) []gwcatalog.ModelCandidate {
	out := make([]gwcatalog.ModelCandidate, a.Len())
	for i, v := range a.All() {
		out[i] = stageCandidate(asObject(v))
	}
	return out
}

func translationMetaValue(meta dp.UpstreamTranslationMeta) *jsonx.Object {
	o := object("targetApi", meta.TargetAPI)
	if e := meta.ErrorEnvelope; e != nil {
		pairs := jsonx.NewArray()
		for _, h := range e.Headers {
			pairs.Append(jsonx.NewArray(h.Name, h.Value))
		}
		var body any
		if e.Body != nil {
			body = e.Body
		}
		o.Set("errorEnvelope", object("status", e.Status, "headers", pairs, "body", body))
	}
	return o
}

func stageTranslationMeta(o *jsonx.Object) dp.UpstreamTranslationMeta {
	meta := dp.UpstreamTranslationMeta{TargetAPI: textField(o, "targetApi")}
	if e := obj(o, "errorEnvelope"); e != nil {
		envelope := &dp.ErrorEnvelope{Status: integer(e.Field("status"))}
		envelope.Body, _ = e.Field("body").([]byte)
		for _, v := range array(e, "headers").All() {
			pair := asArray(v)
			envelope.Headers = append(envelope.Headers, contracts.DumpHeader{Name: str(pair.At(0)), Value: str(pair.At(1))})
		}
		meta.ErrorEnvelope = envelope
	}
	return meta
}

func pipelineStageFields(o *jsonx.Object) error {
	for key, v := range o.All() {
		switch x := v.(type) {
		case *p.Stream[[]byte]:
			if x == nil {
				o.Define(key, nil)
			}
		case dp.UpstreamTranslationMeta:
			o.Set(key, translationMetaValue(x))
		case dp.HTTPRequestBody:
			o.Set(key, inboundBodyValue(x))
		case dp.HTTPResponseValue:
			value, err := inboundResponseValue(x)
			if err != nil {
				return err
			}
			o.Set(key, value)
		case gwcatalog.ModelCandidate:
			o.Set(key, candidateValue(x))
		case []gwcatalog.ModelCandidate:
			a := jsonx.NewArray()
			for _, c := range x {
				a.Append(candidateValue(c))
			}
			o.Set(key, a)
		}
	}
	return nil
}
