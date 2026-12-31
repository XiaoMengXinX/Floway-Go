package host

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

// Schema exposes the plugin's original parser as a field of a Go Zod object.
type Schema struct {
	*Reference
	optional      bool
	exactOptional bool
}

func (s *Schema) Optional() bool { return s.optional }
func (s *Schema) Run(ctx context.Context, input any) (zodx.Result, error) {
	v, err := s.realm.run(ctx, "schema", s.Reference, input)
	if err != nil {
		return zodx.Result{}, err
	}
	obj := v.(*jsonx.Object)
	result := zodx.Result{Value: obj.Field("value")}
	issues, _ := obj.Array("issues")
	for _, issue := range issues.All() {
		i := issue.(*jsonx.Object)
		result.Issues = append(result.Issues, zodx.NewIssue(i, i.Field("code") == "custom"))
	}
	return result, nil
}

const schemaSource = `
class ZodError extends Error{
 constructor(issues){super(JSON.stringify(issues,null,2));this.name="ZodError";this.issues=issues}
}
const valid=value=>({value,issues:[]});
function invalid(value,fields,message){return {value,issues:[{...fields,path:[],message}]}}
function typeInvalid(v,expected,extra={}){
 const received=v===null?"null":Array.isArray(v)?"array":Number.isNaN(v)?"NaN":typeof v;
 return invalid(v,{expected,...extra,code:"invalid_type"},"Invalid input: expected "+expected+", received "+received)
}
function finish(r){return r.issues.length?{success:false,error:new ZodError(r.issues)}:{success:true,data:r.value}}
function unbox(r){if(!r.success)throw r.error;return r.data}
function chain(r,f){return r instanceof Promise?r.then(f):f(r)}
class ZodType{
 constructor(run,optional=false){this.run=run;this.optionalInput=optional}
 describe(text){globalRegistry.add(this,{...globalRegistry.get(this),description:text});return describeSchema(this,text)}
 meta(data){if(!arguments.length)return globalRegistry.get(this);globalRegistry.add(this,data);return this}
 register(reg,data){reg.add(this,data);return this}
 isOptional(){return this.safeParse(undefined).success}
 isNullable(){return this.safeParse(null).success}
 unwrap(){return this.inner}
 toJSONSchema(opts){return toJSONSchema(this,opts)}
 email(message){return this.formatCheck("email",emailPattern,message)}
 formatCheck(format,pattern,message){
  const s=this.after(v=>{pattern.lastIndex=0;return pattern.test(v)?valid(v):invalid(v,{origin:"string",code:"invalid_format",format,pattern:String(pattern)},message??"Invalid "+format+" address")});
  s.jsonSchema={type:"string",format,pattern:pattern.source};return s
 }
 regex(re,message){return this.formatCheck("regex",re,message??"Invalid string: must match pattern "+re)}
 nonempty(message){return this.min(1,message)}
 length(n,message){return this.min(n,message).max(n,message)}
 positive(message){return this.refine(v=>v>0,message)}
 nonnegative(message){return this.min(0,message)}
 negative(message){return this.refine(v=>v<0,message)}
 nonpositive(message){return this.max(0,message)}
 startsWith(prefix,message){return this.refine(v=>v.startsWith(prefix),message)}
 endsWith(suffix,message){return this.refine(v=>v.endsWith(suffix),message)}
 includes(part,message){return this.refine(v=>v.includes(part),message)}
 toLowerCase(){return this.transform(v=>v.toLowerCase())}
 toUpperCase(){return this.transform(v=>v.toUpperCase())}
 normalize(form){return this.transform(v=>v.normalize(form))}
 superRefine(fn){return this.after(v=>{
  const issues=[];const addIssue=i=>issues.push({code:"custom",path:[],message:"Invalid input",...typeof i==="string"?{message:i}:i});
  return chain(fn(v,{addIssue}),()=>({value:v,issues}))
 })}
 parse(v){return unbox(this.safeParse(v))}
 safeParse(v){const r=this.run(v);if(r instanceof Promise)throw new Error("Encountered Promise during synchronous parse. Use .parseAsync() instead.");return finish(r)}
 async parseAsync(v){return unbox(await this.safeParseAsync(v))}
 async safeParseAsync(v){return finish(await this.run(v))}
 optional(){return Object.assign(new ZodType(v=>v===undefined?valid(v):this.run(v),true),{inner:this})}
 nullable(){return new ZodType(v=>v===null?valid(v):this.run(v),this.optionalInput)}
 nullish(){return this.nullable().optional()}
 default(d){return new ZodType(v=>v===undefined?valid(typeof d==="function"?d():d):this.run(v),true)}
 array(){return z.array(this)}
 or(s){return z.union([this,s])}
 pipe(s){return this.after(v=>s.run(v))}
 after(f){return new ZodType(v=>chain(this.run(v),r=>r.issues.length?r:f(r.value)),this.optionalInput)}
 transform(f){return this.after(v=>chain(f(v),valid))}
 refine(f,p){return this.after(v=>chain(f(v),ok=>ok?valid(v):{value:v,issues:[{code:"custom",path:p?.path??[],message:typeof p==="string"?p:p?.message??"Invalid input"}]}))}
 trim(){return this.transform(v=>v.trim())}
 int(){return this.after(v=>Number.isSafeInteger(v)?valid(v):typeInvalid(v,"int",{format:"safeint"}))}
 min(n,m){return this.bound(n,m,true)}
 max(n,m){return this.bound(n,m,false)}
 bound(n,m,min){return this.after(v=>{
  const origin=Array.isArray(v)?"array":typeof v, size=origin==="number"?v:v.length;
  if(min?size>=n:size<=n)return valid(v);
  const fields={origin,code:min?"too_small":"too_big",[min?"minimum":"maximum"]:n,inclusive:true};
  return invalid(v,fields,m??("Too "+(min?"small":"big")+": expected "+origin+" to "+(origin==="number"?"be ":"have ")+(min?">=":"<=")+n+(origin==="number"?"":origin==="string"?" characters":" items")))
 })}
}
function container(value,pairs){
 const issues=[],pending=[];
 for(const [key,result,has] of pairs){
  const update=r=>{if(has||r.value!==undefined)value[key]=r.value;for(const i of r.issues)issues.push({...i,path:[key,...i.path]})};
  if(result instanceof Promise)pending.push(result.then(update));else update(result)
 }
 return pending.length?Promise.all(pending).then(()=>({value,issues})):({value,issues})
}
class ZodObject extends ZodType{
 constructor(shape,mode="strip"){
  super(v=>{
   if(!v||typeof v!=="object"||Array.isArray(v))return typeInvalid(v,"object");
   const items=Object.keys(shape).map(k=>{const has=Object.hasOwn(v,k);return [k,!has&&shape[k].optionalInput?chain(shape[k].run(undefined),r=>r.issues.length?valid(undefined):r):shape[k].run(v[k]),has]});
   const keys=Object.keys(v).filter(k=>!Object.hasOwn(shape,k));
   return chain(container({},items),r=>{
    if(mode==="strict"&&keys.length)r.issues.push({code:"unrecognized_keys",keys,path:[],message:"Unrecognized key"+(keys.length>1?"s":"")+": "+keys.map(k=>JSON.stringify(k)).join(", ")});
    if(mode==="loose")for(const k of keys)r.value[k]=v[k];
    return r
   })
  });this.shape=shape;this.mode=mode
 }
 strict(){return new ZodObject(this.shape,"strict")}
 loose(){return new ZodObject(this.shape,"loose")}
 omit(mask){return new ZodObject(Object.fromEntries(Object.entries(this.shape).filter(([k])=>!mask[k])),this.mode)}
 pick(mask){return new ZodObject(Object.fromEntries(Object.entries(this.shape).filter(([k])=>mask[k])),this.mode)}
 partial(mask){return new ZodObject(Object.fromEntries(Object.entries(this.shape).map(([k,s])=>[k,!mask||mask[k]?s.optional():s])),this.mode)}
 extend(s){return new ZodObject({...this.shape,...s},this.mode)}
}
const scalar=t=>p=>Object.assign(new ZodType(v=>typeof v===t&&!Number.isNaN(v)?valid(v):typeInvalid(v,t)),{jsonSchema:{type:t}});
const z={int:()=>z.number().int(),ZodType,ZodError,ZodObject,string:scalar("string"),number:scalar("number"),boolean:scalar("boolean"),
 unknown:()=>new ZodType(valid),any:()=>new ZodType(valid),
 literal:x=>new ZodType(v=>v===x?valid(v):invalid(v,{code:"invalid_value",values:[x]},"Invalid input: expected "+JSON.stringify(x))),
 url:()=>new ZodType(go.strictURL),object:shape=>new ZodObject(shape),
 strictObject:shape=>new ZodObject(shape,"strict"),looseObject:shape=>new ZodObject(shape,"loose"),
 array:s=>new ZodType(v=>Array.isArray(v)?container([],v.map((x,i)=>[i,s.run(x),true])):typeInvalid(v,"array")),
 record:(key,s)=>new ZodType(v=>v&&typeof v==="object"&&!Array.isArray(v)?container({},Object.keys(v).map(k=>[k,s.run(v[k]),true])):typeInvalid(v,"record")),
 union:schemas=>new ZodType(v=>{const errors=[];for(const s of schemas){const r=s.run(v);if(!r.issues.length)return r;errors.push(r.issues)}return invalid(v,{code:"invalid_union",errors},"Invalid input")}),
 coerce:{number:()=>new ZodType(v=>z.number().run(Number(v))),string:()=>new ZodType(v=>valid(String(v)))}
};
`
