package host

const httpSource = `
const nativeStreams=new WeakMap();
function jsStream(s){
 const readable=readBody(s);
 const writable=new WritableStream({write:b=>s.write(b),close:()=>s.close(),abort:e=>s.abort(e)});
 const stream={readable,writable,close:()=>s.shutdown()};
 nativeStreams.set(stream,s.stream);return stream
}
function streamAdapter(stream){
 if(nativeStreams.has(stream))return nativeStreams.get(stream);
 let reader,writer;
 return {async read(){reader??=stream.readable.getReader();const r=await reader.read();return r.done?null:r.value},
  write:b=>(writer??=stream.writable.getWriter()).write(b),
  cancel:r=>(reader??=stream.readable.getReader()).cancel(r),
  abort:r=>(writer??=stream.writable.getWriter()).abort(r),
  close:()=>(writer??=stream.writable.getWriter()).close()}
}
function nativeDialer(){
 const handle=go.dialer();
 return {async connect(host,port,{tls,signal}={}){
  if(signal?.aborted)PF.throwAbort(signal);
  const socket=jsStream(await go.transport("dial",handle,{host,port,tls}));
  signal?.addEventListener("abort",()=>socket.close(),{once:true});return socket
 },startTls:userspaceTls}
}
class WebSocketUpgradeRejectedError extends Error{
 constructor(response){
  super("WebSocket upgrade rejected with HTTP "+response.status+(response.statusText?" "+response.statusText:""));
  this.name="WebSocketUpgradeRejectedError";this.response=response;Object.assign(this,response)
 }
}
function toRequestInit(init,...override){
 const {body,signal,...out}=init;
 if(signal!==undefined)out.signal=signal;
 if(!override.length&&H.isReplayableBody(body))throw new TypeError("ReplayableBody must be lowered to a native BodyInit before calling toRequestInit");
 const selected=override.length?override[0]:body;
 if(selected!==undefined)out.body=selected;
 return out
}
function replayableLength(body){
 if(!Number.isSafeInteger(body.contentLength)||body.contentLength<0)throw new RangeError("Replayable body content length must be a non-negative safe integer");
 return body.contentLength
}
async function readReplayableBody(body){
 const length=replayableLength(body),reader=(await body.open()).getReader(),parts=[];let count=0;
 try{
  for(;;){
   const {done,value}=await reader.read();
   if(done)break;
   if(!(value instanceof Uint8Array))throw new TypeError("Replayable body stream yielded a non-Uint8Array chunk");
   if((count+=value.length)>length)throw new RangeError("Replayable body stream exceeded its declared content length");
   parts.push(value)
  }
  if(count!==length)throw new RangeError("Replayable body stream ended before its declared content length");
  return concat(parts)
 }catch(e){try{await reader.cancel(e)}catch{}throw e}
 finally{reader.releaseLock()}
}
function directFetcher(url,init){
 if(!H.isReplayableBody(init.body))return fetch(url,toRequestInit(init));
 const size=replayableLength(init.body),headers=new Headers(init.headers);
 headers.set("content-length",size);
 return fetch(url,{...toRequestInit(init,init.body.open()),headers,duplex:"half"})
}
async function userspaceTls(transport,opts){
 opts.signal?.throwIfAborted();
 const stream=jsStream(await go.transport("tls",streamAdapter(transport),opts));
 opts.signal?.addEventListener("abort",()=>stream.close(),{once:true});return stream
}
async function fetchOnStream(stream,request,prefix,decoders,signal){
 let {body}=request;
 if(H.isReplayableBody(body))body=await readReplayableBody(body);
 else if(body!=null)body=bytes(body);
 const r=await raceSignal(go.transport("http",streamAdapter(stream),{...request,headers:[...request.headers??[]],prefix,body}),signal);
 return new Response(readBody(r.reader),r)
}
async function wsUpgradeAndFrame(stream,init){
 init.signal?.throwIfAborted();
 return jsStream(await go.transport("upgrade",streamAdapter(stream),{...init,headers:[...init.headers??[]]}))
}
async function wsConnectOnStream(stream,init){
 init.signal?.throwIfAborted();
 const s=await go.transport("connect",streamAdapter(stream),{...init,headers:[...init.headers??[]]});
 if(s.rejected)throw new WebSocketUpgradeRejectedError(s.rejected);
 return socketConnection(s)
}
function socketConnection(s){
 return {readable:readBody(s),responseHeaders:s.responseHeaders,get isOpen(){return s.isOpen()},get closeInfo(){return s.info()},closed:s.closed(),
  async sendText(v,opts={}){opts.signal?.throwIfAborted();return s.sendText(typeof v==="string"?v:await new Response(H.isReplayableBody(v)?v.open():v).text())},
  async sendBinary(v,opts={}){opts.signal?.throwIfAborted();return s.sendBinary(v)},
  close(code=1000,reason=""){return s.close(code,reason)},abort(reason){return s.abort(reason)}}
}
async function wsConnectViaFetch(upgradeFetch,httpUrl,init={}){
 const headers=new Headers(init.headers);
 headers.set("Upgrade","websocket");
 if(init.subprotocols?.length)headers.set("Sec-WebSocket-Protocol",init.subprotocols.join(", "));
 const res=await upgradeFetch(httpUrl,{method:"GET",headers,signal:init.signal});
 if(res.status!==101)throw new WebSocketUpgradeRejectedError({status:res.status,statusText:res.statusText,headers:[...res.headers],body:(await res.bytes()).slice(0,65536)});
 const ws=res.webSocket;
 if(!ws)throw new Error("WebSocket upgrade response returned 101 without a WebSocket handle");
 ws.accept();
 let info,ctrl;
 const closed=Promise.withResolvers();
 const readable=new ReadableStream({start(c){ctrl=c},cancel(){close()}});
 function finish(value,error){
  if(info)return;
  info=value;
  for(const [name,fn] of Object.entries(handlers))ws.removeEventListener(name,fn);
  if(error)ctrl.error(error);else ctrl.close();
  closed.resolve(info)
 }
 function close(code=1000,reason=""){
  if(info)return;
  try{ws.close(code>=3000&&code<=4999?code:1000,new TextDecoder().decode(web.encode(reason).slice(0,123)))}catch{}
  finish({code,reason,wasClean:true})
 }
 const handlers={
  message:e=>ctrl.enqueue(H.toWebSocketMessage(e.data)),
  close:e=>finish({code:e.code,reason:e.reason,wasClean:e.wasClean}),
  error:e=>finish({code:1006,reason:"",wasClean:false},e instanceof Error?e:new Error("WebSocket error"))
 };
 for(const [name,fn] of Object.entries(handlers))ws.addEventListener(name,fn);
 return {readable,closed:closed.promise,get closeInfo(){return info??null},get isOpen(){return !info&&ws.readyState===1},responseHeaders:[...res.headers],
  async sendText(v,opts){opts?.signal?.throwIfAborted();ws.send(typeof v==="string"?v:await new Response(H.isReplayableBody(v)?v.open():v).text())},
  async sendBinary(v,opts){opts?.signal?.throwIfAborted();ws.send(v)},close,abort:r=>close(1011,String(r??""))}
}
function findHttpBodySourceError(e){
 const seen=new Set(),stack=[e];
 while(stack.length){
  const x=stack.pop();
  if(!x||typeof x!=="object"||seen.has(x))continue;
  seen.add(x);
  if(x instanceof Error&&x[Symbol.for("floway.http.bodySourceError")]===true)return x;
  if(x instanceof AggregateError)stack.push(...x.errors.toReversed());
  if("cause" in x)stack.push(x.cause)
 }
 return null
}
function isFailoverTransportError(e){
 if(findHttpBodySourceError(e))return false;
 if(e instanceof AggregateError)return e.errors.length>0&&e.errors.every(isFailoverTransportError);
 return e instanceof Error&&e[H.HTTP_TRANSPORT_FAILURE]===true
}
Object.assign(H,{WebSocketUpgradeRejectedError,toRequestInit,readReplayableBody,directFetcher,userspaceTls,fetchOnStream,
 wsUpgradeAndFrame,wsConnectOnStream,wsConnectViaFetch,findHttpBodySourceError,isFailoverTransportError});
`
