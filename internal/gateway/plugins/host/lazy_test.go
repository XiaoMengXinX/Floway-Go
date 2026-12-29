package host

import (
	"context"
	"testing"

	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

func TestExternalText(t *testing.T) {
	ctx := t.Context()
	module, err := testRealm(t).load(ctx, "file:///external/index.mjs", plugins.LoadOptions{
		PluginID: "external", HostImport: ServerImport,
		Source: `export default resolve=>({
 async setup({echo}){
  const j=resolve("@floway-dev/json-shared");
  const chunk=(encoding,n)=>({kind:"blob",blob:{fileKey:"k",encoding,rawByteLength:n,textByteLength:n,jsonEscapedByteLength:n}});
  const a=j.createLazyText([chunk("utf8",1)]);
  const b=j.createLazyText([chunk("utf8",2),chunk("base64-binary",7)]);
  let reads=0;
  const store={async get(key){if(key!=="k")throw Error(key);reads++;return Uint8Array.of(65)}};
  const cache=new Map([["k\0utf8",Promise.resolve("cached")]]);
  if(await j.unspillLazyText(a,undefined,cache)!=="cached")throw Error("cache key");
  cache.clear();
  try{await j.unspillLazyText(a,undefined,cache);throw Error("accepted missing store")}catch(e){
   if(e.message!=="Cannot unspill LazyText without a fileStore"||cache.size)throw e
  }
  const sparse=new Array(5);sparse[2]=a;
  const expanded=await j.unspillAllLazyText(sparse,store);
  if(expanded.length!==5||expanded[2]!=="A"||0 in expanded||4 in expanded)throw Error("sparse positions");
  reads=0;
  const result=await j.unspillAllLazyText([a,b],store);
  if(reads!==2||result[0]!=="A"||result[1]!=="AQQ==")throw Error(JSON.stringify({reads,result}));
  const ref=echo(b).chunks[1].blob;
  if(Object.keys(ref).join()!=="fileKey,encoding,rawByteLength,textByteLength,jsonEscapedByteLength")throw Error(JSON.stringify(ref));
  try{await j.unspillLazyText(a,{get:()=>Uint8Array.of(255)})}catch(e){if(e instanceof TypeError)return;throw e}
  throw Error("accepted invalid UTF-8")
 }
})`,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := module.Setup(ctx, object("echo", callback(func(_ context.Context, args []any) (any, error) { return args[0], nil }))); err != nil {
		t.Fatal(err)
	}
}

func TestPluginRequestBody(t *testing.T) {
	if requestBody(nil).Kind != common.BodyNone {
		t.Fatal("absent body")
	}
	if b := requestBody(object("kind", "json", "value", "abc")); b.Kind != common.BodyJSON || b.Value != "abc" {
		t.Fatalf("JSON string: %+v", b)
	}
	text := jsonx.NewText(jsonx.BlobChunk(jsonx.BlobRef{FileKey: "k", Encoding: "base64-binary", RawByteLength: 1, TextByteLength: 4, JSONEscapedByteLength: 4}))
	b := requestBody(object("kind", "multipart", "parts", jsonx.NewArray(
		object("name", "p", "value", "first"),
		object("name", "p", "contentType", "image/png", "value", object("name", "x", "mediaType", "image/png", "lazyBase64", text, "byteLength", jsonx.Int(1))),
	)))
	if b.Kind != common.BodyMultipart || len(b.Parts) != 2 || b.Parts[0].Value != "first" || b.Parts[0].ContentType != nil {
		t.Fatalf("parts: %+v", b)
	}
	p := b.Parts[1]
	if p.Name != "p" || p.ContentType == nil || *p.ContentType != "image/png" || p.File == nil || p.File.Name != "x" || p.File.Lazy == nil || p.File.Lazy.ByteLength != 1 || p.File.Lazy.Base64.Chunks()[0].Blob.FileKey != "k" {
		t.Fatalf("upload: %+v", p)
	}
}

func TestJSONSharedSDK(t *testing.T) {
	ctx := t.Context()
	module, err := testRealm(t).load(ctx, "file:///json-shared/index.mjs", plugins.LoadOptions{
		PluginID: "json-shared", HostImport: ServerImport,
		Source: `export default resolve=>({
 setup({echo}){
  const j=resolve("@floway-dev/json-shared");
  const check=(ok,name)=>{if(!ok)throw Error(name)};
  const throws=(f,message)=>{
   try{f()}catch(e){check(e instanceof TypeError&&e.message===message,String(e));return}
   throw Error("expected "+message)
  };
  const inline=text=>({kind:"inline",text}),blob={fileKey:"x",encoding:"utf8",rawByteLength:1,textByteLength:1,jsonEscapedByteLength:1};
  check(j.createLazyText([])===""&&j.createLazyText([inline("a"),inline(""),inline("b")])==="ab","inline");
  const rope=j.createLazyText([inline("a"),inline(""),inline("b"),{kind:"blob",blob}]);
  blob.fileKey="changed";
  const proto=Object.getPrototypeOf(rope);
  check(Object.getPrototypeOf(proto)===null&&Object.isFrozen(proto),"prototype");
  for(const x of [rope,echo(rope),j.concatTextValues(rope,"")]){
   check(j.isLazyText(x)&&j.isLazyText({...x})&&!j.isLazyText({chunks:x.chunks})&&!j.isJsonObject(x),"brand");
   const symbols=Object.getOwnPropertySymbols(x);
   check(symbols.length===1&&symbols[0].description==="floway.lazyText"&&x[symbols[0]]===true,"symbol");
   check(Object.getPrototypeOf(x)===proto&&Object.prototype.toString.call(x)==="[object LazyText]","tag");
   check(Object.keys(x).join()==="chunks"&&x.chunks.length===2&&x.chunks[0].text==="ab"&&x.chunks[1].blob.fileKey==="x","chunks");
   check([x,x.chunks,...x.chunks,x.chunks[1].blob].every(Object.isFrozen),"frozen");
   for(const f of [()=>String(x),()=>x+"",()=>Number(x),()=>` + "\u0060" + `value=${x}` + "\u0060" + `])
    throws(f,"Cannot coerce LazyText to a primitive; unspill it first");
   for(const f of [()=>JSON.stringify(x),()=>JSON.stringify({a:[x]}),()=>Response.json({x})])
    throws(f,"Cannot serialize LazyText with JSON.stringify; unspill or serialize via createLazyJsonBody");
   check(new TextDecoder().decode(j.encodeJsonBody(x))===JSON.stringify({chunks:x.chunks}),"SDK encoding")
  }
  for(const token of ["0","1.25","9007199254740992","1e+21"])check(j.parseJsonNumberToken(token)===Number(token),token);
  for(const token of ["-0","1.0","1e2","1e-999","1e999","9007199254740993"])
   check(j.parseJsonNumberToken(token).rawJSON===token,token);
  let rejected=false;
  try{j.parseJsonNumberToken("01")}catch(e){rejected=e instanceof SyntaxError}
  check(rejected,"invalid number");
  check(j.jsonEscapedUtf8ByteLength(Uint8Array.of(34,92,8,9,10,12,13,0,31,195,169))===28,"escaped bytes");
  check(j.MAX_INLINE_DATA_URL_HEADER_CHARS===256&&j.extractInlineUrlPrefix("Data:"+ "x".repeat(251)+",")==="Data:","header limit");
  check(j.extractInlineUrlPrefix("HTTP://x")==="HTTP://"&&j.extractInlineUrlPrefix(" x:")===null,"scheme");
  for(const fn of [j.canSpillStringAtSchema,j.spillSchemaForArrayItem,j.spillSchemaForObjectField]){
   check(!fn(undefined),"undefined schema");
   try{fn(null);throw Error("null schema")}catch(e){check(e instanceof TypeError,fn.name)}
  }
  const fields=Object.create({inherited:true}),leaf={text:true};
  fields.name=leaf;
  const schema={items:{fields}};
  check(j.spillSchemaForObjectField(j.spillSchemaForArrayItem(schema),"name")===leaf,"field identity");
  check(j.spillSchemaForObjectField(schema.items,"inherited")===undefined&&j.spillSchemaForArrayItem(true)===undefined,"missing");
  check(j.canSpillStringAtSchema(leaf)&&j.canSpillStringAtSchema(true)&&!j.canSpillStringAtSchema({text:1}),"eligibility");
  const r=resolve("@floway-dev/protocols/openai-responses");
  const input=r.OPENAI_RESPONSES_PAYLOAD_SPILL_SCHEMA.fields.input;
  check(j.canSpillStringAtSchema(input)&&j.canSpillStringAtSchema(input.items.fields.content),"response schema");
  const calls=[],tools=["top"],nested=["a","b"];
  r.mapOpenAIResponsesTools({tools,input:[{type:"additional_tools",tools:nested}]},(v,i,a)=>{
   check(a===(v==="top"?tools:nested)&&a[i]===v,"map arguments");calls.push(v);return v
  });
  check(calls.join()==="a,b,top","map order")
 }
})`,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := module.Setup(ctx, object("echo", callback(func(_ context.Context, args []any) (any, error) { return args[0], nil }))); err != nil {
		t.Fatal(err)
	}
}
