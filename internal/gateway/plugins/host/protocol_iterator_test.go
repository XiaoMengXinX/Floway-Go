package host

import "testing"

func TestProtocolIterator(t *testing.T) {
	r := testRealm(t)
	for _, tc := range []struct{ name, script string }{
		{"failure", `
 for(const failure of [{kind:"aborted",reason:42n},{kind:"aborted",get reason(){throw new Error("getter")}}]){
  const stream=decode([err(failure)]);
  const {value}=await stream.next();
  check(!value.ok&&value.error.kind==="transport"&&value.error.error===failure,"original failure");
  check((await stream.next()).done,"terminal error")
 }`},
		{"close", `
 for(const [start,item] of [
  [decode,frame],
  [h("@floway-dev/protocols/openai-completions").decodeOpenAICompletionsStream,frame],
  [h("@floway-dev/protocols/openai-responses").normalizeOpenAIResponsesStreamEvents,ok({event:{type:"response.created"}})],
  [h("@floway-dev/protocols/common").parseSSEStream,new TextEncoder().encode("data: {}\n\n")]
 ]){
  let closed=0;
  async function* source(){
   try{yield item}finally{await Promise.resolve();closed++;throw failure}
  }
  const stream=start(source());
  check(!(await stream.next()).done,"first item");
  const caught=await stream.return().catch(e=>e);
  check(closed===1&&caught===failure,"close: "+start.name+" closed="+closed+" caught="+String(caught))
 }`},
		{"break", `
 let closing,returns=0;
 async function* source(){
  try{yield frame}finally{await Promise.resolve();throw failure}
 }
 const stream=decode(source()),close=stream.return.bind(stream);
 // QuickJS calls return on break but does not await the resulting promise.
 stream.return=()=>{returns++;return closing=close()};
 try{for await(const value of stream)break}catch(e){check(e===failure,"break error")}
 check(returns===1&&await closing.catch(e=>e)===failure,"break return promise")`},
		{"done", `
 let closed=0;
 async function* source(){
  try{yield ok({type:"sse",data:"[DONE]"})}finally{closed++;throw failure}
 }
 const caught=await decode(source()).next().catch(e=>e);
 check(closed===1&&caught===failure,"sentinel close")`},
		{"return", `
 let returns=0;
 const src={
  [Symbol.asyncIterator](){return this},
  next(){return {value:frame,done:false}},
  return(){returns++;throw failure}
 };
 const stream=decode(src);
 await stream.next();
 check(await stream.return().catch(e=>e)===failure,"sync return error");
 check((await stream.return()).done&&returns===1,"return count");
 const thrown=decode(src);
 await thrown.next();
 const primary=new Error("primary");
 check(await thrown.throw(primary).catch(e=>e)===primary&&returns===2,"throw precedence");
 const empty=decode({...src,next(){return {done:true}}});
 for await(const value of empty){}
 check(returns===2,"return after exhaustion");
 const broken=decode({...src,next(){throw primary}});
 check(await broken.next().catch(e=>e)===primary&&returns===2,"next precedence")`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			fn, err := r.run(ctx, "evaluate", `(async h=>{
 const {ok,err}=h("@floway-dev/pipeline"),frame=ok({type:"sse",data:"{}"});
 const decode=h("@floway-dev/upstream").PROTOCOL_OPS.openaiCompletions.decodeStream();
 const check=(v,msg)=>{if(!v)throw new Error(msg)},failure={code:42n};
`+tc.script+`
})`)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Call(ctx, &Function{fn.(*Reference)}, nil, ServerImport); err != nil {
				t.Fatal(err)
			}
		})
	}
}
