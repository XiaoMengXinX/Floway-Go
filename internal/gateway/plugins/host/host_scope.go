package host

import (
	"context"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
)

func newHostScope(_ context.Context, _ []any) (any, error) {
	ctx, abort := context.WithCancelCause(context.Background())
	var mu sync.Mutex
	events := jsonx.NewArray()
	appendEvent := func(name string, v ...any) {
		mu.Lock()
		defer mu.Unlock()
		events.Append(jsonx.NewArray(name, jsonx.NewArray(v...)))
	}
	h := p.NewHost(ctx, p.HostOptions{
		OnLog: func(l p.LogEntry) {
			o := jsonx.NewObject()
			for _, f := range l.Members() {
				if fields, ok := f.Value.(p.Fields); ok {
					o.Set(f.Name, recordObject(p.NewRecord(fields...)))
				} else {
					o.Set(f.Name, f.Value)
				}
			}
			appendEvent("onLog", o)
		},
		WaitUntil: func(t *p.Task) error {
			appendEvent("waitUntil", asyncCallback(func(context.Context, []any) (any, error) { <-t.Done(); return jsonx.Undefined, t.Err() }))
			return nil
		},
		OnBackgroundError: func(e error, source p.BackgroundErrorSource) error {
			appendEvent("onBackgroundError", e, string(source))
			return nil
		},
	})
	o := scopeFunctions(&h.Scope, nil)
	streamFunctions(o, &h.Scope, func(s *p.Scope) *jsonx.Object { return scopeFunctions(s, nil) })
	o.Set("abort", callback(func(_ context.Context, a []any) (any, error) { abort(asError(a[0])); return jsonx.Undefined, nil }))
	o.Set("drain", asyncCallback(func(context.Context, []any) (any, error) {
		h.DrainBackground()
		mu.Lock()
		defer mu.Unlock()
		out := events
		events = jsonx.NewArray()
		return out, nil
	}))
	o.Set("close", asyncCallback(func(context.Context, []any) (any, error) { defer abort(nil); return jsonx.Undefined, h.Close() }))
	return o, nil
}

func observeAbort(ctx context.Context) callback {
	return func(_ context.Context, a []any) (any, error) {
		context.AfterFunc(ctx, func() {
			cause := context.Cause(ctx)
			var reason any = cause
			if cause == p.ErrAborted {
				reason = jsonx.Undefined
			}
			_, _ = Call(context.Background(), a[0], jsonx.Undefined, reason)
		})
		return jsonx.Undefined, nil
	}
}

const hostScopeSource = `
function createHostScope(options){
 options??={};
 const s=go.hostScope();const scope=makeScope(s);
 const signal=options.signal??new AbortController().signal;
 s.abort.retain=true;const abort=()=>s.abort(signal.reason);
 if(signal.aborted)abort();else signal.addEventListener("abort",abort,{once:true});
 scope.signal=signal;
 scope.drainBackground=async()=>{
  const events=await s.drain();
  for(const [name,args] of events){if(name==="waitUntil")options.waitUntil?.(args[0]());else options[name]?.(...args)}
 };
 scope.close=async()=>{signal.removeEventListener("abort",abort);await s.close()};
 return scope
}
P.createHostScope=createHostScope;
`
