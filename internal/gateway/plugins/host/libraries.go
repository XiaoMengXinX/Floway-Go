package host

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"os"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/logcapture"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/pricing"
)

func entry(e pricing.Entry) *jsonx.Object {
	o := jsonx.NewObject()
	if e.Selector != nil {
		o.Set("selector", e.Selector)
	}
	o.Set("rates", e.Rates)
	return o
}
func pricingBindings() *jsonx.Object {
	axes := jsonx.NewArray()
	for _, axis := range pricing.Axes {
		axes.Append(object("id", axis.ID, "kind", string(axis.Kind), "label", axis.Label, "contextKey", axis.ContextKey))
	}
	arg := func(a []any, i int) any {
		if i < len(a) {
			return a[i]
		}
		return jsonx.Undefined
	}
	binary := func(f func(jsonx.Value, jsonx.Value) (string, error)) callback {
		return func(_ context.Context, a []any) (any, error) { return f(arg(a, 0), arg(a, 1)) }
	}
	return object("PRICING_AXES", axes, "BILLING_METRICS", pricing.BillingMetrics,
		"addDecimalStrings", binary(pricing.AddDecimalStrings), "multiplyDecimalStrings", binary(pricing.MultiplyDecimalStrings),
		"divideDecimalString", binary(pricing.DivideDecimalString),
		"decimalStringToNumber", callback(func(_ context.Context, a []any) (any, error) { return pricing.DecimalStringToFloat(arg(a, 0)) }),
		"decimalStringIsZero", callback(func(_ context.Context, a []any) (any, error) { return pricing.DecimalStringIsZero(arg(a, 0)) }),
		"parseDecimalString", callback(func(_ context.Context, a []any) (any, error) {
			return pricing.ParseDecimalString(arg(a, 0), str(arg(a, 1)))
		}),
		"parseNonNegativeDecimalString", callback(func(_ context.Context, a []any) (any, error) {
			return pricing.ParseNonNegativeDecimalString(arg(a, 0), str(arg(a, 1)))
		}),
		"tokenPricingEntry", callback(func(_ context.Context, a []any) (any, error) {
			e, err := pricing.TokenEntry(arg(a, 0), asObject(arg(a, 1)))
			return entry(e), err
		}),
		"tokenBasePricing", callback(func(_ context.Context, a []any) (any, error) {
			catalog, err := pricing.TokenBase(arg(a, 0))
			if err != nil {
				return nil, err
			}
			entries := jsonx.NewArray()
			for _, e := range catalog.Entries {
				entries.Append(entry(e))
			}
			return object("entries", entries), nil
		}),
		"canonicalPricingSelectorKey", callback(func(_ context.Context, a []any) (any, error) { return pricing.CanonicalSelectorKey(asObject(a[0])) }),
		"billableServiceTier", callback(func(_ context.Context, a []any) (any, error) {
			tier, ok := pricing.BillableServiceTier(str(a[0]))
			if !ok {
				return nil, nil
			}
			return tier, nil
		}),
		"canonicalizePricingSelector", callback(func(_ context.Context, a []any) (any, error) { return pricing.CanonicalSelector(asObject(a[0])) }),
		"collectModelPricingIssues", callback(collectPricingIssues), "priceRequest", callback(priceRequest),
		"parseBillingMetric", callback(func(_ context.Context, a []any) (any, error) { return pricing.ParseBillingMetric(a[0], str(a[1])) }),
		"parsePricingSelectorKey", callback(func(_ context.Context, a []any) (any, error) { return pricing.ParseSelectorKey(str(a[0])) }),
		"perMillionTokenRates", callback(func(_ context.Context, a []any) (any, error) { return pricing.PerMillionTokenRates(arg(a, 0)) }),
		"validateModelPricing", callback(func(_ context.Context, a []any) (any, error) {
			return jsonx.Undefined, catalog(a[0]).Validate()
		}))
}
func platformBindings() *jsonx.Object {
	return object("getEnvOptional", callback(func(_ context.Context, a []any) (any, error) { return platform.EnvOr(str(a[0]), str(a[1])), nil }),
		"getRuntimeKind", callback(func(context.Context, []any) (any, error) { return string(platform.GetRuntimeKind()), nil }),
		"normalizeDialHost", callback(func(_ context.Context, a []any) (any, error) { return platform.NormalizeDialHost(str(a[0])), nil }),
		"sha256Hex", asyncCallback(func(_ context.Context, a []any) (any, error) { return platform.SHA256Hex(a[0].([]byte)), nil }),
		"timingSafeEqual", callback(func(_ context.Context, a []any) (any, error) {
			return subtle.ConstantTimeCompare(a[0].([]byte), a[1].([]byte)) == 1, nil
		}),
		"gzipBytes", asyncCallback(func(_ context.Context, a []any) (any, error) { return platform.GzipBytes(a[0].([]byte)), nil }),
		"gunzipBytes", asyncCallback(func(_ context.Context, a []any) (any, error) { return platform.GunzipBytes(a[0].([]byte)) }),
		"dimensionsFromBytes", callback(func(_ context.Context, a []any) (any, error) {
			size, ok := platform.DetectImageSize(a[0].([]byte))
			if !ok {
				return nil, nil
			}
			return object("width", size.Width, "height", size.Height), nil
		}),
		"fitWithin", callback(func(_ context.Context, a []any) (any, error) {
			size, limits := asObject(a[0]), asObject(a[1])
			if size == nil {
				return object("width", jsonx.Undefined, "height", jsonx.Undefined), nil
			}
			width, _ := jsonx.ReadFinite(size.Field("width"))
			height, _ := jsonx.ReadFinite(size.Field("height"))
			bound := func(k string) *float64 {
				n, ok := jsonx.ReadFinite(limits.Field(k))
				if !ok {
					return nil
				}
				return &n
			}
			fit := platform.FitWithin(platform.ImageSize{Width: width, Height: height}, platform.SizeLimits{MaxLongEdge: bound("maxLongEdge"), MaxShortEdge: bound("maxShortEdge"), MaxArea: bound("maxArea")})
			return object("width", fit.Width, "height", fit.Height), nil
		}))
}
func jsonBindings() *jsonx.Object {
	decodeBytes := func(f func(string) ([]byte, error)) callback {
		return func(_ context.Context, a []any) (any, error) {
			return f(str(a[0]))
		}
	}
	canonical := func(f func(string) ([]byte, bool)) callback {
		return func(_ context.Context, a []any) (any, error) {
			v, ok := f(str(a[0]))
			if !ok {
				return nil, nil
			}
			return v, nil
		}
	}
	return object(
		"MAX_INLINE_DATA_URL_HEADER_CHARS", 256,
		"readLazyTextPrefix", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			return jsonx.ReadLazyTextPrefix(ctx, a[0], fileStoreArg(a, 2), a[1].(jsonx.Number).Float64())
		}),
		"readLazyBase64PrefixBytes", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			return jsonx.ReadLazyBase64PrefixBytes(ctx, a[0].(jsonx.LazyText), fileStoreArg(a, 2), integer(a[1]))
		}),
		"readLazyBase64Bytes", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			return jsonx.ReadLazyBase64Bytes(ctx, a[0].(jsonx.LazyText), fileStoreArg(a, 1))
		}),
		"extractInlineUrlPrefix", callback(func(_ context.Context, a []any) (any, error) {
			prefix := jsonx.ExtractInlineURLPrefix(str(a[0]))
			if prefix == "" {
				return nil, nil
			}
			return prefix, nil
		}),
		"jsonEscapedUtf8ByteLength", callback(func(_ context.Context, a []any) (any, error) {
			return jsonx.JSONEscapedUTF8ByteLength(a[0].([]byte)), nil
		}),
		"canonicalBase64DecodedByteLength", base64Length(jsonx.CanonicalBase64DecodedLen),
		"strictBinaryLazyBase64DecodedByteLength", base64Length(jsonx.StrictLazyBase64DecodedLen),
		"matchInlineDataUrlPrefix", callback(func(_ context.Context, a []any) (any, error) {
			out, ok, err := jsonx.MatchInlineDataURLPrefix(a[0])
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, nil
			}
			return object("header", out.Header, "mimeType", out.MimeType, "rest", out.Rest), nil
		}),
		"parseJsonNumber", callback(func(_ context.Context, a []any) (any, error) { return jsonx.ParseNumber(a[0], str(a[1])) }),
		"encodeBase64url", callback(func(_ context.Context, a []any) (any, error) {
			return base64.RawURLEncoding.EncodeToString(a[0].([]byte)), nil
		}),
		"decodeCanonicalBase64", canonical(jsonx.DecodeCanonicalBase64), "decodeCanonicalBase64url", canonical(jsonx.DecodeCanonicalBase64URL),
		"decodeForgivingBase64", decodeBytes(jsonx.DecodeForgivingBase64), "decodeForgivingBase64url", decodeBytes(jsonx.DecodeForgivingBase64URL), "decodeHex", decodeBytes(jsonx.DecodeHex),
		"readSafeJsonInteger", callback(func(_ context.Context, a []any) (any, error) {
			n, ok := jsonx.ReadSafeInteger(a[0])
			if !ok {
				return jsonx.Undefined, nil
			}
			return n, nil
		}),
		"requireFiniteJsonNumber", callback(func(_ context.Context, a []any) (any, error) { return jsonx.RequireFinite(a[0], str(a[1])) }),
		"requireSafeJsonInteger", callback(func(_ context.Context, a []any) (any, error) { return jsonx.RequireSafeInteger(a[0], str(a[1])) }),
		"requireNonNegativeSafeJsonInteger", callback(func(_ context.Context, a []any) (any, error) {
			return jsonx.RequireNonNegativeSafeInteger(a[0], str(a[1]))
		}),
		"jsonEscapedStringUtf8ByteLength", callback(func(_ context.Context, a []any) (any, error) { return jsonx.EscapedLen(str(a[0])), nil }),
		"sliceEndOutsideSurrogatePair", callback(func(_ context.Context, a []any) (any, error) {
			return jsonx.SliceEndOutsideSurrogatePair(str(a[0]), integer(a[1]), integer(a[2])), nil
		}),
		"cloneJsonValue", callback(func(_ context.Context, a []any) (any, error) { return jsonx.Clone(a[0]), nil }))
}

// ConsoleMap preserves the entry order of a JavaScript Map logged by a plugin.
type ConsoleMap [][2]any

func consoleLog(_ context.Context, args []any) (any, error) {
	if len(args) == 0 {
		return logcapture.Active(), nil
	}
	if len(args) == 3 {
		values := asArray(args[1]).Items()
		for _, index := range asArray(args[2]).All() {
			i := integer(index)
			var entries ConsoleMap
			for _, item := range asArray(values[i]).All() {
				pair := asArray(item)
				entries = append(entries, [2]any{pair.At(0), pair.At(1)})
			}
			values[i] = entries
		}
		logcapture.Record(str(args[0]), values...)
		return jsonx.Undefined, nil
	}
	w := os.Stdout
	if args[0] == "warn" || args[0] == "error" {
		w = os.Stderr
	}
	fmt.Fprintln(w, strings.Join(stringsOf(asArray(args[1])), " "))
	return jsonx.Undefined, nil
}

const librarySource = `
const PR=modules["@floway-dev/pricing"],J=modules["@floway-dev/json-shared"],H=modules["@floway-dev/http"],PF=modules["@floway-dev/platform"];
function tokenPricingEntry(rates,selector){return go.pricing.tokenPricingEntry(rates,selector)}
Object.assign(PR,go.pricing,{tokenPricingEntry,
 modelPricing(...entries){const model={entries};PR.validateModelPricing(model);return model},
 parseBillingMetric:(value,label="billing metric")=>go.pricing.parseBillingMetric(value,label),parseDecimalString:(x,label="decimal")=>go.pricing.parseDecimalString(x,label),
 parseNonNegativeDecimalString:(x,label="decimal")=>go.pricing.parseNonNegativeDecimalString(x,label)});
async function sha256Hex(b){return go.platform.sha256Hex(b)}
Object.assign(PF,go.platform,{WEBP_QUALITY:go.webp,createGunzipTransform:()=>new DecompressionStream("gzip"),createGzipTransform:()=>new CompressionStream("gzip"),sha256Hex,
 iterateReadableStream});
class HttpTransportError extends Error{
 constructor(cause,message){super(message??(cause instanceof Error?cause.message:String(cause)),{cause});this.name="HttpTransportError";this[H.HTTP_TRANSPORT_FAILURE]=true}
}
class HttpBodySourceError extends Error{
 constructor(message,opts){super(message,opts);this.name="HttpBodySourceError";this[Symbol.for("floway.http.bodySourceError")]=true}
}
Object.assign(H,{HttpTransportError,HttpBodySourceError,HTTP_TRANSPORT_FAILURE:Symbol.for("floway.http.transportFailure"),
 STATUS_LINE:/^HTTP\/(?:1\.[01]) (\d{3}) (\S.*|)$/,
 isReplayableBody:v=>typeof v?.open==="function",
 signalAbortReason:s=>s.reason instanceof Error?s.reason:new DOMException(String(s.reason??"aborted"),"AbortError"),
 toWebSocketMessage:x=>typeof x==="string"?{kind:"text",text:x}:{kind:"binary",bytes:bytes(x)}});
const lazyPrototype=Object.freeze(Object.create(null,{
 [Symbol.toStringTag]:{value:"LazyText"},
 [Symbol.toPrimitive]:{value(){throw new TypeError("Cannot coerce LazyText to a primitive; unspill it first")}},
 toJSON:{value(){throw new TypeError("Cannot serialize LazyText with JSON.stringify; unspill or serialize via createLazyJsonBody")}}
}));
const lazyBrand=Symbol("floway.lazyText");
function isLazyText(x){return x?.[lazyBrand]===true}
function createLazyText(chunks){
 const result=[];let external=false;
 for(const c of chunks){
  if(c.kind==="blob"){external=true;result.push({kind:"blob",blob:Object.freeze({...c.blob})})}
  else if(c.text){if(result.at(-1)?.kind==="inline")result.at(-1).text+=c.text;else result.push({kind:"inline",text:c.text})}
 }
 if(!external)return result[0]?.text??"";
 for(const c of result)Object.freeze(c);
 const t=Object.create(lazyPrototype,{chunks:{value:Object.freeze(result),enumerable:true}});
 t[lazyBrand]=true;return Object.freeze(t)
}
function concatTextValues(...parts){return createLazyText(parts.flatMap(x=>typeof x==="string"?[{kind:"inline",text:x}]:x.chunks??[]))}
function lazy(strings,...parts){const out=[strings[0]];parts.forEach((v,i)=>out.push(v,strings[i+1]));return concatTextValues(...out)}
function containsLazyText(x){return isLazyText(x)||!!(x&&typeof x==="object"&&!JSON.isRawJSON(x)&&!ArrayBuffer.isView(x)&&Object.values(x).some(containsLazyText))}
` + lazySource + `
function isRawJson(x){return JSON.isRawJSON(x)}
function isRawNumber(x){return isRawJson(x)&&/^[-0-9]/.test(x.rawJSON)}
function replaceJsonValue(raw,key){
 if(isRawJson(raw)||isLazyText(raw))return raw;
 let value=raw;
 if(raw!==null&&(typeof raw==="object"||typeof raw==="bigint")){
  const toJSON=raw.toJSON;
  if(typeof toJSON==="function")value=Reflect.apply(toJSON,raw,[key])
 }
 if(typeof value==="symbol"||typeof value==="function")return undefined;
 if(value===null||typeof value!=="object"||Array.isArray(value)||isRawJson(value)||isLazyText(value))return value;
 const proto=Object.getPrototypeOf(value);
 if(proto===null||proto===Object.prototype)return value;
 for(const type of [Number,String,Boolean,BigInt]){
  let primitive;
  try{primitive=type.prototype.valueOf.call(value)}catch{continue}
  if(type===Number)return +value;
  if(type===String)return String(value);
  return primitive
 }
 return value
}
const jsonSliceUnits=32768,jsonFlushUnits=16384;
function* jsonStringContentBytes(text){
 for(let start=0;start<text.length;){
  let end=start+jsonSliceUnits;
  if(text.codePointAt(end-1)>0xffff)end++;
  yield web.encode(stringify(text.slice(start,end)).slice(1,-1));
  start=end
 }
}
// Keep containers in the realm so each getter runs only when its value is reached.
function* jsonByteChunks(root){
 const stack=[],ancestors=new Set();
 let buffer="",value=replaceJsonValue(root,"");
 function flush(){
  const chunk=web.encode(buffer);
  buffer="";
  return chunk
 }
 function* writeLongString(text){
  buffer+='"';
  yield flush();
  yield* jsonStringContentBytes(text);
  buffer='"'
 }
 for(;;){
  if(typeof value==="string"&&value.length>=jsonSliceUnits)yield* writeLongString(value);
  else if(typeof value==="bigint")throw new TypeError("Do not know how to serialize a BigInt");
  else if(value===null||typeof value!=="object")buffer+=stringify(value??null);
  else if(isRawJson(value))buffer+=value.rawJSON;
  else{
   if(ancestors.has(value))throw new TypeError("Converting circular structure to JSON");
   ancestors.add(value);
   const keys=Array.isArray(value)?null:Object.keys(value);
   stack.push({value,keys,length:keys?keys.length:value.length,next:0,wrote:false});
   buffer+=keys?"{":"["
  }
  if(buffer.length>=jsonFlushUnits)yield flush();
  while(stack.length){
   const frame=stack.at(-1);
   if(frame.next<frame.length){
    const index=frame.next++,key=frame.keys?frame.keys[index]:String(index);
    value=replaceJsonValue(frame.value[key],key);
    if(frame.keys&&value===undefined)continue;
    if(frame.wrote)buffer+=",";
    frame.wrote=true;
    if(frame.keys){
     if(key.length>=jsonSliceUnits)yield* writeLongString(key);
     else buffer+=stringify(key);
     if(buffer.length>=jsonFlushUnits)yield flush();
     buffer+=":"
    }
    break
   }
   ancestors.delete(frame.value);
   stack.pop();
   buffer+=frame.keys?"}":"]";
   if(buffer.length>=jsonFlushUnits)yield flush()
  }
  if(!stack.length)break
 }
 if(buffer)yield flush()
}
const readNumber=x=>typeof x==="number"?x:isRawNumber(x)?Number(x.rawJSON):undefined;
Object.assign(J,go.json,{unspillLazyFields,
 LazyTextBlobError,readLazyTextPrefix,readLazyBase64PrefixBytes,readLazyBase64Bytes,isRawJson,replaceJsonValue,
 emitJsonStringContentBytes(value,onBytes){for(const b of jsonStringContentBytes(value))onBytes(b)},
 parseJSONWithRawNumbers:go.parse,parsePartialJSONWithRawNumbers:go.partial,rawJsonNumber:go.raw,
 canSpillStringAtSchema:s=>s===true||s!==undefined&&s.text===true,
 spillSchemaForArrayItem:s=>s===undefined||s===true?undefined:s.items,
 spillSchemaForObjectField(s,key){
  if(s===undefined||s===true)return undefined;
  const fields=s.fields;
  return fields&&Object.hasOwn(fields,key)?fields[key]:undefined
 },
 parseJsonNumberToken(token){
  const n=Number(token);
  return Number.isFinite(n)&&String(n)===token?n:go.raw(token)
 },
 encodeBase64:web.base64,encodeHex:b=>b.toHex(),isRawNumber,
 isJsonNumber:x=>typeof x==="number"||isRawNumber(x),jsonNumberText:x=>x.rawJSON??String(x),jsonInteger:x=>go.parse(String(x)),
 isJsonObject:x=>cp.isRecord(x)&&!JSON.isRawJSON(x)&&!isLazyText(x),
 readFiniteJsonNumber:x=>Number.isFinite(readNumber(x))?readNumber(x):undefined,
 readSafeJsonInteger(x){
  if(Number.isSafeInteger(x))return x||0;
  if(isRawNumber(x))return go.json.readSafeJsonInteger(x)
 },
 lazy,createLazyText,concatTextValues,containsLazyText,isLazyText,unspillAllLazyText,unspillLazyText,
 isTextValue:x=>typeof x==="string"||isLazyText(x),isTextValueNonEmpty:x=>typeof x==="string"?!!x:x?.chunks?.some(c=>c.text||c.blob?.textByteLength>0)??false,
 jsonByteChunks,encodeJsonBody:value=>concat([...jsonByteChunks(value)])});
function btoa(s){const b=Uint8Array.from(String(s),c=>{if(c.charCodeAt(0)>255)throw new DOMException("Invalid character","InvalidCharacterError");return c.charCodeAt(0)});return web.base64(b)}
function atob(s){
 const text=String(s);
 let b;
 try{b=go.json.decodeForgivingBase64(text)}catch(e){
  if(!(e instanceof SyntaxError))throw e;
  throw new DOMException(/^[A-Za-z0-9+/\s]+$/.test(s)?"The string to be decoded is not correctly encoded.":"Invalid character","InvalidCharacterError")
 }
 return Array.from(b,n=>String.fromCharCode(n)).join("")
}
Object.assign(globalThis,{atob,btoa,console:Object.fromEntries(["log","info","debug","warn","error"].map(k=>[k,(...args)=>{
 if(!go.console())return go.console(k,args.map(a=>typeof a==="string"?a:a instanceof Error?String(a):JSON.stringify(a)??String(a)));
 const maps=[];
 go.console(k,args.map((a,i)=>{
  if(a instanceof Map){maps.push(i);return [...a]}
  if(a&&Object.getPrototypeOf(a)===Object.prototype)return Object.fromEntries(Object.entries(a).filter(([,v])=>v!==undefined));
  return a
 }),maps);
}]))});
`
