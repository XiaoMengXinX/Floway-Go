package host

const schemaTypesSource = `
const INVALID=z.INVALID, NEVER=z.NEVER;
function message(p,fallback){
 return typeof p==="string"?p:typeof p?.error==="string"?p.error:p?.message??fallback
}
function typed(s,kind,def={},doc){
 s.def={type:kind,...def};
 s.type=kind;s._zod={def:s.def,run:s.run};
 if(doc)s.jsonSchema=doc;
 return s
}
function checked(s,fn,p){
 return s.after(v=>chain(fn(v),ok=>ok?valid(v):invalid(v,{code:"custom"},message(p,"Invalid input"))))
}
function buildType(name,factory,matches){
 function construct(def){return factory(def)}
 Object.defineProperty(construct,"name",{value:name});
 Object.defineProperty(construct,Symbol.hasInstance,{value:matches});
 return construct
}
function schemaClass(name,type,make){
 z["Zod"+name]=buildType("Zod"+name,make,x=>x instanceof ZodType&&x.type===type)
}
z.ZodType=buildType("ZodType",def=>new ZodType(def.run),x=>x instanceof ZodType);
z.ZodError=buildType("ZodError",issues=>new ZodError(issues),x=>x instanceof ZodError);
z.ZodRealError=buildType("ZodError",issues=>new ZodError(issues),x=>x instanceof ZodError);
z.ZodObject=buildType("ZodObject",def=>new ZodObject(def.shape),x=>x instanceof ZodObject);
const base={...z};
for(const [name,t,accept] of [
 ["String","string",v=>typeof v==="string"],["Number","number",Number.isFinite],
 ["BigInt","bigint",v=>typeof v==="bigint"],["Boolean","boolean",v=>typeof v==="boolean"],
 ["Date","date",v=>v instanceof Date&&Number.isFinite(+v)],["Symbol","symbol",v=>typeof v==="symbol"],
 ["NaN","nan",Number.isNaN],["Null","null",v=>v===null],["Undefined","undefined",v=>v===undefined],
 ["Void","void",v=>v===undefined],["Never","never",()=>false],["File","file",v=>v instanceof File]
]){
 z[t]=p=>typed(new ZodType(v=>{
  if(accept(v))return valid(v);
  const r=typeInvalid(v,t);
  r.issues[0].message=message(p,r.issues[0].message);return r
 }),t,{}, {type:t});
 schemaClass(name,t,p=>z[t](p))
}
z._ZodString=buildType("_ZodString",def=>z.string(def),v=>v instanceof z.ZodString);
for(const [name,t] of [["Any","any"],["Unknown","unknown"]]){
 z[t]=()=>typed(new ZodType(valid),t);
 schemaClass(name,t,()=>z[t]())
}
const formats={
 base64:["Base64",/^(?:[A-Za-z0-9+/]{4})*(?:[A-Za-z0-9+/]{2}==|[A-Za-z0-9+/]{3}=)?$/],
 base64url:["Base64URL",/^[A-Za-z0-9_-]*$/],
 cidrv4:["CIDRv4",/^(?:(?:25[0-5]|2[0-4]\d|1?\d?\d)\.){3}(?:25[0-5]|2[0-4]\d|1?\d?\d)\/(?:[0-9]|[12]\d|3[0-2])$/],
 cidrv6:["CIDRv6",v=>{const [ip,n]=v.split("/");return !!ip&&v.split("/").length===2&&ipv6(ip)&&/^(?:\d|[1-9]\d|1[01]\d|12[0-8])$/.test(n)}],
 cuid:["CUID",/^c[^\s-]{8,}$/i],cuid2:["CUID2",/^[a-z][a-z0-9]*$/],
 e164:["E164",/^\+[1-9]\d{6,14}$/],email:["Email",emailPattern],
 emoji:["Emoji",/^(?:\p{Extended_Pictographic}|\p{Emoji_Component})+$/u],
 ipv4:["IPv4",/^(?:(?:25[0-5]|2[0-4]\d|1?\d?\d)\.){3}(?:25[0-5]|2[0-4]\d|1?\d?\d)$/],
 ipv6:["IPv6",v=>ipv6(v)],
 guid:["GUID",/^[\da-f]{8}-(?:[\da-f]{4}-){3}[\da-f]{12}$/i],
 uuid:["UUID",/^(?:[\da-f]{8}-[\da-f]{4}-[1-8][\da-f]{3}-[89ab][\da-f]{3}-[\da-f]{12}|00000000-0000-0000-0000-000000000000|ffffffff-ffff-ffff-ffff-ffffffffffff)$/i],
 jwt:["JWT",v=>{try{const [head,payload,sig,...rest]=v.split(".");return !rest.length&&!!payload&&!!sig&&typeof JSON.parse(Buffer.from(head,"base64url").toString()).alg==="string"}catch{return false}}],
 ksuid:["KSUID",/^[A-Za-z0-9]{27}$/],mac:["MAC",/^(?:[\da-f]{2}:){5}[\da-f]{2}$/i],
 nanoid:["NanoID",/^[\w-]{21}$/],ulid:["ULID",/^[0-7][\dA-HJKMNP-TV-Z]{25}$/i],xid:["XID",/^[0-9a-v]{20}$/],
 creditCard:["CreditCard",v=>{
  if(!/^\d{12,19}$/.test(v))return false;
  return Array.from(v).reverse().reduce((sum,n,i)=>sum+(i%2?(n*2>9?n*2-9:n*2):+n),0)%10===0
 }],
 iban:["IBAN",v=>{
  if(!/^[A-Z]{2}\d{2}[A-Z0-9]{11,30}$/.test(v))return false;
  return Array.from(v.slice(4)+v.slice(0,4)).reduce((n,c)=>(n*(c<="9"?10:100)+parseInt(c,36))%97,0)===1
 }]
};
function ipv6(v){return v.includes(":")&&URL.canParse("http://["+v+"]/")}
function stringFormat(name,test,params={}){
 const pattern=test instanceof RegExp?test:null;
 const out=pattern?z.string().formatCheck(name,pattern,message(params,undefined)):checked(z.string(),test,message(params,"Invalid "+name));
 return typed(out,"string",{format:name,test},pattern?{type:"string",format:name,pattern:test.source}:{type:"string",format:name})
}
for(const [key,[name,check]] of Object.entries(formats)){
 if(check instanceof RegExp)z.regexes[key]=check;
 z[key]=p=>stringFormat(key,check,p);
 z["Zod"+name]=buildType("Zod"+name,p=>z[key](p),x=>x?.def?.format===key)
}
z.ZodStringFormat=buildType("ZodStringFormat",d=>stringFormat(d.format,d.test,d),x=>x instanceof ZodType&&!!x.def?.format);
z.ZodCustomStringFormat=buildType("ZodCustomStringFormat",d=>stringFormat(d.format,d.fn,d),x=>x instanceof ZodType&&typeof x.def?.test==="function");
z.url=p=>typed(base.url(),"string",{format:"url"},{type:"string",format:"uri"});
z.ZodURL=buildType("ZodURL",p=>z.url(p),x=>x?.def?.format==="url");
z.httpUrl=p=>z.url(p).refine(v=>/^https?:\/\//i.test(v),p);
for(const version of [4,6,7])z["uuidv"+version]=p=>z.uuid(p).refine(v=>v[14]===String(version),p);
z.hostname=p=>stringFormat("hostname",/^(?=.{1,253}$)(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)*[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/i,p);
z.currencyCode=p=>stringFormat("currency",/^[A-Z]{3}$/,p);
z.hex=p=>stringFormat("hex",/^(?:[\da-f]{2})*$/i,p);
z.hash=(alg,p)=>{const n={md5:16,sha1:20,sha256:32,sha384:48,sha512:64}[alg];if(!n)throw new Error("Unsupported hash algorithm: "+alg);return z.hex(p).length(2*n)};
z.stringFormat=stringFormat;
z.iso={};
for(const [key,label,re] of [
 ["date","Date",/^\d{4}-(?:0[1-9]|1[0-2])-(?:0[1-9]|[12]\d|3[01])$/],
 ["time","Time",/^(?:[01]\d|2[0-3]):[0-5]\d(?::[0-5]\d(?:\.\d+)?)?$/],
 ["datetime","DateTime",/^\d{4}-\d\d-\d\dT(?:[01]\d|2[0-3]):[0-5]\d(?::[0-5]\d(?:\.\d+)?)?Z$/],
 ["duration","Duration",/^P(?=\d|T\d)(?:\d+Y)?(?:\d+M)?(?:\d+W)?(?:\d+D)?(?:T(?:\d+H)?(?:\d+M)?(?:\d+(?:\.\d+)?S)?)?$/]
]){
 z.iso[key]=p=>stringFormat(key,re,p);
 z["ZodISO"+label]=buildType("ZodISO"+label,p=>z.iso[key](p),x=>x?.def?.format===key)
}
z.TimePrecision={Minute:-1,Second:0,Millisecond:3,Microsecond:6,Nanosecond:9};
for(const [key,lo,hi] of [
 ["int",Number.MIN_SAFE_INTEGER,Number.MAX_SAFE_INTEGER],["int32",-2147483648,2147483647],["uint32",0,4294967295],
 ["int64",-(2n**63n),2n**63n-1n],["uint64",0n,2n**64n-1n],
 ["float32",-3.4028234663852886e38,3.4028234663852886e38],["float64",-Number.MAX_VALUE,Number.MAX_VALUE]
]){
 z[key]=p=>{
  const big=typeof lo==="bigint",real=key.startsWith("float");
  const s=big?z.bigint(p):real?z.number(p):z.number(p).int();
  return typed(s.refine(v=>v>=lo&&v<=hi,p),big?"bigint":"number",{format:key},{type:real?"number":"integer",minimum:lo,maximum:hi})
 }
}
for(const [name,t] of [["Number","number"],["BigInt","bigint"]])z["Zod"+name+"Format"]=buildType("Zod"+name+"Format",p=>z[p.format](p),x=>x?.type===t&&!!x.def?.format);
z.coerce={};
for(const [k,f] of Object.entries({string:String,boolean:Boolean,bigint:BigInt,number:Number,date:v=>new Date(v)}))z.coerce[k]=p=>new ZodType(v=>{try{return z[k](p).run(f(v))}catch{return typeInvalid(v,k)}});
function stringbool(opts={}){
 const yes=opts.truthy??["true","1","yes","on","y","enabled"],no=opts.falsy??["false","0","no","off","n","disabled"];
 const norm=v=>opts.case==="sensitive"?v:v.toLowerCase();
 return z.string().transform(norm).refine(v=>[...yes,...no].map(norm).includes(v),opts).transform(v=>yes.map(norm).includes(v))
}
z.stringbool=stringbool;
`
