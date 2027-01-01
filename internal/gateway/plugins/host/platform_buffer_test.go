package host

import "testing"

func TestNodeBuffer(t *testing.T) {
	r := testRealm(t)
	for _, tc := range []struct{ name, script, want string }{
		{"JSON round trip", `()=>{
 const source=Buffer.from([1,0,255,2]).slice(1,-1),json=source.toJSON();
 const restored=Buffer.from(json),parsed=Buffer.from(JSON.parse(JSON.stringify(source)));
 json.data[0]=3;source[1]=4;
 return [Buffer.isBuffer(restored),restored.toString("hex"),parsed.toString("hex"),Buffer.from(Buffer.alloc(0).toJSON()).length].join()
}`, "true,00ff,00ff,0"},
		{"concat length", `()=>{
 const parts=[Buffer.from("ab"),new Uint8Array([1,2,3,4]).subarray(1,3)];
 const joined=Buffer.concat(parts),short=Buffer.concat(parts,3),long=Buffer.concat(parts,6);
 parts[0][0]=0;parts[1][0]=0;
 return [Buffer.isBuffer(joined),joined.toString("hex"),short.toString("hex"),long.toString("hex"),
  Buffer.concat(parts,0).length,Buffer.concat([],3).length,Buffer.concat([Buffer.alloc(0)],2).toString("hex")].join()
}`, "true,61620203,616202,616202030000,0,0,0000"},
		{"concat invalid length", `()=>[-1,1.5,"2"].map(n=>{
 try{Buffer.concat([Buffer.alloc(1)],n)}catch(e){return e.code}
}).join()`, "ERR_OUT_OF_RANGE,ERR_OUT_OF_RANGE,ERR_INVALID_ARG_TYPE"},
		{"concat validates truncated parts", `()=>{
 try{Buffer.concat([Buffer.from("ab"),1],1)}catch(e){return e.message}
}`, `The "list[1]" argument must be an instance of Buffer or Uint8Array. Received type number (1)`},
		{"shared slice", `()=>{
 const b=Buffer.from("abcdef"),view=b.slice(1,-1).slice(-3);
 view[0]=88;b[4]=89;
 return [Buffer.isBuffer(view),view.buffer===b.buffer,view.byteOffset-b.byteOffset,b.toString(),view.toString(),
  b.slice(4,1).length,b.slice(-99,2.8).toString()].join()
}`, "true,true,2,abXdYf,XdY,0,ab"},
		{"fill range", `()=>{
 const b=Buffer.from("........"),view=b.slice(1,-1),same=view.fill("é",1,4)===view;
 view.fill("",4,5);view.fill("x",7);view.fill("zz",2,2,"hex");
 return [same,b.toString("hex")].join()
}`, "true,2e2ec3a9c3002e2e"},
		{"fill overloads", `()=>[["ab01","hex"],["YWI",1,"base64url"],["Ā",1,4,"ucs-2"],["é","binary"],
 ["ab",undefined,2],["abxx",0,4,"hex"]].map(args=>Buffer.alloc(5,46).fill(...args).toString("hex")).join()`,
			"ab01ab01ab,2e61626162,2e0001002e,e9e9e9e9e9,6162616261,abababab2e"},
		{"fill errors", `()=>[["?","hex"],["a",-1],["x",0,5],["x",1.5],["x",null],["x",1,3,4],["",1,1,"bad"]].map(args=>{
 try{Buffer.alloc(4).fill(...args)}catch(e){return e.code}
}).join()`, "ERR_INVALID_ARG_VALUE,ERR_OUT_OF_RANGE,ERR_OUT_OF_RANGE,ERR_OUT_OF_RANGE,ERR_INVALID_ARG_TYPE,ERR_INVALID_ARG_TYPE,ERR_UNKNOWN_ENCODING"},
		{"includes offset", `()=>{
 const b=Buffer.from("aéaé");
 return [b.includes("é"),b.includes("é",-2),b.includes("é",-1),b.includes("aé",3.7),b.includes("aé",4),
  b.includes("",99),b.includes("a",Infinity),b.includes(0x161),b.includes(new Uint8Array([195,169]))].join()
}`, "true,true,false,true,false,true,false,true,true"},
		{"includes encoding", `()=>{
 const b=Buffer.from([0,233,97,98]),wide=Buffer.from([97,0,98,0,99]);
 return [b.includes("é"),b.includes("é","latin1"),b.includes("6162",2,"hex"),b.includes("YWI=",3,"base64"),
  wide.includes("b",-2,"UTF-16LE"),wide.includes("b",3,"ucs2"),Buffer.from([0,97,0]).includes("a","ucs2"),
  wide.includes(Buffer.from([97]),0,"ucs2")].join()
}`, "false,true,true,false,true,false,false,false"},
		{"UCS-2 byte needles", `() => {
 const b=Buffer.from([97,0,98,0,99]),a=Buffer.from([97,0]),ab=Uint8Array.of(98,0,255);
 return [b.indexOf(a,1,"ucs2"),b.indexOf("a",1,"ucs2"),b.indexOf(a,-4,"ucs-2"),
  b.indexOf(a,-3,"ucs2"),b.includes(ab,1,"utf16le"),b.indexOf(ab,2,"UTF-16LE"),
  b.indexOf(ab,"ucs2"),b.indexOf(a.subarray(0,0),-1,"ucs2"),b.indexOf("",-1,"ucs2"),
  b.includes(Buffer.from([98,0]),3,"ucs2"),b.indexOf(Buffer.from([97,0,98,0,99]),"ucs2")].join()
}`, "0,-1,0,-1,true,-1,2,4,3,false,-1"},
		{"includes errors", `()=>[["x","bad"],["",""],[null]].map(args=>{
 try{Buffer.alloc(0).includes(...args)}catch(e){return e.code}
}).join()`, "ERR_UNKNOWN_ENCODING,ERR_UNKNOWN_ENCODING,ERR_INVALID_ARG_TYPE"},
		{"write short encodings", `()=>[["a😀",1,4],["😀",0,4],["é",4,5],["😀",1,3,"ucs2"],["abcdZZ","hex"],
 ["YWJj",3,"base64url"],["é",0,1,"binary"],["61",undefined,1,"hex"],["x",5]].map(args=>{
 const b=Buffer.alloc(5,46);return b.write(...args)+":"+b.toString("hex")
}).join()`,
			"1:2e612e2e2e,4:f09f98802e,0:2e2e2e2e2e,2:2e3dd82e2e,2:abcd2e2e2e,2:2e2e2e6162,1:e92e2e2e2e,2:36312e2e2e,0:2e2e2e2e2e"},
		{"copy byte offsets", `()=>{
 const b=Buffer.from("abcdef"),t=new Uint8Array(9);
 const a=b.copy(new Uint16Array(t.buffer,2,2),1),d=b.copy(new DataView(t.buffer,6,2),0,4);
 return [a,d,t.toHex()].join()
}`, "3,2,000000616263656600"},
		{"base64 bounded write", `()=>{
 const b=Buffer.alloc(3);
 return [b.write(" Y W J j"+"YQ==".repeat(1000),"base64"),b.toString(),b.write("- _ 8=AAA",0,2,"base64url"),b.toString("hex")].join()
}`, "3,abc,2,fbff63"},
		{"copy shared views", `()=>{
 const b=Buffer.from("abcdef"),a=b.copy(b,2,0,5),right=b.toString();
 const c=b.slice(2).copy(b.slice(0,3)),left=b.toString(),t=new Uint8Array(4);
 return [a,right,c,left,b.copy(t,1.5,"1",99),t.join(""),b.copy(t,4),b.copy(t,0,3,1)].join()
}`,
			"4,ababcd,3,abcbcd,3,0989998,0,0"},
		{"fixed integers", `()=>{
 const b=Buffer.alloc(16,46),v=b.slice(1,-1);
 return [v.writeUint8(255),v.writeInt8(-128,1),v.writeUInt16LE(258,2),v.writeInt16BE(-3,4),
  v.writeUint32BE(0xfedcba98,6),v.writeInt32LE(-2147483648,10),b.toString("hex"),v.readUInt8(),v.readInt8(1),
  v.readUint16LE(2),v.readInt16BE(4),v.readUInt32BE(6),v.readInt32LE(10),v.readUint8===v.readUInt8].join()
}`,
			"1,2,4,6,10,14,2eff800201fffdfedcba98000000802e,255,-128,258,-3,4275878552,-2147483648,true"},
		{"variable integers", `()=>[1,2,3,4,5,6].map(n=>{
 const b=Buffer.alloc(8),limit=2**(8*n-1),end=b.writeIntLE(1-limit,1,n),signed=b.readIntLE(1,n);
 const u=b.readUintBE(1,n);b.writeUintBE(2*limit-2,1,n);
 return [end,signed,u,b.readUIntBE(1,n),b.readIntBE(1,n)].join()
}).join("|")`,
			"2,-127,129,254,-2|3,-32767,384,65534,-2|4,-8388607,65664,16777214,-2|5,-2147483647,16777344,4294967294,-2|6,-549755813887,4294967424,1099511627774,-2|7,-140737488355327,1099511627904,281474976710654,-2"},
		{"big integers", `()=>{
 const b=Buffer.alloc(18).slice(1);
 return [b.writeBigUint64LE(0xfedcba9876543210n,1),b.writeBigInt64BE(-(1n<<63n),9),b.toString("hex"),
  b.readBigUInt64LE(1),b.readBigInt64BE(9),b.readBigUint64BE(9),b.writeBigUInt64LE===b.writeBigUint64LE].join()
}`,
			"9,17,001032547698badcfe8000000000000000,18364758544493064720,-9223372036854775808,9223372036854775808,true"},
		{"floating point", `()=>{
 const b=Buffer.alloc(24);
 return [b.writeFloatLE(-0),b.writeFloatBE(1.25,4),b.writeDoubleLE(-Infinity,8),b.writeDoubleBE(Math.PI,16),
  b.toString("hex"),Object.is(b.readFloatLE(),-0),b.readFloatBE(4),b.readDoubleLE(8),b.readDoubleBE(16)].join()
}`,
			"4,8,16,24,000000803fa00000000000000000f0ff400921fb54442d18,true,1.25,-Infinity,3.141592653589793"},
		{"swap views", `()=>[16,32,64].map(bits=>{
 const b=Buffer.from(".12345678."),v=b.slice(1,-1);
 return [v["swap"+bits]()===v,b.toString()].join()
}).join()`,
			"true,.21436587.,true,.43218765.,true,.87654321."},
		{"write copy and numeric errors", `()=>{
 const b=Buffer.alloc(4);
 return [()=>b.write("a",1,5),()=>b.write("x",1,0,"bad"),()=>b.copy([],0),()=>b.copy(b,0,5),
  ()=>b.readUInt8(4),()=>b.readIntLE(0,0),()=>b.readIntBE(0,5),()=>b.writeUintLE(1,undefined,1),
  ()=>b.writeInt8(-129),()=>b.writeBigUInt64BE(-1n),()=>b.swap64()].map(f=>{
   try{f()}catch(e){return e.code}
  }).join()
}`,
			"ERR_OUT_OF_RANGE,ERR_UNKNOWN_ENCODING,ERR_INVALID_ARG_TYPE,ERR_OUT_OF_RANGE,ERR_OUT_OF_RANGE,ERR_OUT_OF_RANGE,ERR_BUFFER_OUT_OF_BOUNDS,ERR_INVALID_ARG_TYPE,ERR_OUT_OF_RANGE,ERR_OUT_OF_RANGE,ERR_INVALID_BUFFER_SIZE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := r.run(t.Context(), "inspect", nil, tc.script)
			if err != nil || got != tc.want {
				t.Fatalf("got %v, err %v, want %s", got, err, tc.want)
			}
		})
	}
}
