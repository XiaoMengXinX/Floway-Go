package host

import (
	"context"
	"errors"
	"testing"

	gwcatalog "github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	dp "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func TestPipelineStagesHTTP(t *testing.T) {
	g := pluginGraph(t, testRealm(t), `
 const M=h("@floway-dev/gateway-data-plane/pipeline-stages"),key="inbound.http.response";
 const headers=[["Connection","close"],["X-A","1"],["content-TYPE","old"],["Set-Cookie","a"],["X-A","2"]];
 const kept=M.filterResponseHeaders(headers);
 check(kept.length===3&&kept[1]===headers[2]&&kept[2]===headers[4],"filter order");
 check(M.protocolError===U.protocolError,"protocolError");
 const failure=M.gatewayOperationError(503,"retry",headers);
 check(!failure.ok&&failure.error.kind==="raw"&&failure.error.head.headers===headers&&failure.error.body.text==="retry","operation error");
 let auth;
 const wrap=defineStep({name:"wrap",response:{needs:{[key]:required()},provides:{[key]:required()}},async execute(r,s){
  auth=s.services.auth;
  const out=await s.next(r),v=out[key];
  check(v.head.status===409,"status");
  if(v.body.kind==="gateway_error")return out;
  check(v.body instanceof Uint8Array,"encoded body");
  check(JSON.stringify(v.head.headers)===JSON.stringify([headers[1],headers[4],["content-type","application/json"]]),"filtered headers");
  const updated=M.withInboundHttpResponseHeaders(v,[["X-Updated","yes"]]);
  check(updated.body===v.body&&updated.head!==v.head&&v.head.headers.length===3,"replace headers");
  return {[key]:updated}
 }});
 const end=defineTerminal({name:"end",request:{payload:required()},response:{[key]:required()},execute(r,s){
  check(auth.apiKey.id==="fixture"&&auth===s.services.auth,"auth");
  return r.payload.reject?{[key]:M.gatewayHttpError(409,"denied",headers)}:M.jsonErrorHttpResponse(409,{error:"冲突"},headers)
 }});
 return compile(pipeline([wrap,end],req,{[key]:required}))`)
	for _, reject := range []bool{false, true} {
		svc := &dp.GatewayServices{Auth: &dp.GatewayAuth{APIKey: &repo.APIKey{ID: "fixture"}}}
		out := runNative(t, g, p.AssertAlways, gatewayRequest(object("reject", reject)), svc)
		v := dp.InboundHTTPResponseKey.Get(out)
		if reject {
			if v.GatewayError == nil || *v.GatewayError != "denied" || len(v.Head.Headers) != 5 {
				t.Fatal(v)
			}
		} else if v.Body.Kind != common.BodyBytes || string(v.Body.Bytes) != `{"error":"冲突"}` || len(v.Head.Headers) != 1 || v.Head.Headers[0].Name != "X-Updated" {
			t.Fatal(v)
		}
	}
}

func TestPipelineStagesStream(t *testing.T) {
	g := pluginGraph(t, testRealm(t), `
 const M=h("@floway-dev/gateway-data-plane/pipeline-stages"),key="inbound.http.response";
 const wrap=defineStep({name:"wrap",response:{needs:{[key]:required()},provides:{[key]:required()}},async execute(r,s){
  const v=(await s.next(r))[key];
  check(P.isStream(v.body),"response stream");
  return {[key]:M.withInboundHttpResponseHeaders(v,[])}
 }});
 const end=defineTerminal({name:"end",response:{[key]:required()},execute(r,s){
  const body=createStream(s,async function*(){yield ok(new Uint8Array([1,2]))});
  return {[key]:M.inboundHttpResponseValue({status:200,headers:[]},body)}
 }});
 return compile(pipeline([wrap,end],req,{[key]:required}))`)
	h, out := runNativeHost(t, g, p.AssertAlways, gatewayRequest(object()), &core.UpstreamServices{})
	reader, err := dp.InboundHTTPResponseKey.Get(out).Bytes.Open(h)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for item, err := range reader.All() {
		count++
		if err != nil || !item.OK() || string(item.Value) != "\x01\x02" {
			t.Fatal(item, err)
		}
	}
	if count != 1 {
		t.Fatalf("got %d chunks", count)
	}
}

func TestPipelineStagesFields(t *testing.T) {
	g := pluginGraph(t, testRealm(t), `
 const body="inbound.http.body",raw="inbound.http.raw";
 const fields={[body]:required(),[raw]:required(),candidates:required()};
 const end=defineTerminal({name:"end",request:fields,response:fields,execute(r){
  check(r[raw]===null,"null raw body");
  check(r[body].parts[0].value==="value","multipart");
  check(r.candidates[0].upstream.id==="mock"&&r.candidates[0].rules.test,"candidate");
  return {[raw]:null,[body]:{kind:"json",value:{ok:true}},candidates:r.candidates.slice(1)}
 }});
 return compile(pipeline([end],{[body]:required,[raw]:required,candidates:required},{[body]:required,[raw]:required,candidates:required}))`)
	req := p.NewRecord(dp.InboundHTTPRaw.Of(nil), dp.InboundHTTPBody.Of(dp.HTTPRequestBody{Kind: dp.BodyMultipart, Parts: []common.HTTPMultipartPart{{Name: "name", Value: "value"}}}), dp.Candidates.Of([]gwcatalog.ModelCandidate{{Upstream: &shared.UpstreamSnapshot{ID: "mock"}, Model: object(), Rules: object("test", true)}}))
	out := runNative(t, g, p.AssertAlways, req, &core.UpstreamServices{})
	b := dp.InboundHTTPBody.Get(out)
	if dp.InboundHTTPRaw.Get(out) != nil || b.Kind != dp.BodyJSON || asObject(b.Value).Field("ok") != true || len(dp.Candidates.Get(out)) != 0 {
		t.Fatal(out)
	}
}

func TestPipelineStagesRawBody(t *testing.T) {
	g := pluginGraph(t, testRealm(t), `
 const raw="inbound.http.raw",limit="inbound.http.maxBodyBytes";
 const end=defineTerminal({name:"read",request:{[raw]:required()},response:{[limit]:required()},async execute(r,s){
  const reader=s.open(r[raw]);
  const first=await reader.next(),last=await reader.next();
  check(first.value.value[0]===42,"raw bytes");
  check(last.value.error.kind==="read_error"&&last.value.error.error.message==="broken","read error");
  check((await reader.next()).done,"stream end");
  return {[limit]:64}
 }});
 return compile(pipeline([end],{[raw]:required},{[limit]:required}))`)
	h := p.NewHost(t.Context(), p.HostOptions{Assertions: p.AssertAlways})
	defer h.Close()
	raw, err := p.NewStream(&h.Scope, p.StreamOptions{}, func(_ context.Context, _ *p.Scope, y p.Yield[[]byte]) error {
		y.Ok([]byte{42})
		y.Err(errors.New("broken"))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	call := h.Run(g, p.NewRecord(dp.InboundHTTPRaw.Of(&raw)), &core.UpstreamServices{})
	defer h.Cancel(call)
	out, err := call.Wait()
	if err != nil {
		t.Fatal(err)
	}
	if integer(dp.MaxBodyBytes.Get(out)) != 64 {
		t.Fatal(out)
	}
}
