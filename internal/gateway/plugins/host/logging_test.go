package host

import (
	"math/big"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/logcapture"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
)

func TestPluginConsoleLogging(t *testing.T) {
	r := testRealm(t)
	for _, mode := range []string{"production", "capture"} {
		t.Run(mode, func(t *testing.T) {
			var logs [][]any
			if mode == "capture" {
				defer logcapture.Start(func(_ string, args []any) { logs = append(logs, args) })()
			}
			for _, expr := range []string{
				"console.log(1n)", "console.info({b:[-9007199254740993n]})",
				"console.warn(cycle)", "console.error(bad)", "console.debug(Symbol.for('key'))",
				"console.trace('trace')", "console.dir(cycle)", "console.table([cycle])",
				"console.assert(false,1n)", "console.group('items')", "console.groupEnd()",
				"console.time('t')", "console.timeEnd('t')", "console.assert(true)",
				"console.log(new Map([['z',2n],['a',1]]),{missing:undefined})",
			} {
				got, err := r.run(t.Context(), "inspect", nil, `() => {
 const cycle={};cycle.self=cycle;
 let called=false;
 const bad={toJSON(){called=true;throw Error("unexpected toJSON")}};
 return (`+expr+`)===undefined&&!called
}`)
				if err != nil || got != true {
					t.Errorf("%s returned undefined = %v, err = %v", expr, got, err)
				}
			}
			if mode == "capture" && !t.Failed() {
				if len(logs) != 12 {
					t.Fatalf("got %d logs", len(logs))
				}
				nested := asArray(asObject(logs[1][0]).Field("b")).At(0)
				if logs[0][0].(*big.Int).Int64() != 1 || nested.(*big.Int).Int64() != -9007199254740993 ||
					asObject(logs[2][0]).Field("self") != "[Circular]" {
					t.Fatalf("unexpected capture %v", logs[:3])
				}
				last := logs[len(logs)-1]
				entries := last[0].(ConsoleMap)
				if entries[0][0] != "z" || entries[0][1].(*big.Int).Int64() != 2 || entries[1][0] != "a" || asObject(last[1]).Has("missing") {
					t.Fatalf("unexpected Map or object %v", last)
				}
			}
		})
	}
}

const loggingGraph = `
 const {createHostScope,compose,compile,defineSpace,defineTerminal,secret}=h("@floway-dev/pipeline");
 const graph=compile(compose({name:"p",spaces:[defineSpace()],request:{},response:{},stages:[
  defineTerminal({name:"stage",response:{},execute(_,s){write(s.log);return {}}})
 ]}));
`

func TestPluginStageLogging(t *testing.T) {
	r := testRealm(t)
	for _, tc := range []struct{ name, body string }{
		{"bigint", `
 function write(log){log.info("m",{b:1n,nested:[-9007199254740993n]})}
 function check(){return logs.length===1&&logs[0].fields.b===1n&&logs[0].fields.nested[0]===-9007199254740993n}`},
		{"optional", `
 function write(log){log.debug("m");log.warn("m",{});log.error("m",null)}
 function check(){return !("fields" in logs[0])&&Object.keys(logs[1].fields).length===0&&
  !("fields" in logs[2])&&logs[2].error===null}`},
		{"error", `
 const error={b:1n},cause=Error("bad",{cause:1n});
 function write(log){log.error("m",error,{cause});log.error("m",secret("test"))}
 function check(){return logs[0].error===error&&logs[0].fields.cause===cause&&logs[1].error==="[REDACTED]"}`},
		{"sink", `
 const failure=Error("sink");
 let caught;
 function write(log){try{log.info("m",{b:1n})}catch(e){caught=e}}
 function check(){return caught===failure}
 function onLog(){throw failure}`},
		{"cycles", `
 const shared={key:secret("test")},a=[shared],fields={a,b:shared};
 a.push(a);fields.self=fields;
 function write(log){log.info("m",fields)}
 function check(){
  const f=logs[0].fields;
  return f.self.self==="[Circular]"&&f.a[1]==="[Circular]"&&f.a[0].key==="[REDACTED]"&&
   f.b.key==="[REDACTED]"&&fields.self===fields&&a[1]===a
 }`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			fn, err := r.run(ctx, "evaluate", `(async h=>{`+loggingGraph+tc.body+`
 const logs=[],host=createHostScope({onLog:typeof onLog==="function"?onLog:e=>logs.push(e),waitUntil(){}});
 const call=host.run(graph,{},{});
 try{await call;return check()}finally{host.cancel(call);host.close()}
})`)
			if err != nil {
				t.Fatal(err)
			}
			got, err := Call(ctx, &Function{fn.(*Reference)}, nil, ServerImport)
			if err != nil || got != true {
				t.Fatalf("stage log check = %v, err = %v", got, err)
			}
		})
	}
}

func TestPluginNativeStageLogging(t *testing.T) {
	ctx := t.Context()
	fn, err := testRealm(t).run(ctx, "evaluate", `(h=>{`+loggingGraph+`
 function write(log){
  const abort=Object.assign(new DOMException("bad","AbortError"),{cause:"trace"});
  log.info("m",{b:1n,error:Error("bad",{cause:2n}),abort})
 }
 return graph
})`)
	if err != nil {
		t.Fatal(err)
	}
	graph, err := Call(ctx, &Function{fn.(*Reference)}, nil, ServerImport)
	if err != nil {
		t.Fatal(err)
	}
	var logs []p.LogEntry
	host := p.NewHost(ctx, p.HostOptions{OnLog: func(e p.LogEntry) { logs = append(logs, e) }})
	defer host.Close()
	call := host.Run(graph.(*p.Compiled), p.Record{}, nil)
	defer host.Cancel(call)
	if _, err = call.Wait(); err != nil {
		t.Fatal(err)
	}
	if len(logs) != 1 {
		t.Fatalf("got %d logs", len(logs))
	}
	b, _ := logs[0].Fields.Get("b")
	if n, ok := b.(*big.Int); !ok || n.Int64() != 1 {
		t.Errorf("logged b = %T %v", b, b)
	}
	abort, _ := logs[0].Fields.Get("abort")
	if e := abort.(*Exception); e.Name != "AbortError" || e.Message != "bad" {
		t.Fatalf("logged DOMException = %v", e)
	}
	e, _ := logs[0].Fields.Get("error")
	if cause := e.(*Exception).Cause.(*p.Thrown).Value; cause.(*big.Int).Int64() != 2 {
		t.Errorf("logged cause = %v", cause)
	}
}
