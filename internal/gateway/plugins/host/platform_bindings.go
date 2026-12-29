package host

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"sync"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

func streamReader(ctx context.Context, body io.ReadCloser) *jsonx.Object {
	if body == nil {
		return nil
	}
	closeBody := sync.OnceValue(body.Close)
	stop := context.AfterFunc(ctx, func() { _ = closeBody() })
	var terminal error
	return object("read", asyncCallback(func(_ context.Context, _ []any) (any, error) {
		if terminal == nil {
			buf := make([]byte, 32*1024)
			n, err := body.Read(buf)
			terminal = err
			if n > 0 {
				return buf[:n], nil
			}
		}
		if terminal == nil {
			return []byte{}, nil
		}
		stop()
		_ = closeBody()
		if terminal == io.EOF {
			return nil, nil
		}
		return nil, terminal
	}), "cancel", asyncCallback(func(context.Context, []any) (any, error) { stop(); return nil, closeBody() }))
}

func fetchResponse(ctx context.Context, res *httpx.Response) *jsonx.Object {
	pairs := jsonx.NewArray()
	for _, line := range res.Headers.Lines() {
		pairs.Append(jsonx.NewArray(line.Name, line.Value))
	}
	return object("status", res.Status, "statusText", res.StatusText, "headers", pairs, "reader", streamReader(ctx, res.Body), "url", res.URL, "redirected", res.Redirected)
}

type bytesStore interface {
	Get(context.Context, string) ([]byte, error)
	Put(context.Context, string, []byte) error
}

func storage(s bytesStore) *jsonx.Object {
	result := object("get", asyncCallback(func(ctx context.Context, a []any) (any, error) {
		b, err := s.Get(ctx, str(a[0]))
		if b == nil {
			return nil, err
		}
		return b, err
	}), "put", asyncCallback(func(ctx context.Context, a []any) (any, error) {
		return jsonx.Undefined, s.Put(ctx, str(a[0]), a[1].([]byte))
	}))
	if files, ok := s.(platform.FileStore); ok {
		result.Set("getStream", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			r, err := files.GetStream(ctx, str(a[0]))
			if err != nil {
				return nil, err
			}
			return streamReader(ctx, r), nil
		}))
		result.Set("putStream", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			return jsonx.Undefined, files.PutStream(ctx, str(a[0]), bytes.NewReader(a[1].([]byte)))
		}))
		result.Set("deleteKeys", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			return jsonx.Undefined, files.DeleteKeys(ctx, stringsOf(asArray(a[0])))
		}))
	}
	if cache, ok := s.(platform.ImageCacheStore); ok {
		result.Set("sweepExpired", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			return jsonx.Undefined, cache.SweepExpired(ctx, time.UnixMilli(int64(integer(a[0]))))
		}))
	}
	return result
}

func platformDependencies() *jsonx.Object {
	return object("policy", object("ttlMs", platform.ImageCacheTTL.Milliseconds(), "refreshIfOlderThanMs", platform.ImageCacheRefreshAge.Milliseconds()),
		"files", callback(func(context.Context, []any) (any, error) { return storage(platform.GetFileStore()), nil }),
		"images", callback(func(context.Context, []any) (any, error) { return storage(platform.GetImageCacheStore()), nil }),
		"external", callback(func(context.Context, []any) (any, error) {
			f := platform.GetExternalResourceFetcher()
			return asyncCallback(func(ctx context.Context, a []any) (any, error) {
				u, err := weburl.Parse(str(a[0]))
				if err != nil {
					return nil, err
				}
				res, err := f(ctx, u)
				if err != nil {
					return nil, err
				}
				return fetchResponse(ctx, res), nil
			}), nil
		}),
		"encoders", callback(func(context.Context, []any) (any, error) {
			out := jsonx.NewObject()
			for _, enc := range platform.ContentEncoders() {
				out.Set(enc.Coding, asyncCallback(func(_ context.Context, a []any) (any, error) { return enc.Encode(a[0].([]byte)), nil }))
			}
			return out, nil
		}),
		"decoders", callback(func(context.Context, []any) (any, error) {
			out := jsonx.NewObject()
			for _, d := range platform.ContentDecoders() {
				out.Set(d.Coding, asyncCallback(func(_ context.Context, a []any) (any, error) {
					r, err := d.Decode(io.NopCloser(bytes.NewReader(a[0].([]byte))))
					if err != nil {
						return nil, err
					}
					defer r.Close()
					return io.ReadAll(r)
				}))
			}
			return out, nil
		}),
		"sha", callback(func(context.Context, []any) (any, error) {
			h := sha256.New()
			return object("update", callback(func(_ context.Context, a []any) (any, error) {
				_, err := h.Write(a[0].([]byte))
				return jsonx.Undefined, err
			}),
				"digest", callback(func(context.Context, []any) (any, error) { return hex.EncodeToString(h.Sum(nil)), nil })), nil
		}))
}

const dependencySource = `
function iterateReadableStream(stream){
 const reader=stream.getReader(),pending=new Set();
 let done=false,closing;
 function release(){if(done&&!pending.size)reader.releaseLock()}
 return {
  [Symbol.asyncIterator](){return this},
  async next(){
   if(done)return {done:true,value:undefined};
   const read=reader.read();pending.add(read);
   try{const item=await read;if(item.done)done=true;return item}
   catch(e){done=true;throw e}
   finally{pending.delete(read);release()}
  },
  async return(value){
   if(!done){
    done=true;closing=reader.cancel(value);
    release()
   }
   await closing;
   return {done:true,value}
  }
 }
}
function readBody(reader){
 if(!reader)return null;
 return new ReadableStream({
  async pull(c){const b=await reader.read();if(b===null)c.close();else c.enqueue(b)},
  cancel:reason=>reader.cancel(reason)
 },{highWaterMark:0})
}
function verifyBlobStream(source,{fileKey,byteLength,sha256}){
 const hash=go.deps.sha(),reader=source.getReader();let count=0;
 async function cancel(reason){try{await reader.cancel(reason)}catch{}finally{reader.releaseLock()}}
 return new ReadableStream({cancel,async pull(c){
  for(;;){
   let r;
   try{r=await reader.read()}catch(e){reader.releaseLock();throw e}
   if(r.done){
    reader.releaseLock();
    if(count!==byteLength)throw new VerifiedBlobError("Blob size mismatch for "+fileKey+": expected "+byteLength+", got "+count);
    if(hash.digest()!==sha256)throw new VerifiedBlobError("Blob hash mismatch for "+fileKey);
    c.close();return
   }
   const v=r.value;
   let error;
   if(!(v instanceof Uint8Array))error=new VerifiedBlobError("Blob stream yielded a non-Uint8Array chunk: "+fileKey);
   else if(count+v.byteLength>byteLength)error=new VerifiedBlobError("Blob size mismatch for "+fileKey+": exceeded expected "+byteLength+" bytes");
   if(error){await cancel(error);throw error}
   if(!v.byteLength)continue;
   count+=v.byteLength;hash.update(v);c.enqueue(v);return
  }
 }},{highWaterMark:0})
}
function sleep(ms,signal){
 return new Promise((resolve,reject)=>{
  const abort=()=>{clearTimeout(timer);reject(signal.reason??new DOMException("Aborted","AbortError"))};
  const timer=setTimeout(()=>{signal?.removeEventListener("abort",abort);resolve()},ms);
  if(signal?.aborted)abort();else signal?.addEventListener("abort",abort,{once:true})
 })
}
const deps={};
const portableEncoders=new Map(["gzip","deflate"].map(format=>[format,async value=>web.compress(format,value,false)]));
function nativeFiles(){
 const files=go.deps.files();
 const {getStream,putStream}=files;
 files.getStream=async key=>readBody(await getStream(key));
 files.putStream=async(key,stream)=>putStream(key,await new Response(stream).bytes());
 return files
}
function nativeExternal(){
 const f=go.deps.external();return async url=>{const r=await f(String(url));return new Response(readBody(r.reader),r)}
}
function nativeDecoders(){
 return new Map(Object.entries(go.deps.decoders()).map(([name,fn])=>[name,()=>{
  const parts=[];return new TransformStream({transform:v=>parts.push(v),async flush(c){c.enqueue(await fn(concat(parts)))}})
 }]))
}
Object.assign(PF,{
 IMAGE_CACHE_POLICY:go.deps.policy,verifyBlobStream,sleep,throwAbort:s=>{throw H.signalAbortReason(s)},
 initEnv:fn=>{deps.env=fn},getEnvOptional:(k,def)=>deps.env?deps.env(k)??def:go.platform.getEnvOptional(k,def),
 initRuntimeKind:kind=>{deps.kind=kind},getRuntimeKind:()=>deps.kind??go.platform.getRuntimeKind(),
 initTimingSafeEqual:fn=>{deps.equal=fn},timingSafeEqual:(a,b)=>(deps.equal??go.platform.timingSafeEqual)(a,b),
 initExternalResourceFetcher:f=>{deps.external=f},getExternalResourceFetcher:()=>deps.external??=nativeExternal(),
 initFileStore:s=>{deps.files=s},getFileStore:()=>deps.files??=nativeFiles(),
 initImageCacheStore:s=>{deps.images=s},getImageCacheStore:()=>deps.images??=go.deps.images(),
 initSocketDial:s=>{deps.socket=s},getSocketDial:()=>deps.socket??=nativeDialer(),
 initFetch(f,options){deps.fetch=f;deps.decoders=options?.decoders??new Map();deps.webSocketFetch=options?.webSocketFetch},
 getFetch:()=>deps.fetch??=gw.fetch(),
 getWebSocketFetch(){if(!deps.fetch)PF.getFetch();return deps.webSocketFetch},
 getHttpContentDecoders:()=>deps.decoders??=nativeDecoders(),
 initHttpContentEncoders(encoders,factory=undefined){deps.encoders=new Map([...portableEncoders,...encoders]);deps.response=factory},
 getHttpContentEncoders:()=>deps.encoders??=new Map(Object.entries(go.deps.encoders())),
 createEncodedResponse:(bytes,init)=>deps.response?deps.response(bytes,init):new Response(bytes,init)
});
`
