package host

import (
	"context"
	"strconv"
	"strings"

	"golang.org/x/text/feature/plural"

	"github.com/XiaoMengXinX/Floway-Go/internal/collation"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsregexp"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"
)

func languageBindings() *jsonx.Object {
	return object("plural", callback(func(_ context.Context, a []any) (any, error) {
		rules := plural.Cardinal
		if a[1] == "ordinal" {
			rules = plural.Ordinal
		}
		n, frac, _ := strings.Cut(str(a[2]), ".")
		i, _ := strconv.Atoi(n)
		f, _ := strconv.Atoi(frac)
		trimmed := strings.TrimRight(frac, "0")
		t, _ := strconv.Atoi(trimmed)
		form := rules.MatchPlural(language.Make(str(a[0])), i, len(frac), len(trimmed), f, t)
		return map[plural.Form]string{plural.Zero: "zero", plural.One: "one", plural.Two: "two", plural.Few: "few", plural.Many: "many", plural.Other: "other"}[form], nil
	}), "compare", callback(func(_ context.Context, a []any) (any, error) {
		locale, numeric, sensitivity := str(a[2]), a[3] == true, str(a[4])
		tag := language.Make(locale)
		base, _ := tag.Base()
		if base.String() == "en" || locale == "" {
			return collation.CompareWith(str(a[0]), str(a[1]), numeric, sensitivity), nil
		}
		var opts []collate.Option
		if numeric {
			opts = append(opts, collate.Numeric)
		}
		switch sensitivity {
		case "base":
			opts = append(opts, collate.Loose)
		case "accent":
			opts = append(opts, collate.IgnoreCase)
		case "case":
			opts = append(opts, collate.IgnoreDiacritics)
		}
		return collate.New(tag, opts...).CompareString(str(a[0]), str(a[1])), nil
	}), "regex", callback(func(_ context.Context, a []any) (any, error) {
		_, err := jsregexp.Compile(str(a[0]), str(a[1]))
		return nil, err
	}))
}

const languageSource = `
String.prototype.localeCompare=function localeCompare(other,locale="en-US",opts={}){
 return go.language.compare(String(this),String(other),Array.isArray(locale)?locale[0]:locale,!!opts.numeric,opts.sensitivity)
};
function constructRegex(target,args,newTarget){
 try{return newTarget?Reflect.construct(target,args,newTarget):Reflect.apply(target,undefined,args)}
 catch(e){if(e instanceof SyntaxError)go.language.regex(String(args[0]),String(args[1]??""));throw e}
}
globalThis.RegExp=new Proxy(RegExp,{construct:constructRegex,apply:(t,self,args)=>constructRegex(t,args)});
RegExp.prototype.constructor=RegExp;
const NativeError=Error;
function errorWithStack(e){
 if(e.stack&&/^\s+at /.test(e.stack))e.stack=String(e)+"\n"+e.stack.split("\n").slice(0,Error.stackTraceLimit).join("\n");
 return e
}
globalThis.Error=new Proxy(NativeError,{
 construct:(t,args,c)=>errorWithStack(Reflect.construct(t,args,c)),
 apply:(t,self,args)=>errorWithStack(Reflect.apply(t,self,args))
});
Error.prototype.constructor=Error;
Error.stackTraceLimit=10;
Error.captureStackTrace=function captureStackTrace(o){
 const frames=new NativeError().stack.split("\n").slice(1,Error.stackTraceLimit+1);
 Object.defineProperty(o,"stack",{writable:true,configurable:true,value:Error.prototype.toString.call(o)+"\n"+frames.join("\n")})
};
Array.fromAsync??=async function fromAsync(input,map,thisArg){
 const out=typeof this==="function"?new this():[];
 let i=0;
 if(input[Symbol.asyncIterator]||input[Symbol.iterator]){
  for await(const v of input){out[i]=map?await map.call(thisArg,v,i):v;i++}
 }else for(;i<input.length;i++){const v=await input[i];out[i]=map?await map.call(thisArg,v,i):v}
 out.length=i;return out
};
class PluralRules{
 constructor(locale="en-US",opts={}){this.locale=locale;this.type=opts.type??"cardinal";this.num=new Intl.NumberFormat("en-US",{...opts,useGrouping:false})}
 select(n){return Number.isFinite(+n)?go.language.plural(this.locale,this.type,this.num.format(Math.abs(n))):"other"}
}
class ListFormat{
 constructor(locale="en-US",opts={}){this.locale=locale;this.style=opts.style??"long";this.type=opts.type??"conjunction"}
 format(items){return this.formatToParts(items).map(p=>p.value).join("")}
 formatToParts(items){
  const list=Array.from(items),parts=[];
  const join=this.type==="disjunction"?"or":this.style==="short"?"&":"and";
  list.forEach((v,i)=>{
   if(typeof v!=="string")throw new TypeError("Iterable yielded "+String(v)+" which is not a string");
   if(i){
    let sep=", ";
    if(this.type==="unit"||this.style==="narrow"){if(this.style==="narrow"&&this.type==="unit")sep=" "}
    else if(i===list.length-1)sep=(i>1?", ":" ")+join+" ";
    parts.push({type:"literal",value:sep})
   }
   parts.push({type:"element",value:v})
  });
  return parts
 }
}
class Segmenter{
 constructor(locale="en-US",opts={}){this.locale=locale;this.granularity=opts.granularity??"grapheme"}
 segment(value){
  const input=String(value),word=this.granularity==="word";
  const pattern=word?/[\p{L}\p{M}\p{N}_]+|\s+|./gsu:this.granularity==="sentence"?/[^.!?。！？]+[.!?。！？]*\s*|./gsu:
   /\r\n|\p{Regional_Indicator}{2}|.\p{Grapheme_Extend}*\p{Emoji_Modifier}?(?:\u200d.\p{Grapheme_Extend}*\p{Emoji_Modifier}?)*/gsu;
  const segments=Array.from(input.matchAll(pattern),m=>({segment:m[0],index:m.index,input,...word?{isWordLike:/[\p{L}\p{N}]/u.test(m[0])}:{}}));
  return {containing:i=>segments.find(s=>i>=s.index&&i<s.index+s.segment.length),[Symbol.iterator]:()=>segments.values()}
 }
}
const NativeDateTimeFormat=Intl.DateTimeFormat;
function DateTimeFormat(locale,opts={}){
 const f=new NativeDateTimeFormat(locale,opts);
 if(locale==="en-CA"&&opts.year&&opts.month&&opts.day&&!opts.hour){
  Object.defineProperty(f,"format",{value:(time)=>{
   const parts=Object.fromEntries(f.formatToParts(time).map(x=>[x.type,x.value]));
   return [parts.year,parts.month,parts.day].join("-")
  }})
 }
 return f
}
Object.setPrototypeOf(DateTimeFormat,NativeDateTimeFormat);DateTimeFormat.prototype=NativeDateTimeFormat.prototype;
Object.assign(Intl,{PluralRules,ListFormat,Segmenter,DateTimeFormat});
for(const key of ["dispose","asyncDispose"])if(!Symbol[key])Object.defineProperty(Symbol,key,{value:Symbol("Symbol."+key)});
class SuppressedError extends Error{
 constructor(error,suppressed,message){
  super(message);
  Object.defineProperties(this,{error:{value:error,writable:true,configurable:true},suppressed:{value:suppressed,writable:true,configurable:true}})
 }
}
Object.defineProperty(SuppressedError.prototype,"name",{value:"SuppressedError",writable:true,configurable:true});
class DisposableStack{
 #disposers=[];
 get disposed(){return !this.#disposers}
 #check(){if(this.disposed)throw new ReferenceError("DisposableStack is already disposed")}
 defer(fn){
  this.#check();
  if(typeof fn!=="function")throw new TypeError("An object is expected with a callable dispose function.");
  this.#disposers.push(fn)
 }
 adopt(v,fn){this.defer(()=>fn(v));return v}
 use(v){this.#check();if(v!=null)this.defer(v[Symbol.dispose].bind(v));return v}
 move(){this.#check();const result=new DisposableStack();result.#disposers=this.#disposers;this.#disposers=null;return result}
 dispose(){
  if(this.disposed)return;
  const stack=this.#disposers;this.#disposers=null;
  let failure,failed=false;
  while(stack.length)try{stack.pop()()}catch(e){failure=failed?new SuppressedError(e,failure,"An error was suppressed during disposal"):e;failed=true}
  if(failed)throw failure
 }
 [Symbol.dispose](){this.dispose()}
}
Object.assign(globalThis,{DisposableStack,SuppressedError});
`
