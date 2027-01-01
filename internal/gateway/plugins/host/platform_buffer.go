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
 static allocUnsafeSlow(size){return Buffer.allocUnsafe(size)}
 static alloc(size,fill=0,encoding){
  const b=Buffer.allocUnsafe(size);
  return !b.length||fill===0?b:b.fill(fill,0,b.length,encoding)
 }
 static from(v,encoding,byteLength){
  if(typeof v!=="string"){
   if(v?.type==="Buffer"&&v.length===undefined&&Array.isArray(v.data))v=v.data;
   return new Buffer(v,encoding,byteLength)
  }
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
 static concat(parts,totalLength){
  if(!Array.isArray(parts))throw nodeArgument("list","an instance of Array",parts);
  if(!parts.length)return new Buffer(0);
  if(totalLength!==undefined)bufferNumber("length",totalLength);
  let length=0;
  for(let i=0;i<parts.length;i++){
   const part=parts[i];
   bufferView("list["+i+"]",part);
   length+=part.length
  }
  const out=new Buffer(totalLength??length);
  let offset=0;
  for(const part of parts){
   const remaining=out.length-offset;
   if(!remaining)break;
   if(part.length>remaining){out.set(part.subarray(0,remaining),offset);break}
   out.set(part,offset);
   offset+=part.length
  }
  return out
 }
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
 slice(start,end){return this.subarray(start,end)}
 fill(value,offset,end,encoding){
  const isString=typeof value==="string";
  if(offset===undefined||(isString&&typeof offset==="string")){
   encoding=offset;offset=0;end=this.length
  }else if(isString&&typeof end==="string"){
   encoding=end;end=this.length
  }else if(end===undefined)end=this.length;
  if(isString&&encoding!=null){
   if(typeof encoding!=="string")throw nodeArgument("encoding","of type string",encoding);
   if(encoding&&!bufferEncoding(encoding))throw unknownEncoding(encoding)
  }
  bufferNumber("offset",offset);bufferNumber("end",end,this.length);
  if(end<=offset)return this;
  if(!isString&&!(value instanceof Uint8Array))return super.fill(value,offset,end);
  if(value==="")return super.fill(0,offset,end);
  const pattern=isString?Buffer.from(value,encoding):value;
  if(!pattern.length){
   const received=isString?"'"+value+"'":Buffer.isBuffer(value)?"<Buffer >":"Uint8Array(0) []";
   throw Object.assign(new TypeError("The argument 'value' is invalid. Received "+received),{code:"ERR_INVALID_ARG_VALUE"})
  }
  const target=this.subarray(offset,end);
  target.set(pattern.subarray(0,target.length));
  for(let n=pattern.length;n<target.length;n*=2)target.copyWithin(n,0,n);
  return this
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
 write(string,offset,length,encoding){
  if(offset===undefined){offset=0;length=this.length;encoding="utf8"}
  else if(typeof offset==="string"&&length===undefined){encoding=offset;offset=0;length=this.length}
  else{
   bufferNumber("offset",offset,this.length);
   if(typeof length==="string"){encoding=length;length=undefined}
   if(length!==undefined)bufferNumber("length",length,this.length);
   length=Math.min(length??this.length,this.length-offset)
  }
  const enc=bufferEncoding(encoding||"utf8");
  if(!enc)throw unknownEncoding(encoding);
  checkBufferString(string);
  return writeBufferString(this,string,offset,length,enc)
 }
 copy(target,targetStart,sourceStart,sourceEnd){
  if(!ArrayBuffer.isView(target))throw nodeArgument("target","an instance of Buffer or Uint8Array",target);
  target=new Uint8Array(target.buffer,target.byteOffset,target.byteLength);
  targetStart=copyIndex("targetStart",targetStart);
  sourceStart=copyIndex("sourceStart",sourceStart,this.length);
  sourceEnd=sourceEnd===undefined?this.length:copyIndex("sourceEnd",sourceEnd);
  const n=Math.min(sourceEnd-sourceStart,this.length-sourceStart,target.length-targetStart);
  if(n<=0)return 0;
  target.set(this.subarray(sourceStart,sourceStart+n),targetStart);
  return n
 }
 swap16(){return swapBytes(this,2)}
 swap32(){return swapBytes(this,4)}
 swap64(){return swapBytes(this,8)}
 includes(value,offset,encoding){return this.indexOf(value,offset,encoding)!==-1}
 indexOf(value,offset=0,encoding){return searchBuffer(this,value,offset,encoding,false)}
 lastIndexOf(value,offset=undefined,encoding){return searchBuffer(this,value,offset,encoding,true)}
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
Object.defineProperties(Buffer.prototype,{
 parent:{enumerable:true,get(){if(Buffer.isBuffer(this))return this.buffer}},
 offset:{enumerable:true,get(){if(Buffer.isBuffer(this))return this.byteOffset}}
});
Buffer.prototype.toLocaleString=Buffer.prototype.toString;
Buffer.prototype.inspect=function inspect(depth,options){
 const shown=this.subarray(0,50),extra=this.length-shown.length;
 const bytes=shown.toHex().replace(/(..)(?=.)/g,"$1 ");
 return "<Buffer "+bytes+(extra?" ... "+extra+" more byte"+(extra===1?"":"s"):"")+">"
};
Buffer.prototype[Symbol.for("nodejs.util.inspect.custom")]=Buffer.prototype.inspect;
function searchBuffer(buffer,value,offset,encoding,reverse){
 if(typeof offset==="string"){encoding=offset;offset=undefined}
 offset=Math.trunc(+offset);
 if(Number.isNaN(offset))offset=reverse?buffer.length:0;
 const find=reverse?Uint8Array.prototype.lastIndexOf:Uint8Array.prototype.indexOf;
 if(typeof value==="number")return find.call(buffer,value&255,offset);
 const isString=typeof value==="string";
 if(isString){
  if(encoding==="")throw unknownEncoding(encoding);
  value=Buffer.from(value,encoding)
 }
 if(!(value instanceof Uint8Array))throw nodeArgument("value","one of type number or string or an instance of Buffer or Uint8Array",value);
 const wide=bufferEncoding(encoding)==="utf16le";
 if(wide&&value.length===1)return -1;
 const length=wide?buffer.length-buffer.length%2:buffer.length;
 if(offset<0){
  offset+=(isString?length:buffer.length);
  if(reverse&&offset<0&&value.length)return -1;
  offset=Math.max(0,offset)
 }
 if(!value.length)return Math.min(length,offset);
 // Node checks the byte range before truncating byte-array searches to whole units.
 let size=value.length;
 if(wide&&!isString){
  if(size>length||!reverse&&offset+size>length)return -1;
  if(!reverse)offset-=offset%2;
  size-=size%2
 }
 const end=length-size;
 for(let i=reverse?Math.min(offset,end):offset;i>=0&&i<=end;i+=reverse?-1:1){
  i=find.call(buffer,value[0],i);
  if(i<0||i>end)break;
  if(wide&&i%2)continue;
  let j=1;
  while(j<size&&buffer[i+j]===value[j])j++;
  if(j===size)return i
 }
 return -1
}
function writeBufferString(target,string,offset,length,enc){
 if(!length)return 0;
 // Keep a possible surrogate pair intact until the UTF-8 byte boundary is known.
 if(enc==="utf8")string=string.slice(0,length+1);
 else if(enc==="utf16le")string=string.slice(0,Math.floor(length/2));
 else if(enc==="ascii"||enc==="latin1")string=string.slice(0,length);
 else if(enc==="hex")string=string.slice(0,length*2);
 else if(enc==="base64"||enc==="base64url"){
  const limit=Math.ceil(length*4/3);
  if(string.length>limit){
   // Count only alphabet characters. Node also accepts unpadded input and ignores whitespace.
   let i=0,n=0;
   while(i<string.length&&n<limit){
    const c=string[i++];if(c==="=")break;
    if(/[A-Za-z0-9+/_-]/.test(c))n++
   }
   string=string.slice(0,i)
  }
 }
 const data=Buffer.from(string,enc);
 let n=Math.min(length,data.length);
 if(enc==="utf8")while(n<data.length&&(data[n]&192)===128)n--;
 target.set(data.subarray(0,n),offset);
 return n
}
function checkBufferString(string){
 if(typeof string!=="string")throw Object.assign(new TypeError("argument must be a string"),{code:"ERR_INVALID_ARG_TYPE"})
}
function bufferIndexError(){
 return Object.assign(new RangeError("Index out of range"),{code:"ERR_OUT_OF_RANGE"})
}
function bufferBoundsError(key){
 return Object.assign(new RangeError('"'+key+'" is outside of buffer bounds'),{code:"ERR_BUFFER_OUT_OF_BOUNDS"})
}
for(const enc of ["ascii","base64","base64url","latin1","hex","ucs2","utf8"]){
 const strict=enc==="ascii"||enc==="latin1"||enc==="utf8";
 Buffer.prototype[enc+"Slice"]=function(start,end){
  if(!this.length)return "";
  start=Math.trunc(+start)||0;
  end=end===undefined?this.length:Math.trunc(+end)||0;
  if(start<0||end<0||end>start&&end>this.length)throw bufferIndexError();
  return Buffer.prototype.toString.call(this,enc,start,end)
 };
 Buffer.prototype[enc+"Write"]=function(string,offset,length){
  if(offset===undefined)offset=0;
  // Only these three encodings validate the untruncated range.
  if(strict){
   if(offset<0||offset>this.length)throw bufferBoundsError("offset");
   if(length===undefined)length=this.length-offset;
   if(length<0||length>this.length-offset)throw bufferBoundsError("length")
  }
  checkBufferString(string);
  offset=Math.trunc(+offset)||0;
  length=length===undefined?this.length-offset:Math.trunc(+length)||0;
  if(offset<0)throw bufferIndexError();
  if(offset>this.length)throw bufferBoundsError("offset");
  if(length<0)throw bufferIndexError();
  return writeBufferString(this,string,offset,Math.min(length,this.length-offset),bufferEncoding(enc))
 }
}
function copyIndex(name,value,max){
 const index=Math.floor(+value);
 if(!Number.isFinite(index))return 0;
 if(index<0||index>max)throw nodeRange(name,max===undefined?">= 0":">= 0 && <= "+max,index);
 return index
}
function swapBytes(b,size){
 if(b.length%size)throw Object.assign(new RangeError("Buffer size must be a multiple of "+size*8+"-bits"),{code:"ERR_INVALID_BUFFER_SIZE"});
 for(let i=0;i<b.length;i+=size){
  for(let lo=i,hi=i+size-1;lo<hi;lo++,hi--){
   const x=b[lo];b[lo]=b[hi];b[hi]=x
  }
 }
 return b
}
function checkBufferOffset(b,offset,size){
 if(typeof offset!=="number")throw nodeArgument("offset","of type number",offset);
 if(!Number.isInteger(offset))throw nodeRange("offset","an integer",offset);
 const max=b.length-size;
 if(max<0)throw Object.assign(new RangeError("Attempt to access memory outside buffer bounds"),{code:"ERR_BUFFER_OUT_OF_BOUNDS"});
 if(offset<0||offset>max)throw nodeRange("offset",">= 0 and <= "+max,offset)
}
function checkBufferSize(size){
 if(typeof size!=="number")throw nodeArgument("byteLength","of type number",size);
 if(!Number.isInteger(size))throw nodeRange("byteLength","an integer",size);
 if(size<1||size>6)throw nodeRange("byteLength",">= 1 and <= 6",size)
}
function bufferInteger(value,offset,size,signed){
 const big=size===8,bits=size*8-(signed?1:0);
 if(!big){
  if(typeof value==="bigint")throw new TypeError("Cannot convert a BigInt value to a number");
  value=+value;
  if(size===1&&typeof offset!=="number")throw nodeArgument("offset","of type number",offset)
 }
 const limit=big?1n<<BigInt(bits):2**bits,min=signed?-limit:0,max=limit-(big?1n:1);
 if(value<min||value>max){
  const power=big?"2n ** "+bits+"n":"2 ** "+bits;
  const range=size<=4?">= "+min+" and <= "+max:">= "+(signed?"-("+power+")":big?"0n":"0")+" and < "+power;
  let received=String(value);
  if(value>2**32||value<-(2**32))received=received.replace(/\B(?=(\d{3})+(?!\d))/g,"_");
  throw nodeRange("value",range,received+(typeof value==="bigint"?"n":""))
 }
 return value
}
function bufferMethods(suffix,read,write){
 for(const [prefix,method] of [["read",read],["write",write]]){
  const name=prefix+suffix;
  Object.defineProperty(method,"name",{value:name});
  Buffer.prototype[name]=method;
  if(suffix.includes("UInt"))Buffer.prototype[name.replace("UInt","Uint")]=method
 }
}
for(const order of ["LE","BE"]){
 const little=order==="LE";
 for(const [type,size] of [["Uint8",1],["Int8",1],["Uint16",2],["Int16",2],["Uint32",4],["Int32",4],
  ["BigUint64",8],["BigInt64",8],["Float32",4],["Float64",8]]){
  if(size===1&&!little)continue;
  const float=type.startsWith("Float"),signed=type.includes("Int");
  const suffix=(float?(size===4?"Float":"Double"):type.replace("Uint","UInt"))+(size===1?"":order);
  bufferMethods(suffix,function(offset=0){
   checkBufferOffset(this,offset,size);
   return new DataView(this.buffer,this.byteOffset,this.length)["get"+type](offset,little)
  },function(value,offset=0){
   value=float?+value:bufferInteger(value,offset,size,signed);
   checkBufferOffset(this,offset,size);
   if(!float&&size===8&&typeof value!=="bigint")throw new TypeError("Cannot mix BigInt and other types, use explicit conversions");
   new DataView(this.buffer,this.byteOffset,this.length)["set"+type](offset,value,little);
   return offset+size
  })
 }
 for(const signed of [false,true]){
  bufferMethods((signed?"Int":"UInt")+order,function(offset,size){
   if(offset===undefined)throw nodeArgument("offset","of type number",offset);
   checkBufferSize(size);
   checkBufferOffset(this,offset,size);
   let value=0;
   for(let i=0;i<size;i++)value=value*256+this[offset+(little?size-1-i:i)];
   return signed&&value>=2**(size*8-1)?value-2**(size*8):value
  },function(value,offset,size){
   checkBufferSize(size);
   value=bufferInteger(value,offset,size,signed);
   checkBufferOffset(this,offset,size);
   // Node splits 5- and 6-byte writes into a low word and a floored high word.
   const high=Math.floor(value/2**32);
   for(let i=0;i<size;i++)this[offset+(little?i:size-1-i)]=i<4?value>>>(8*i):high>>>(8*(i-4));
   return offset+size
  })
 }
}
`
