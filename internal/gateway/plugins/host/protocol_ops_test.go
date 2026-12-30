package host

import (
	"testing"

	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
)

func TestProtocolOps(t *testing.T) {
	for _, tc := range []struct{ name, source string }{
		{"errors", `
  const openai={error:{message:"bad"}},responses={type:"error",message:"bad"};
  const anthropic={type:"error",error:{type:"invalid_request_error",message:"bad"}};
  const gemini={error:{code:400,status:"INVALID_ARGUMENT",message:"bad"}};
  const errors={
   openaiChatCompletions:openai,openaiResponses:responses,anthropicMessages:anthropic,anthropicMessagesCountTokens:anthropic,
   geminiGenerateContent:gemini,geminiGenerateContentCountTokens:gemini,openaiCompletions:openai,openaiEmbeddings:openai,
   openaiImagesGenerations:openai,openaiImagesEdits:openai,openaiAudioTranscriptions:openai,alphaSearch:openai
  };
  check(Object.isFrozen(ops)&&Object.keys(ops).length===14,"operation table");
  for(const [name,op] of Object.entries(ops)){
   check(typeof op.slug==="string",name);
   if(!(name in errors)){check(!("decodeError" in op),name);continue}
   const value=errors[name];
   check(op.decodeError(json(value)).error===value,name+" error identity");
   check(op.decodeError(json({error:{}}))===null&&op.decodeError({kind:"text",text:JSON.stringify(value)})===null,name+" invalid");
  }
  check(ops.openaiResponses.decodeError(json(openai)).error===openai,"responses envelope");
  check(ops.geminiGenerateContent.decodeError(json([gemini])).error===gemini,"gemini envelope");
  check(ops.geminiGenerateContent.decodeError(json([gemini,gemini]))===null,"multiple errors");
  check(ops.anthropicMessages.decodeError(json(openai))===null,"anthropic envelope");
`},
		{"scalars", `
  const value={usage:{}},body=json(value);
  const objects=["anthropicMessagesCountTokens","geminiGenerateContentCountTokens","openaiCompletions",
   "openaiEmbeddings","openaiImagesGenerations","openaiImagesEdits"];
  const pass=["openaiAudioTranscriptions","alphaSearch"];
  const scalar=[...objects,...pass,"decision","rerank"];
  for(const [name,op] of Object.entries(ops))check(("decodeScalar" in op)===scalar.includes(name),name);
  for(const name of objects){
   const result=ops[name].decodeScalar(body,ctx);
   check(result.ok&&result.value===value,name+" object identity");
   const e=contract(ops[name].decodeScalar(json([]),ctx),"Upstream returned non-object JSON (201): []");
   check(e.bodySnippet==="[]"&&!("cause" in e),name+" snippet")
  }
  const bytes={kind:"bytes",bytes:Uint8Array.of(1,2)};
  for(const name of pass)check(ops[name].decodeScalar(bytes,ctx).value===bytes,name+" body identity");
  for(const name of ["decision","rerank"]){
   let thrown;
   try{ops[name].decodeScalar(bytes,ctx)}catch(e){thrown=e}
   check(thrown?.message==="Model m has no "+name+" target",name+" target")
  }
  ctx.req.model.decisionTarget={protocol:"typesafe-systemone"};
  ctx.req.model.rerankTarget={protocol:"cohere-v2"};
  const decision={answers:{q:{type:"noul",noul:0.5}},usage:{input_tokens:4}};
  const d=ops.decision.decodeScalar(json(decision),ctx);
  check(d.ok&&d.value.raw===decision&&d.value.answers[0].name==="q"&&d.value.usage.inputTokens===4,"decision");
  decision.usage.input_tokens_details={cached_tokens:5};
  const invalid=contract(ops.decision.decodeScalar(json(decision),ctx),"cache token counts exceed inclusive input tokens: 4 - 5 - 0");
  check(invalid.cause instanceof RangeError&&invalid.cause.message===invalid.message,"decision usage");
  contract(ops.decision.decodeScalar(json(null),ctx),"Decision response body must be an object");
  const rerank={results:[{index:2,relevance_score:0.75}],meta:{billed_units:{search_units:1}}};
  const r=ops.rerank.decodeScalar(json(rerank),ctx);
  check(r.ok&&r.value.raw===rerank&&r.value.searchUnits===1&&r.value.results[0].relevanceScore===0.75,"rerank");
  const bad=contract(ops.rerank.decodeScalar(json({}),ctx),"results must be an array");
  check(bad.cause instanceof Error&&bad.bodySnippet==="{}","rerank error");
  const text=contract(ops.rerank.decodeScalar({kind:"text",text:"bad"},ctx),"Rerank response body must be valid JSON");
  check(!("cause" in text)&&text.bodySnippet==="bad","rerank text");
  function contract(r,msg){
   check(!r.ok&&r.error.kind==="transport"&&r.error.head===head,msg);
   const e=r.error.error;
   check(e instanceof U.UpstreamContractError&&e.message===msg&&e.headers===head.headers&&e.status===201&&e.contentType==="application/json",String(e));
   return e
  }
`},
		{"streams", `
  const fixtures={
   openaiChatCompletions:{choices:[{index:0,finish_reason:"stop"}]},openaiResponses:{type:"response.created"},
   anthropicMessages:{type:"message_stop"},geminiGenerateContent:{candidates:[]},openaiCompletions:{choices:[{text:"hello"}]},
   openaiImagesGenerations:{type:"image_generation.completed"},openaiImagesEdits:{type:"image_edit.completed"},
   openaiAudioTranscriptions:{type:"transcript.text.done",text:"hi"}
  };
  for(const [name,op] of Object.entries(ops)){
   check(("decodeStream" in op)===(name in fixtures),name);
   if(!(name in fixtures))continue;
   const event=fixtures[name],f=frame(JSON.stringify(event));
   const decode=op.decodeStream(ctx);
   const values=await collect(decode([f,frame("[DONE]")],new AbortController().signal));
   check(values.length===1&&values[0].ok,name+" event");
   const v=values[0].value;
   if(name==="openaiResponses")check(v.sequence_number===0&&v.type===event.type,name);
   else if(name.startsWith("openaiImages")||name==="openaiAudioTranscriptions")check(v.frame===f.value&&v.event.type===event.type,name);
   else check(JSON.stringify(v)===JSON.stringify(event),name);
  }
  ctx.req.payload.n=2;
  const chat=ops.openaiChatCompletions.decodeStream(ctx);
  ctx.req.payload.n=1;
  const first=frame(JSON.stringify(fixtures.openaiChatCompletions));
  const results=await collect(chat([first]));
  check(results.length===2&&results[1].error.kind==="incomplete","captured n");
  const done=await collect(chat([first,frame('{"choices":[{"index":1,"finish_reason":"stop"}]}')]));
  check(done.length===2&&done.every(x=>x.ok),"both choices");
`},
		{"streamErrors", `
  const decode=ops.openaiCompletions.decodeStream(ctx);
  const failure={kind:"transport",error:new Error("read")};
  const [transport]=await collect(decode([P.err(failure)]));
  check(!transport.ok&&transport.error.kind==="transport"&&transport.error.error===failure,"transport identity");
  const [bad]=await collect(decode([frame("  {  ")]));
  check(bad.error.kind==="parse"&&bad.error.raw==="{"&&bad.error.cause instanceof SyntaxError,"parse");
  const [array]=await collect(decode([frame("[]")]));
  check(array.error.kind==="parse"&&!("cause" in array.error),"non-object");
  const controller=new AbortController(),reason={stop:true};
  let reads=0,closed=false,notify;
  const finished=new Promise(resolve=>notify=resolve);
  async function* input(){try{reads++;yield frame("{}");reads++;yield frame("{}")}finally{closed=true;notify()}}
  for await(const r of decode(input())){check(r.ok,"first");break}
  await finished;
  check(reads===1&&closed,"early close");
  closed=false;
  const reader=decode(input());
  await reader.next();
  await reader.return();
  check(reads===2&&closed,"return");
  async function* late(){controller.abort(reason);yield frame("{}");yield frame("invalid")}
  const lateResults=await collect(decode(late(),controller.signal));
  check(lateResults[0].ok&&lateResults[1].error.kind==="aborted"&&lateResults[1].error.reason===reason,"late abort");
  const [aborted]=await collect(decode(input(),controller.signal));
  check(aborted.error.kind==="aborted"&&aborted.error.reason===reason&&reads===2,"initial abort");
  for(const exception of [new Error("source"),{code:7}]){
   async function* throws(){throw exception}
   let caught;
   try{await collect(decode(throws()))}catch(e){caught=e}
   check(caught===exception,"source exception "+String(exception));
  }
`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			module, err := testRealm(t).load(ctx, "file:///ops/index.mjs", plugins.LoadOptions{
				PluginID: "ops", HostImport: ServerImport,
				Source: `export default resolve=>({
 async setup(){
  const U=resolve("@floway-dev/upstream"),ops=U.PROTOCOL_OPS,P=resolve("@floway-dev/pipeline");
  const head={status:201,headers:[["Content-Type","application/json"]]},ctx={head,req:{model:{id:"m"},payload:{}}};
  const check=(ok,label)=>{if(!ok)throw Error(label)};
  const json=value=>({kind:"json",value}),frame=data=>P.ok({type:"sse",data});
  async function collect(src){const a=[];for await(const item of src)a.push(item);return a}
` + tc.source + `
 }
})`,
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := module.Setup(ctx, object()); err != nil {
				t.Fatal(err)
			}
		})
	}
}
