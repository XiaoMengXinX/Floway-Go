package host

const bufferSource = `
function bufferEncoding(enc){
 if(typeof enc!=="string")return;
 enc=enc.toLowerCase();
 switch(enc){
 case "utf8":case "utf-8":return "utf8";
 case "ucs2":case "ucs-2":case "utf16le":case "utf-16le":return "utf16le";
 case "latin1":case "binary":return "latin1";
 case "ascii":case "hex":case "base64":case "base64url":return enc
 }
}
function unknownEncoding(enc){
 return Object.assign(new TypeError("Unknown encoding: "+enc),{code:"ERR_UNKNOWN_ENCODING"})
}
function bufferNumber(name,n,max=Number.MAX_SAFE_INTEGER,integer=true){
 if(typeof n!=="number")throw nodeArgument(name,"of type number",n);
 if(integer&&!Number.isInteger(n))throw nodeRange(name,"an integer",n);
 if(!(n>=0&&n<=max))throw nodeRange(name,">= 0 && <= "+max,n)
}
function bufferView(name,b){
 if(!(b instanceof Uint8Array))throw nodeArgument(name,"an instance of Buffer or Uint8Array",b)
}
function compareBytes(a,b){
 const n=Math.min(a.length,b.length);
 for(let i=0;i<n;i++)if(a[i]!==b[i])return a[i]<b[i]?-1:1;
 return Math.sign(a.length-b.length)
}
class Buffer extends Uint8Array{
 static isBuffer(v){return v instanceof Buffer}
 static isEncoding(enc){return bufferEncoding(enc)!==undefined}
 static allocUnsafe(size){
  bufferNumber("size",size,undefined,false);
  return new Buffer(size)
 }
 static alloc(size,fill=0,encoding){
  const b=Buffer.allocUnsafe(size);
  if(!b.length||!fill)return b;
  const pattern=typeof fill==="string"?Buffer.from(fill,encoding):fill;
  if(!(pattern instanceof Uint8Array))return b.fill(pattern);
  if(!pattern.length){
   const received=typeof fill==="string"?"'"+fill+"'":Buffer.isBuffer(fill)?"<Buffer >":"Uint8Array(0) []";
   throw Object.assign(new TypeError("The argument 'value' is invalid. Received "+received),{code:"ERR_INVALID_ARG_VALUE"})
  }
  b.set(pattern.subarray(0,b.length));
  for(let n=pattern.length;n<b.length;n*=2)b.copyWithin(n,0,n);
  return b
 }
 static from(v,encoding,byteLength){
  if(typeof v!=="string")return new Buffer(v,encoding,byteLength);
  const enc=typeof encoding==="string"&&encoding?bufferEncoding(encoding):"utf8";
  switch(enc){
  case "base64":case "base64url":{
   let s=v.split("=",1)[0].replace(/[^A-Za-z0-9+/_-]/g,"").replace(/-/g,"+").replace(/_/g,"/");
   if(s.length%4===1)s=s.slice(0,-1);
   return new Buffer(web.from64(s))
  }
  case "hex":{
   const s=/^[a-fA-F0-9]*/.exec(v)[0];
   return new Buffer(Uint8Array.fromHex(s.slice(0,s.length-s.length%2)))
  }
  case "ascii":case "latin1":case "utf16le":{
   const step=enc==="utf16le"?2:1,b=new Buffer(v.length*step);
   for(let i=0;i<v.length;i++){
    const code=v.charCodeAt(i);
    b[i*step]=code;
    if(step===2)b[i*step+1]=code>>8
   }
   return b
  }
  case "utf8":return new Buffer(web.encode(v));
  default:throw unknownEncoding(encoding)
  }
 }
 static concat(parts){return new Buffer(concat(parts))}
 static byteLength(value,enc){
  if(ArrayBuffer.isView(value))return value.byteLength;
  if(typeof value!=="string")return Buffer.from(value).byteLength;
  switch(bufferEncoding(enc)){
  case "hex":return Math.floor(value.length/2);
  case "base64":case "base64url":return Math.floor(value.replace(/={1,2}$/,"").length*3/4);
  case "latin1":case "ascii":return value.length;
  case "utf16le":return value.length*2;
  default:return web.encode(value).byteLength
  }
 }
 static compare(a,b){
  bufferView("buf1",a);bufferView("buf2",b);
  return compareBytes(a,b)
 }
 equals(other){
  bufferView("otherBuffer",other);
  return this.length===other.length&&compareBytes(this,other)===0
 }
 compare(target,targetStart=0,targetEnd=target?.length,sourceStart=0,sourceEnd=this.length){
  bufferView("target",target);
  bufferNumber("targetStart",targetStart);bufferNumber("targetEnd",targetEnd,target.length);
  bufferNumber("sourceStart",sourceStart);bufferNumber("sourceEnd",sourceEnd,this.length);
  return compareBytes(this.subarray(sourceStart,sourceEnd),target.subarray(targetStart,targetEnd))
 }
 readUInt8(offset=0){
  if(typeof offset!=="number")throw nodeArgument("offset","of type number",offset);
  if(!Number.isInteger(offset))throw nodeRange("offset","an integer",offset);
  if(!this.length)throw Object.assign(new RangeError("Attempt to access memory outside buffer bounds"),{code:"ERR_BUFFER_OUT_OF_BOUNDS"});
  if(offset<0||offset>=this.length)throw nodeRange("offset",">= 0 and <= "+(this.length-1),offset);
  return this[offset]
 }
 indexOf(value,offset=0,encoding){
  if(typeof offset==="string"){encoding=offset;offset=0}
  if(typeof value==="number")return super.indexOf(value&255,offset);
  if(typeof value==="string")value=Buffer.from(value,encoding);
  if(!(value instanceof Uint8Array))throw nodeArgument("value","one of type number or string or an instance of Buffer or Uint8Array",value);
  offset=Math.trunc(+offset)||0;
  if(offset<0)offset=Math.max(this.length+offset,0);
  if(!value.length)return Math.min(this.length,offset);
  const wide=bufferEncoding(encoding)==="utf16le",end=this.length-value.length;
  for(let i=offset;i<=end;i++){
   i=super.indexOf(value[0],i);
   if(i<0||i>end)break;
   if(wide&&i%2)continue;
   let j=1;
   while(j<value.length&&this[i+j]===value[j])j++;
   if(j===value.length)return i
  }
  return -1
 }
 toString(encoding="utf8",start=0,end=this.length){
  const b=this.subarray(start,end);
  switch(bufferEncoding(encoding)){
  case "hex":return b.toHex();
  case "base64":return web.base64(b);
  case "base64url":return web.base64(b).replace(/\+/g,"-").replace(/\//g,"_").replace(/=+$/,"");
  case "latin1":return Array.from(b,x=>String.fromCharCode(x)).join("");
  case "ascii":return Array.from(b,x=>String.fromCharCode(x&127)).join("");
  case "utf16le":{
   let s="";
   for(let i=1;i<b.length;i+=2)s+=String.fromCharCode(b[i-1]|b[i]<<8);
   return s
  }
  case "utf8":return new TextDecoder("utf-8",{ignoreBOM:true}).decode(b);
  default:throw unknownEncoding(encoding)
  }
 }
 toJSON(){return {type:"Buffer",data:Array.from(this)}}
}
`
