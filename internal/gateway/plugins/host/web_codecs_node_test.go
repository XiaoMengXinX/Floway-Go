package host

import "testing"

func TestWebCodecsNode(t *testing.T) {
	r := testRealm(t)
	for _, tc := range []struct{ name, body string }{
		{"decoderState", `
 const d=new TextDecoder("iso-2022-jp",{fatal:true}),other=new TextDecoder("iso-2022-jp");
 const feed=hex=>d.decode(Uint8Array.fromHex(hex),{stream:true});
 check(feed("1b")===""&&feed("24")===""&&feed("4224")==="","split escape and lead byte");
 check(other.decode(Uint8Array.of(36,34))==='$"',"independent decoder");
 check(feed("22")==="あ"&&feed("")===""&&feed("2424")==="い","JIS state");
 check(feed("1b28")===""&&d.decode(Uint8Array.of(66,65))==="A","switch back to ASCII");
 check(feed("1b2442")===""&&d.decode(Uint8Array.of(36,34))==="あ","final chunk");
 check(d.decode(Uint8Array.of(36,34))==='$"',"reset after flush");
 feed("1b244224");
 let error;
 try{d.decode()}catch(e){error=e}
 check(error instanceof TypeError&&error.code==="ERR_ENCODING_INVALID_ENCODED_DATA"&&
  error.message==="The encoded data was not valid for encoding iso-2022-jp","incomplete pair");
 check(d.decode(Uint8Array.of(36,34))==='$"',"reset after failed flush")`},
		{"jisRoman", `
 const d=new TextDecoder("iso-2022-jp",{fatal:true});
 const feed=hex=>d.decode(Uint8Array.fromHex(hex),{stream:true});
 check(feed("1b28")===""&&feed("4a5c")==="¥"&&feed("7e0a5c")==="‾\n¥","Roman across chunks");
 check(feed("1b24425c")===""&&feed("7e")==="檣","JIS pair");
 check(feed("1b28495c")==="ﾜ"&&feed("0d5c")==="\r\\","Katakana line break");
 check(feed("1b28487e")==="‾"&&d.decode()===""&&feed("7e")==="~","Roman reset")`},
		{"jisInvalid", `
 for(const [hex,want] of [
  ["1b28","�"],["1b2441","�"],["1b2428442422",'�$"'],["1b28585c","�(X\\"],
  ["1b284a1b28425c","�\\"],["1b284a0e0f805c","���¥"],["1b2849206021","��｡"],
  ["1b2442241b28425c","�\\"],["1b2442240a2422","�あ"],["1b2442802422","�あ"],
  ["1b24427e7e2422","�あ"],["1b2442240e2422","��あ"]
 ]){
  const bytes=Uint8Array.fromHex(hex);
  for(let i=0;i<=bytes.length;i++){
   const d=new TextDecoder("iso-2022-jp");
   const got=d.decode(bytes.subarray(0,i),{stream:true})+d.decode(bytes.subarray(i));
   check(got===want,hex+" split "+i+": "+got)
  }
  let error;
  try{new TextDecoder("iso-2022-jp",{fatal:true}).decode(bytes)}catch(e){error=e}
  check(error?.code==="ERR_ENCODING_INVALID_ENCODED_DATA",hex+" fatal")
 }`},
		{"jisFirstError", `
 const d=new TextDecoder("iso-2022-jp",{fatal:true});
 let error;
 try{d.decode(Uint8Array.fromHex("1b284a80"),{stream:true})}catch(e){error=e}
 check(error?.code==="ERR_ENCODING_INVALID_ENCODED_DATA","first chunk error");
 check(d.decode(Uint8Array.of(92,126))==="¥‾","recover in Roman mode");
 check(d.decode(Uint8Array.of(92,126))==="\\~","reset after flush")`},
		{"jisEscapeReplay", `
 for(const fatal of [false,true]){
  const d=new TextDecoder("iso-2022-jp",{fatal});
  const feed=hex=>d.decode(Uint8Array.fromHex(hex),{stream:true});
  check(feed("1b284a1b2428")===""&&feed("")==="","pending escape");
  let error;
  try{feed("58")}catch(e){error=e}
  check(error?.code==="ERR_ENCODING_INVALID_ENCODED_DATA","invalid escape replay");
  check(feed("5c7e")===(fatal?"$(¥‾":"(¥‾"),"buffered bytes after error")
 }`},
		{"splitUTF16", `
 const d=new TextDecoder("utf-16le",{fatal:true});
 const feed=hex=>d.decode(Uint8Array.fromHex(hex),{stream:true});
 check(feed("ff")===""&&feed("fe3d")===""&&feed("d800")===""&&feed("de")==="😀","BOM and surrogate pair");
 check(d.decode(Uint8Array.of(65,0))==="A","last code unit")`},
		{"encodeInto", `
 const enc=new TextEncoder();
 for(const dest of [new Uint8ClampedArray(2),new Int8Array(2),new Uint16Array(2),new DataView(new ArrayBuffer(2)),[],{}]){
  let error;
  try{enc.encodeInto("",dest)}catch(e){error=e}
  check(error instanceof TypeError&&error.code==="ERR_INVALID_ARG_TYPE"&&
   error.message==='The "dest" argument must be an instance of Uint8Array. Received an instance of '+dest.constructor.name,dest.constructor.name)
 }
 for(const dest of [new Uint8Array(5),Buffer.alloc(5)]){
  const {read,written}=enc.encodeInto("😀a",dest.subarray(1));
  check(read===2&&written===4&&dest.join()==="0,240,159,152,128","bounded destination")
 }`},
		{"multipart", `
 const path="dir/../子/\\\\server\\file.txt";
 const body=['--codec','Content-Disposition: form-data; name="f"; filename="'+path+'"',
  'Content-Transfer-Encoding: base64','Content-Type: application/octet-stream','','A P!8Q','-w__',
  '--codec','Content-Disposition: form-data; name="f"; filename=""','','',
  '--codec','Content-Disposition: form-data; name=blank; filename=','','x',
  '--codec',"Content-Disposition: form-data; name=ext; filename=plain; filename*=UTF-8''dir%2Fa%20b",'','x',
  '--codec','Content-Disposition: form-data; name=""','Content-Transfer-Encoding: base64','','b2s',
  '--codec','Content-Disposition: form-data; name="raw"','Content-Transfer-Encoding: BASE64','','YWJj','--codec--'].join("\r\n");
 const form=await new Response(body,{headers:{"Content-Type":"multipart/form-data; boundary=codec"}}).formData();
 const [file,empty]=form.getAll("f");
 check(file instanceof File&&file.name===path&&file.type==="application/octet-stream","filename");
 check((await file.bytes()).toHex()==="00ff10fb0fff","binary transfer");
 check(empty instanceof File&&empty.name===""&&empty.type==="text/plain"&&empty.size===0,"empty file");
 check(form.get("blank").name===""&&form.get("ext").name==="dir/a b","unquoted and extended filenames");
 check(form.get("")==="ok"&&form.get("raw")==="YWJj","text transfer")`},
		{"multipartBoundary", `
 for(const boundary of ["----=_Part_1","a/b","part:22","a b","(hey)"]){
  const body="--"+boundary+'\r\nContent-Disposition: form-data; name="x"\r\n\r\nvalue\r\n--'+boundary+"--\r\n";
  const headers={"content-type":"multipart/form-data; boundary="+boundary};
  check((await new Response(body,{headers}).formData()).get("x")==="value",boundary)
 }`},
		{"invalidMultipart", `
 const headers={"Content-Type":"multipart/form-data; boundary=b"};
 const part=disposition=>"--b\r\nContent-Disposition: "+disposition+"\r\n\r\nvalue";
 const end="\r\n--b--\r\n",valid=part('form-data; name="x"');
 for(const body of ["--b\r\nContent-Type: text/plain\r\n\r\nvalue"+end,part('form-data; filename="a"')+end,
  part('attachment; name="x"')+end,part('form-data; name="x')+end,part('form-data; name=x; filename*=bad')+end,
  valid,valid+"\r\n--b-",valid+"\r\n--b\r\n",valid+"\r\n--b\r\nContent-Disposition: form-data; name=y\r\n"]){
  const error=await new Response(body,{headers}).formData().catch(e=>e);
  check(error instanceof TypeError&&error.message==="Failed to parse body as FormData.",JSON.stringify(body)+": "+error)
 }`},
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
