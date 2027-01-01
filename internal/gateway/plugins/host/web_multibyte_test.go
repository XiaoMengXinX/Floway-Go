package host

import "testing"

func TestTextDecoderMultibyte(t *testing.T) {
	r := testRealm(t)
	_, err := r.run(t.Context(), "evaluate", `(()=>{
 const bytes=hex=>Uint8Array.fromHex(hex);
 const eq=(got,want,msg)=>{if(got!==want)throw new Error(msg+": "+JSON.stringify(got)+" != "+JSON.stringify(want))};
 function invalid(d,hex){
  let error;
  try{d.decode(bytes(hex))}catch(e){error=e}
  eq(error?.code,"ERR_ENCODING_INVALID_ENCODED_DATA",d.encoding+" "+hex);
  eq(error.message,"The encoded data was not valid for encoding "+d.encoding,hex)
 }
 function complete(label,hex,want){
  const d=new TextDecoder(label,{fatal:true});
  eq(d.decode(bytes(hex)),want,label+" "+hex);
  for(let i=0;i<hex.length;i+=2){
   const part=d.decode(bytes(hex.slice(i,i+2)),{stream:true});
   eq(part,i+2===hex.length?want:"",label+" "+hex+" byte "+i/2)
  }
  eq(d.decode(),"","flush")
 }
 function truncated(label,hex){
  for(const fatal of [false,true]){
   const d=new TextDecoder(label,{fatal});
   eq(d.decode(bytes(hex),{stream:true}),"",label+" pending "+hex);
   if(fatal){invalid(d,"");invalid(d,hex)}
   else{eq(d.decode(),"�","flush "+hex);eq(d.decode(bytes(hex)),"�",hex)}
  }
 }
 for(const label of ["gbk","gb2312","gb18030"]){
  const d=new TextDecoder(label);
  eq(d.encoding,label==="gb2312"?"gbk":label,label);
  for(const [hex,want] of [["80","€"],["81308130","\u0080"],["90308130","𐀀"],["8431a437","�"],["8135f437","\ue7c7"]])complete(label,hex,want);
  for(const [hex,want] of [
   ["aaa1","\ue000"],["f8a1","\ue234"],["fefe","\ue4c5"],["a140","\ue4c6"],["a180","\ue505"],
   ["a3a0","\u3000"],["a2ab","\ue766"],["a6da","\ufe12"],["a8bc","ḿ"],["fea0","龻"]
  ])complete(label,hex,want);
  eq(d.decode(bytes("8431953341")),"\ufeffA",label+" leading U+FEFF");
  for(const hex of ["81","8130","813081"])truncated(label,hex);
  eq(d.decode(bytes("813041"),{stream:true}),"�0A","bad third byte");
  eq(d.decode(bytes("81308141fe39fe3941")),"�0丄�A","bad fourth byte and reserved pointer");
  invalid(new TextDecoder(label,{fatal:true}),"fe39fe39")
 }
 for(const [hex,want] of [["80","\u0080"],["ff","\uf8f8"],["8862","\uf325"],["8e40","\ue311"],["c6a1","\uf6b1"],["fefe","\ue310"],["a440","一"]])complete("big5",hex,want);
 invalid(new TextDecoder("big5",{fatal:true}),"a3c0");
 truncated("utf-16le","00d841");
 truncated("utf-16be","d800dc");
 complete("utf-16le","3dd800de","😀");
 eq(new TextDecoder("utf-16le").decode(bytes("00dc"),{stream:true}),"�","isolated low surrogate")
})()`)
	if err != nil {
		t.Fatal(err)
	}
}
