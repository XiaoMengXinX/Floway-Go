package host

import "testing"

func TestWebCodecs(t *testing.T) {
	r := testRealm(t)
	for _, tc := range []struct{ name, body string }{
		{"FormData", `
 const f=new FormData();
 f.append('x"\ny','a\rb\nc\r\nd');
 f.append("file",new Blob(["\nraw\r"]),'测"\n试.txt');
 const response=new Response(f);
 const boundary=response.headers.get("content-type").split("boundary=")[1];
 const data=await response.clone().text();
 const expected=[
  "--"+boundary,'Content-Disposition: form-data; name="x%22%0D%0Ay"',"","a","b","c","d",
  "--"+boundary,'Content-Disposition: form-data; name="file"; filename="测%22%0A试.txt"',
  "Content-Type: application/octet-stream","","\nraw\r","--"+boundary+"--",""
 ].join("\r\n");
 check(data===expected,JSON.stringify(data));
 const form=await response.formData();
 check(form.get('x"\r\ny')==="a\r\nb\r\nc\r\nd","field name");
 check(form.get("file").name==='测"\n试.txt',"filename")`},
		{"input", `
 const decoder=new TextDecoder();
 for(const v of ["abc",null,42,[],{}]){
  let error;
  try{decoder.decode(v)}catch(e){error=e}
  check(error instanceof TypeError&&error.code==="ERR_INVALID_ARG_TYPE"&&
   error.message==='The "list" argument must be an instance of SharedArrayBuffer, ArrayBuffer or ArrayBufferView.',"input "+v+": "+error)
 }
 const b=Uint8Array.of(65,66);
 check(decoder.decode(new DataView(b.buffer,1,1))==="B"&&decoder.decode(b.buffer)==="AB","view");
 check(decoder.decode()===""&&decoder.decode(undefined)==="","empty");
 decoder.decode(Uint8Array.of(0xe2),{stream:true});
 let error;
 try{decoder.decode("abc",{stream:true})}catch(e){error=e}
 check(error instanceof TypeError&&error.message==='The "input" argument must be an instance of ArrayBuffer or ArrayBufferView. Received type string (\'abc\')',"stream input");
 check(decoder.decode(Uint8Array.of(0x82,0xac))==="€","pending input")`},
		{"latin1", `
 for(const fatal of [false,true]){
  const d=new TextDecoder("latin1",{fatal});
  check(d.encoding==="windows-1252","encoding");
  const text=d.decode(Uint8Array.of(0x80,0x81,0x8d,0x8f,0x90,0x9d,0xe9));
  check(text==="€\x81\x8d\x8f\x90\x9dé",JSON.stringify(text))
 }`},
		{"stream", `
 const d=new TextDecoder();
 const feed=(...bytes)=>d.decode(Uint8Array.of(...bytes),{stream:true});
 check(feed(0xe2,0x41)==="�A","invalid continuation");
 check(feed(0xf0,0x80)==="��"&&feed(0xed,0xa0)==="��","invalid range");
 check(feed(0xf0,0x9f,0x98)===""&&feed(0x80)==="😀","split scalar");
 check(feed(0xe2,0xe2)==="�"&&feed(0x82,0xac)==="€","invalid then split");
 check(feed(0xf0,0x9f)===""&&d.decode()==="�","flush")`},
		{"fatal", `
 const d=new TextDecoder("utf-8",{fatal:true});
 d.decode(Uint8Array.of(0xe2),{stream:true});
 let error;
 try{d.decode(Uint8Array.of(65),{stream:true})}catch(e){error=e}
 check(error instanceof TypeError&&error.code==="ERR_ENCODING_INVALID_ENCODED_DATA"&&
  error.message==="The encoded data was not valid for encoding utf-8","invalid continuation");
 check(d.decode(Uint8Array.of(66))==="B","after error")`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			fn, err := r.run(ctx, "evaluate", `(async()=>{
 const check=(ok,msg)=>{if(!ok)throw new Error(msg)};
`+tc.body+`})`)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Call(ctx, &Function{fn.(*Reference)}, nil); err != nil {
				t.Fatal(err)
			}
		})
	}
}
