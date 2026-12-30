package host

import "testing"

func TestStreamPullAfterErr(t *testing.T) {
	ctx := t.Context()
	fn, err := testRealm(t).run(ctx, "evaluate", `(async (h,after)=>{
 const {createHostScope,createStream,err,ok}=h("@floway-dev/pipeline");
 const scope=createHostScope();
 try{
  const failure=new Error("failed");
  failure.details={failure,get body(){throw new Error("unexpected property read")}};
  let resumed=false;
  const reader=scope.open(createStream(scope,async function*(){
   yield err(failure);
   resumed=true;
   yield after?ok(1):42
  }));
  const first=await reader.next();
  if(first.done||first.value.ok||resumed)throw new Error("producer advanced past Err before next read");
  if(first.value.error!==failure)throw new Error("lost Error identity");
  try{await reader.next()}catch(e){return e.message}
 }finally{await scope.close()}
})`)
	if err != nil {
		t.Fatal(err)
	}
	for _, validResult := range []bool{false, true} {
		got, err := Call(ctx, &Function{fn.(*Reference)}, nil, ServerImport, validResult)
		if err != nil || got != "Stream yielded a value after terminal Err" {
			t.Fatalf("second read (Result=%t) = %v, error = %v", validResult, got, err)
		}
	}
}

func TestStreamErrResource(t *testing.T) {
	ctx := t.Context()
	fn, err := testRealm(t).run(ctx, "evaluate", `(async (h,property)=>{
 const {createHostScope,createStream,err}=h("@floway-dev/pipeline");
 const scope=createHostScope();
 try{
  const body=createStream(scope,async function*(){
   const failure=new Error("failed");
   failure[property]={body};
   yield err(failure)
  });
  await scope.open(body).next()
 }finally{await scope.close()}
})`)
	if err != nil {
		t.Fatal(err)
	}
	for _, property := range []string{"cause", "response"} {
		if _, err := Call(ctx, &Function{fn.(*Reference)}, nil, ServerImport, property); err == nil || err.Error() != "Undeclared resource discovered inside value" {
			t.Errorf("%s: first read error = %v", property, err)
		}
	}
}

func TestStreamCustodyAndIteration(t *testing.T) {
	ctx := t.Context()
	fn, err := testRealm(t).run(ctx, "evaluate", `(async h=>{
 const {createHostScope,createStream,ok}=h("@floway-dev/pipeline");
 const scope=createHostScope();
 try{
  const src=createStream(scope,async function*(){yield ok(1);yield ok(2)});
  const relay=createStream(scope,async function*(s){
   const reader=s.open(src);
   for await(const item of reader){yield item;break}
   yield* reader
  },{moveResources:[src]});
  let rejected=false;
  try{scope.open(src)}catch(e){rejected=true}
  if(!rejected)throw new Error("source custody did not move");
  const out=[];
  for await(const item of scope.open(relay))out.push(item.value);
  if(out.join()!=="1,2")throw new Error("early iteration exit discarded the source");
  let badCall;
  try{createStream(scope,async function*(){},{moveCalls:[Promise.resolve()]})}catch(e){badCall=e}
  if(!badCall?.message.includes("Invalid or already-cancelled call"))throw new Error("unknown call")
 }finally{await scope.close()}
})`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Call(ctx, &Function{fn.(*Reference)}, nil, ServerImport); err != nil {
		t.Fatal(err)
	}
}

func TestStreamAbortAndPendingRead(t *testing.T) {
	ctx := t.Context()
	fn, err := testRealm(t).run(ctx, "evaluate", `(async h=>{
 const {createHostScope,createStream,ok}=h("@floway-dev/pipeline");
 const controller=new AbortController(),failures=[];
 const scope=createHostScope({signal:controller.signal,onBackgroundError:e=>failures.push(e)});
 try{
  const reader=scope.open(createStream(scope,async function*(s){
   yield ok(1);
   if(!s.signal.aborted)throw new Error("stale producer signal");
   throw new Error("pending pull")
  }));
  await reader.next();
  controller.abort();
  const pending=reader.next();
  reader.discard();
  const message=await pending.then(()=>"unexpected success",e=>e.message);
  await scope.drainBackground();
  if(message!=="pending pull")throw new Error(message);
  if(failures.length)throw failures[0]
 }finally{await scope.close()}
})`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Call(ctx, &Function{fn.(*Reference)}, nil, ServerImport); err != nil {
		t.Fatal(err)
	}
}
