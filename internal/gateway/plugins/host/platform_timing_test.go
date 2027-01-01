package host

import (
	"runtime"
	"testing"
)

func TestWebUserTiming(t *testing.T) {
	for _, tc := range []struct{ name, script string }{
		{"timeline", `
 const detail={n:1},first=p.mark("start",{startTime:8,detail});
 detail.n++;
 const last=p.mark("start",{startTime:2});
 const measure=p.measure("request",{start:"start",end:7,detail});
 detail.n++;
 check(first instanceof PerformanceMark&&first instanceof PerformanceEntry&&first.detail.n===1,"mark");
 check(measure instanceof PerformanceMeasure&&measure.detail.n===2&&measure.duration===5,"measure");
 check(JSON.stringify(measure)==='{"name":"request","entryType":"measure","startTime":2,"duration":5,"detail":{"n":2}}',"serialization");
 const entries=p.getEntries();check(entries.length===3&&entries[0]===last&&entries[1]===measure&&entries[2]===first,"ordered entries");
 entries.pop();check(p.getEntriesByName("start","mark").length===2,"snapshot");
 p.clearMarks("start");check(p.getEntries().length===1&&p.getEntriesByType("measure")[0]===measure,"clear marks");
 p.clearMeasures();check(!p.getEntries().length,"clear measures")`},
		{"order", `
 p.mark("a",{startTime:5});p.measure("m",{start:5,end:7});p.mark("b",{startTime:5});
 check(p.getEntries().map(e=>e.name).join()==="a,b,m","equal start times");
 let error;
 try{p.clearMarks("nodeStart")}catch(e){error=e}
 check(error?.code==="ERR_INVALID_ARG_VALUE","reserved mark");
 try{p.mark("failed",{startTime:1,detail:()=>{}})}catch(e){check(e.name==="DataCloneError","detail")}
 check(!p.getEntriesByName("failed").length&&p.measure("test","failed",3).duration===2,"mark before detail");
 p.clearMarks();p.clearMeasures()`},
		{"bounds", `
 const hooks=process.getBuiltinModule("node:perf_hooks");
 check(hooks.performance===p&&hooks.PerformanceMark===PerformanceMark,"perf_hooks");
 const before=p.now(),entry=p.mark("x");check(entry.startTime>=before&&entry.startTime<=p.now(),"clock");
 new PerformanceMark("x",{startTime:4});
 check(p.getEntriesByName("x").length===1&&p.measure("end","x",9).duration===5,"named mark");
 check(p.measure("fixed",{start:1,duration:5}).duration===5&&p.measure("reverse",{end:7,duration:5}).startTime===2,"duration");
 p.clearMarks();p.clearMeasures("fixed");check(p.getEntriesByType("measure").length===2,"clear by name");
 for(const [fn,code] of [[()=>p.mark("bad",{startTime:-1}),"ERR_PERFORMANCE_INVALID_TIMESTAMP"],
  [()=>p.measure("bad",{start:1,end:2,duration:3}),"ERR_PERFORMANCE_MEASURE_INVALID_OPTIONS"],
  [()=>p.measure("missing","x"),"SyntaxError"],[()=>p.mark("bad",{detail:()=>{}}),"DataCloneError"]]){
  let error;try{fn()}catch(e){error=e}
  check(error?.code===code||error?.name===code,code)
 }`},
		{"navigator", `
 check(Number.isInteger(navigator.hardwareConcurrency)&&navigator.hardwareConcurrency>0,"concurrency");
 check(navigator.languages===navigator.languages&&Object.isFrozen(navigator.languages)&&navigator.languages[0]===navigator.language&&navigator.language.length>0,"language");
 check(typeof navigator.platform==="string"&&navigator.platform.length>0,"platform")`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := testRealm(t).run(t.Context(), "inspect", nil, `()=>{const p=performance,check=(v,label)=>{if(!v)throw Error(label)};`+tc.script+`}`)
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestWebNavigatorPlatform(t *testing.T) {
	want := map[string]string{"linux/arm64": "Linux arm64", "linux/amd64": "Linux x86_64", "darwin/arm64": "MacIntel", "darwin/amd64": "MacIntel", "windows/amd64": "Win32"}[runtime.GOOS+"/"+runtime.GOARCH]
	if want == "" {
		return
	}
	got, err := testRealm(t).run(t.Context(), "inspect", nil, `()=>navigator.platform`)
	if err != nil || got != want {
		t.Fatalf("navigator.platform = %v, %v, want %q", got, err, want)
	}
}
