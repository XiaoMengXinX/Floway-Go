package host

import (
	"bytes"
	"context"
	"io"
	"sync"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

func streamReader(ctx context.Context, body io.ReadCloser) *jsonx.Object {
	return sizedStreamReader(ctx, body, 32*1024, 0)
}

func sizedStreamReader(ctx context.Context, body io.ReadCloser, chunkSize int, remaining int64) *jsonx.Object {
	if body == nil {
		return nil
	}
	size := chunkSize
	if remaining > 0 && remaining < int64(size) {
		size = int(remaining)
	}
	closeBody := sync.OnceValue(body.Close)
	stop := context.AfterFunc(ctx, func() { _ = closeBody() })
	var terminal error
	return object("read", asyncCallback(func(_ context.Context, _ []any) (any, error) {
		if terminal == nil {
			buf := make([]byte, size)
			n, err := body.Read(buf)
			terminal = err
			if n > 0 {
				remaining -= int64(n)
				if remaining < 0 {
					size = chunkSize
				}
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

// fileUpload pulls the next JS chunk only after the store consumes the last one.
type fileUpload struct {
	ctx     context.Context
	pull    *Function
	pending []byte
}

func (r *fileUpload) Read(dst []byte) (int, error) {
	if len(dst) == 0 {
		return 0, nil
	}
	for len(r.pending) == 0 {
		chunk, err := Call(r.ctx, r.pull, nil)
		if err != nil {
			return 0, err
		}
		if chunk == nil {
			return 0, io.EOF
		}
		r.pending = chunk.([]byte)
	}
	n := copy(dst, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}

type bytesStore interface {
	Get(context.Context, string) ([]byte, error)
	Put(context.Context, string, []byte) error
}

func blobBindings(files jsonx.BlobStore) *jsonx.Object {
	return object("get", asyncCallback(func(ctx context.Context, a []any) (any, error) {
		var data []byte
		var err error
		if len(a) > 1 {
			data, err = platform.GetRange(ctx, files, str(a[0]), int64(integer(a[1])), int64(integer(a[2])))
		} else {
			data, err = files.Get(ctx, str(a[0]))
		}
		if data == nil {
			return nil, err
		}
		return data, err
	}), "getStream", asyncCallback(func(ctx context.Context, a []any) (any, error) {
		var r io.ReadCloser
		var err error
		if len(a) > 1 {
			r, err = platform.GetStreamRange(ctx, files, str(a[0]), int64(integer(a[1])), int64(integer(a[2])))
		} else {
			r, err = files.GetStream(ctx, str(a[0]))
		}
		if err != nil || r == nil {
			return nil, err
		}
		return sizedStreamReader(ctx, r, 64*1024, 0), nil
	}))
}
func storage(s bytesStore) *jsonx.Object {
	var result *jsonx.Object
	if files, ok := s.(platform.FileStore); ok {
		result = blobBindings(files)
	} else {
		result = object("get", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			b, err := s.Get(ctx, str(a[0]))
			if b == nil {
				return nil, err
			}
			return b, err
		}))
	}
	result.Set("put", asyncCallback(func(ctx context.Context, a []any) (any, error) {
		return jsonx.Undefined, s.Put(ctx, str(a[0]), a[1].([]byte))
	}))
	if files, ok := s.(platform.FileStore); ok {
		result.Set("putStream", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			return jsonx.Undefined, files.PutStream(ctx, str(a[0]), &fileUpload{ctx: ctx, pull: a[1].(*Function)})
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

func fetchContext(ctx context.Context, _ []any) (any, error) {
	// Only the current synchronous turn owns the callbackContext.
	request, cancel := context.WithCancelCause(ctx.(*callbackContext).Context)
	return object("context", goHandle{request}, "cancel", callback(func(_ context.Context, args []any) (any, error) {
		cancel(reason(args))
		return nil, nil
	})), nil
}

func platformDependencies() *jsonx.Object {
	return object("policy", object("ttlMs", platform.ImageCacheTTL.Milliseconds(), "refreshIfOlderThanMs", platform.ImageCacheRefreshAge.Milliseconds()),
		"fetchContext", callback(fetchContext),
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
		}))
}

const dependencySource = fileStoreSource + `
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
function readBody(reader,signal,cancel,remaining){
 if(!reader)return null;
 let abort;
 function finish(){
  reader=null;
  signal?.removeEventListener("abort",abort);
  cancel?.()
 }
 return new ReadableStream({
  start(c){
   if(!signal)return;
   abort=()=>{finish();c.error(signal.reason)};
   signal.addEventListener("abort",abort,{once:true})
  },
  async pull(c){
   let b;
   try{
    b=await reader.read();
    if(reader&&remaining!==undefined&&b!==null){
     remaining-=b.byteLength;
     if(remaining===0)await reader.cancel()
    }
   }catch(e){if(reader)finish();throw e}
   if(!reader)return;
   if(b!==null)c.enqueue(b);
   if(b===null||remaining===0){finish();c.close()}
  },
  cancel(reason){const current=reader;finish();return current.cancel(reason)}
 },{highWaterMark:0})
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
async function fileBody(reader,length){
 if(!reader)return null;
 if(length===0){
  await reader.cancel();
  return new ReadableStream({start(c){c.close()}})
 }
 return readBody(reader,undefined,undefined,length)
}
function nativeFiles(files=go.deps.files()){
 const {get,getStream,putStream}=files;
 function read(fn,key,range){
  return range===undefined?fn(key):fn(key,range.offset,range.length)
 }
 files.get=async(key,range)=>read(get,key,range===undefined?undefined:validateFileStoreByteRange(range));
 files.getStream=async(key,range)=>{
  const valid=range===undefined?undefined:validateFileStoreByteRange(range);
  return fileBody(await read(getStream,key,valid),valid?.length)
 };
 if(putStream)files.putStream=async(key,stream)=>{
  const reader=stream.getReader();
  try{
   await putStream(key,async()=>{
    const {value,done}=await reader.read();
    if(done)return null;
    if(!(value instanceof Uint8Array))throw new TypeError("FsFileStore: putStream yielded a non-Uint8Array chunk");
    return value
   })
  }catch(e){await reader.cancel(e).catch(()=>{});throw e}
  finally{reader.releaseLock()}
 };
 return files
}
function nativeExternal(f=go.deps.external()){
return async url=>{const r=await f(String(url));return new Response(readBody(r.reader),r)}
}
function nativeDecoders(){
 return new Map(Object.entries(go.deps.decoders()).map(([name,fn])=>[name,()=>{
  const parts=[];return new TransformStream({transform:v=>parts.push(v),async flush(c){c.enqueue(await fn(concat(parts)))}})
 }]))
}
Object.assign(PF,{
 IMAGE_CACHE_POLICY:go.deps.policy,sleep,throwAbort:s=>{throw H.signalAbortReason(s)},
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
