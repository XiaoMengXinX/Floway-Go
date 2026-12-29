package host

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func toLazy(chunks *jsonx.Array) any {
	parts := make([]jsonx.LazyChunk, 0, chunks.Len())
	for _, v := range chunks.All() {
		chunk := asObject(v)
		blob := obj(chunk, "blob")
		if blob == nil {
			parts = append(parts, jsonx.InlineChunk(textField(chunk, "text")))
			continue
		}
		parts = append(parts, jsonx.BlobChunk(blobRef(blob)))
	}
	return jsonx.NewText(parts...)
}
func fromLazy(v jsonx.LazyText) *jsonx.Array {
	a := jsonx.NewArray()
	for _, chunk := range v.Chunks() {
		b := chunk.Blob
		if b == nil {
			a.Append(object("kind", "inline", "text", chunk.Text))
			continue
		}
		ref := blobValue(*b)
		a.Append(object("kind", "blob", "blob", ref))
	}
	return a
}
func base64Length(f func(any) (int64, bool)) callback {
	return func(_ context.Context, a []any) (any, error) {
		if n, ok := f(a[0]); ok {
			return n, nil
		}
		return nil, nil
	}
}

const lazySource = `
async function readBlob(blob,store){
 const key=blob.fileKey;
 const data=await store.get(key);
 if(data==null)throw new Error("External lazy-text blob missing: "+key);
 if(blob.encoding==="base64-binary")return web.base64(data);
 return new TextDecoder("utf-8",{fatal:true,ignoreBOM:true}).decode(data)
}
async function unspillLazyText(x,store,cache=new Map()){
 if(!isLazyText(x))return x;
 const chunks=await Promise.all(x.chunks.map(({kind,text,blob})=>{
  if(kind==="inline")return text;
  const key=blob.fileKey+"\0"+blob.encoding;
  if(!cache.has(key)){
   if(!store)throw new Error("Cannot unspill LazyText without a fileStore");
   cache.set(key,readBlob(blob,store))
  }
  return cache.get(key)
 }));
 return chunks.join("")
}
async function expandLazy(x,store,match,cache){
 if(x===null||typeof x!=="object"||JSON.isRawJSON(x)||ArrayBuffer.isView(x))return x;
 if(isLazyText(x))return match?x:unspillLazyText(x,store,cache);
 const keys=Object.keys(x),isArray=Array.isArray(x);
 const items=await Promise.all(keys.map(k=>{
  const v=x[k];
  if(!v||typeof v!=="object"||JSON.isRawJSON(v)||ArrayBuffer.isView(v))return v;
  return expandLazy(v,store,match&&!isArray&&match(x,k)?undefined:match,cache)
 }));
 if(items.every((v,i)=>Object.is(v,x[keys[i]])))return x;
 const out=isArray?new Array(x.length):{};
 keys.forEach((k,i)=>Object.defineProperty(out,k,{value:items[i],enumerable:true,writable:true,configurable:true}));
 return out
}
async function unspillAllLazyText(x,store,cache=new Map()){
 return containsLazyText(x)?expandLazy(x,store,undefined,cache):x
}
async function unspillLazyFields(x,store,match){
 return containsLazyText(x)?expandLazy(x,store,match,new Map()):x
}
`

func blobRef(blob *jsonx.Object) jsonx.BlobRef {
	_, textHashPresent := blob.String("textHash")
	return jsonx.BlobRef{
		FileKey: textField(blob, "fileKey"), Encoding: jsonx.BlobEncoding(textField(blob, "encoding")),
		RawByteLength: int64(integer(blob.Field("rawByteLength"))), TextByteLength: int64(integer(blob.Field("textByteLength"))),
		JSONEscapedByteLength: int64(integer(blob.Field("jsonEscapedByteLength"))), TextHash: textField(blob, "textHash"),
		TextHashPresent: textHashPresent,
	}
}
func blobValue(b jsonx.BlobRef) *jsonx.Object {
	ref := object("fileKey", b.FileKey, "encoding", string(b.Encoding), "rawByteLength", b.RawByteLength, "textByteLength", b.TextByteLength, "jsonEscapedByteLength", b.JSONEscapedByteLength)
	if b.TextHash != "" || b.TextHashPresent {
		ref.Set("textHash", b.TextHash)
	}
	return ref
}
