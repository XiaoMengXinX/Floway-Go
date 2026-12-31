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
		{"includes errors", `()=>[["x","bad"],["",""],[null]].map(args=>{
 try{Buffer.alloc(0).includes(...args)}catch(e){return e.code}
}).join()`, "ERR_UNKNOWN_ENCODING,ERR_UNKNOWN_ENCODING,ERR_INVALID_ARG_TYPE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := r.run(t.Context(), "inspect", nil, tc.script)
			if err != nil || got != tc.want {
				t.Fatalf("got %v, err %v, want %s", got, err, tc.want)
			}
		})
	}
}
