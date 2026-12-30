package host

import "testing"

func TestJSONSharedValues(t *testing.T) {
	r := testRealm(t)
	module, err := ServerImport("@floway-dev/json-shared")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, source, want string }{
		{"clone bigint", `return String(j.cloneJsonValue({a:[1n]}).a[0]===1n)`, "true"},
		{"clone leaves", `
			const raw=j.parseJSONWithRawNumbers("1.0"),lazy=j.createLazyText([{kind:"blob",blob:{fileKey:"k"}}]);
			const child=[raw,,undefined,lazy],copy=j.cloneJsonValue({a:child,b:child});
			return String(copy.a!==child&&copy.a!==copy.b&&copy.a[0]===raw&&copy.a[3]===lazy&&
				!(1 in copy.a)&&2 in copy.a&&copy.a[2]===undefined)
		`, "true"},
		{"clone properties", `
			const src={["__proto__"]:{n:3},value:undefined};
			const copy=j.cloneJsonValue(src);
			return String(Object.keys(copy).join()==="value"&&copy.n===3&&Object.getPrototypeOf(copy)!==src.__proto__)
		`, "true"},
		{"clone cycle", `
			const x={};x.a=[x];
			try{j.cloneJsonValue(x)}catch(e){return String(e)}
		`, "RangeError: Maximum call stack size exceeded"},
		{"safe integer errors", `
			const cycle={};cycle.self=cycle;
			return [1n,new Date(0),()=>5,cycle,JSON.rawJSON("1e-400")].map(x=>{
				try{j.requireSafeJsonInteger(x,"n")}catch(e){return String(e)}
			}).join("|")
		`, "RangeError: n must be a safe integer: 1|RangeError: n must be a safe integer: [object Date]|" +
			"RangeError: n must be a safe integer: ()=>5|RangeError: n must be a safe integer: [object Object]|RangeError: n must be a safe integer: 1e-400"},
		{"finite bigint", `try{j.requireFiniteJsonNumber(5n,"x")}catch(e){return String(e)}`, "RangeError: x must be a finite number: 5"},
		{"nonnegative bigint", `try{j.requireNonNegativeSafeJsonInteger(5n,"x")}catch(e){return String(e)}`, "RangeError: x must be a non-negative safe integer: 5"},
		{"valid numbers", `
			return String(Object.is(j.requireFiniteJsonNumber(-0,"x"),-0)&&Object.is(j.requireSafeJsonInteger(-0,"x"),0)&&
				j.requireNonNegativeSafeJsonInteger(JSON.rawJSON("1.20e1"),"x")===12)
		`, "true"},
		{"parse", `
			const parse=j.parseJSONWithRawNumbers;
			return String(parse(12)===12&&parse({toString:()=>"1.0"}).rawJSON==="1.0")
		`, "true"},
		{"lazy number", "return j.lazy`x${5}`", "x5"},
		{"lazy mixed", `
			const text=j.createLazyText([{kind:"blob",blob:{fileKey:"k"}}]);
			const {chunks}=j.lazy(["x","","","y"],0,text,5);
			return [chunks[0].text,chunks[1].blob.fileKey,chunks[2].text].join("|")
		`, "x0|k|5y"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := r.run(t.Context(), "inspect", module, "j=>{"+tc.source+"}")
			if err != nil || got != tc.want {
				t.Fatalf("got %v, err %v, want %s", got, err, tc.want)
			}
		})
	}
}
