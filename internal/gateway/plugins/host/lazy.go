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
 if(!store)throw new Error("Cannot unspill LazyText without a fileStore");
 const {fileKey:key,rawByteLength,textByteLength}=blob;
 const data=await store.get(key);
 if(data==null)throw new Error("External lazy-text blob missing: "+key);
 if(data.byteLength!==rawByteLength)throw new Error("External lazy-text blob size mismatch for "+key+": expected "+rawByteLength+", got "+data.byteLength);
 if(await sha256Hex(data)!==blob.sha256)throw new Error("External lazy-text blob hash mismatch for "+key);
 if(blob.encoding==="base64-binary"){
  const text=web.base64(data);
  if(text.length!==textByteLength)throw new Error("External lazy-text base64 length mismatch for "+key+": expected "+textByteLength+", got "+text.length);
  return text
 }
 return new TextDecoder("utf-8",{fatal:true,ignoreBOM:true}).decode(data)
}
async function unspillLazyText(x,store,cache=new Map()){
 if(!lazyValues.has(x))return x;
 const chunks=await Promise.all(x.chunks.map(({kind,text,blob})=>{
  if(kind==="inline")return text;
  const key=[blob.fileKey,blob.encoding,blob.rawByteLength,blob.textByteLength,blob.sha256].join("\0");
  if(!cache.has(key))cache.set(key,readBlob(blob,store));
  return cache.get(key)
 }));
 return chunks.join("")
}
async function expandLazy(x,store,match,cache){
 if(x===null||typeof x!=="object"||JSON.isRawJSON(x)||ArrayBuffer.isView(x))return x;
 if(lazyValues.has(x))return match?x:unspillLazyText(x,store,cache);
 const keys=Object.keys(x),isArray=Array.isArray(x);
 const items=await Promise.all(keys.map(k=>{
  const v=x[k];
  if(!v||typeof v!=="object"||JSON.isRawJSON(v)||ArrayBuffer.isView(v))return v;
  return expandLazy(v,store,match&&!isArray&&match(x,k)?undefined:match,cache)
 }));
 if(items.every((v,i)=>Object.is(v,x[keys[i]])))return x;
 return isArray?items:Object.fromEntries(keys.map((k,i)=>[k,items[i]]))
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
		JSONEscapedByteLength: int64(integer(blob.Field("jsonEscapedByteLength"))), SHA256: textField(blob, "sha256"), TextHash: textField(blob, "textHash"),
		TextHashPresent: textHashPresent,
	}
}
func blobValue(b jsonx.BlobRef) *jsonx.Object {
	ref := object("fileKey", b.FileKey, "encoding", string(b.Encoding), "rawByteLength", b.RawByteLength, "textByteLength", b.TextByteLength, "jsonEscapedByteLength", b.JSONEscapedByteLength, "sha256", b.SHA256)
	if b.TextHash != "" || b.TextHashPresent {
		ref.Set("textHash", b.TextHash)
	}
	return ref
}
