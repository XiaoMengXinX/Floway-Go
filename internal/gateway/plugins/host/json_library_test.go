package host

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestJSONLibrary(t *testing.T) {
	r := testRealm(t)
	module, err := ServerImport("@floway-dev/json-shared")
	if err != nil {
		t.Fatal(err)
	}
	check := func(name, source, want string) {
		t.Run(name, func(t *testing.T) {
			got, err := r.run(t.Context(), "inspect", module, "j=>{"+source+"}")
			if err != nil || got != want {
				t.Fatalf("got %v, err %v, want %s", got, err, want)
			}
		})
	}
	for _, fn := range []string{"encodeJsonBody", "jsonByteChunks"} {
		encode := `const encode=v=>new TextDecoder().decode(j.encodeJsonBody(v));`
		if fn == "jsonByteChunks" {
			encode = `const encode=v=>Array.from(j.jsonByteChunks(v),b=>new TextDecoder().decode(b)).join("");`
		}
		check(fn+"/objects", encode+`
			class Record { a=1 }
			const item={toJSON(key){return {key,toJSON(){throw Error("twice")}}}};
			return encode({date:new Date(0),item,values:[item,new Record(),new Map(),new Set(),
				new Number(2),new String("s"),new Boolean(false),Symbol(),()=>1,,],
				fn(){},symbol:Symbol(),buffer:Buffer.from("a"),error:Object.assign(Error(),{code:42})})
		`, `{"date":"1970-01-01T00:00:00.000Z","item":{"key":"item"},"values":[{"key":"0"},{"a":1},{},{},2,"s",false,null,null,null],"buffer":{"type":"Buffer","data":[97]},"error":{"code":42}}`)
		check(fn+"/errors", encode+`
			const cause=new RangeError("bad"),cycle={};cycle.self=cycle;
			return [{toJSON(){throw cause}},cycle,1n].map(v=>{
				try{return encode(v)}catch(e){return e===cause?"original":String(e)}
			}).join("|")
		`, "original|TypeError: Converting circular structure to JSON|TypeError: Do not know how to serialize a BigInt")
	}
	check("lazy getter", `
		const cause=new RangeError("late"),sizes=[];
		const it=j.jsonByteChunks({s:"a".repeat(40000),get next(){throw cause}});
		try{for(const b of it)sizes.push(b.length)}catch(e){return sizes.join(",")+"|"+(e===cause)}
	`, "6,32768,7232|true")
	check("stop after flush", `
		const it=j.jsonByteChunks({s:"中".repeat(16377),get next(){throw Error("unread")}});
		for(const b of it)return String(b.length)
	`, "49138")
	check("large key", `
		return Array.from(j.jsonByteChunks({["k".repeat(40000)]:1}),b=>b.length).join(",")
	`, "2,32768,7232,4")
	check("suspended traversal", `
		const obj={s:"x".repeat(32767)+"😀\ud800",next:1};
		const it=j.jsonByteChunks(obj);
		const first=it.next().value;
		obj.next=2;obj.extra=3;
		const rest=Array.from(it,b=>new TextDecoder().decode(b));
		return new TextDecoder().decode(first)+"|"+rest[0].length+"|"+rest[0].slice(-2)+"|"+rest.slice(1).join("")
	`, `{"s":"|32769|😀|\ud800","next":2}`)
	check("string slices", `
		const parts=[];
		j.emitJsonStringContentBytes("x".repeat(32767)+"😀\n",b=>parts.push(new TextDecoder().decode(b)));
		return (parts[0]==="x".repeat(32767)+"😀")+"|"+parts[1]
	`, `true|\n`)
	check("safe integer", `
		const read=j.readSafeJsonInteger;
		return ["9007199254740991.4","1.0000000000000001","1e-400","1.20e1","-0"]
			.map(s=>String(read(JSON.rawJSON(s)))).concat(Object.is(read(-0),0)).join(",")
	`, "undefined,undefined,undefined,12,0,true")
	check("decoding", `
		const decode=(fn,s)=>{
			try{return String(fn(s))}catch(e){
				if(!(e instanceof (fn===atob?DOMException:SyntaxError)))throw e;
				return String(e)
			}
		};
		return [decode(j.decodeHex,"0G"),decode(j.decodeHex,"abc"),decode(j.decodeForgivingBase64,"!"),
			decode(j.decodeForgivingBase64url,"x"),decode(j.decodeCanonicalBase64,"!"),
			decode(j.decodeCanonicalBase64url,"x"),decode(atob,"!")].join("|")
	`, "SyntaxError: Input string must contain hex characters in even length|SyntaxError: Input string must contain hex characters in even length|"+
		"SyntaxError: Found a character that cannot be part of a valid base64 string.|SyntaxError: The base64 input terminates with a single character, excluding padding (=).|null|null|InvalidCharacterError: Invalid character")
}

func TestJSONRecordHooks(t *testing.T) {
	raw, err := testRealm(t).run(t.Context(), "inspect", nil, `() => {
		const serialize=()=>({date:new Date(0),map:new Map(),value:{toJSON:key=>key}});
		return {kind:"test",runtime:{pipelines:{}},serializeFull:serialize,serializeRedacted:serialize}
	}`)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := Registration(asObject(raw))
	if err != nil {
		t.Fatal(err)
	}
	full, err := reg.SerializeFull(object(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	redacted, err := reg.SerializeRedacted(object(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"date":"1970-01-01T00:00:00.000Z","map":{},"value":"value"}`
	got, err := jsonx.Encode(jsonx.NewArray(full, redacted))
	if err != nil || string(got) != "["+want+","+want+"]" {
		t.Fatalf("records = %s, err = %v", got, err)
	}
}
