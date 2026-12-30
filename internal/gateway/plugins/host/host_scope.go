package host

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
)

type jsHostKey struct{}

func newHostScope(_ context.Context, args []any) (any, error) {
	onLog := args[0]
	opts := p.HostOptions{
		OnLogContext: func(ctx context.Context, l p.LogEntry) {
			o := jsonx.NewObject()
			for _, f := range l.Members() {
				if fields, ok := f.Value.(p.Fields); ok {
					o.Set(f.Name, recordObject(p.NewRecord(fields...)))
				} else {
					o.Set(f.Name, f.Value)
				}
			}
			if _, err := CallSync(ctx, onLog, jsonx.Undefined, o); err != nil {
				panic(err)
			}
		},
	}
	if waitUntil, ok := args[1].(*Function); ok {
		opts.WaitUntilContext = func(ctx context.Context, t *p.Task) error {
			wait := asyncCallback(func(context.Context, []any) (any, error) {
				return jsonx.Undefined, t.Err()
			})
			_, err := CallSync(ctx, waitUntil, jsonx.Undefined, wait)
			return err
		}
	}
	if report, ok := args[2].(*Function); ok {
		opts.OnBackgroundError = func(e error, source p.BackgroundErrorSource) error {
			_, err := CallSync(context.Background(), report, jsonx.Undefined, e, string(source))
			return err
		}
	}
	ctx, abort := context.WithCancelCause(context.WithValue(context.Background(), jsHostKey{}, true))
	h := p.NewHost(ctx, opts)
	o := scopeFunctions(&h.Scope, nil)
	streamFunctions(o, &h.Scope, func(s *p.Scope) *jsonx.Object {
		child := scopeFunctions(s, nil)
		child.Set("signal", args[3])
		return child
	})
	o.Set("abort", RegistrationCallback(func(reason any) { abort(asError(reason)) }))
	o.Set("drain", asyncCallback(func(context.Context, []any) (any, error) {
		h.DrainBackground()
		return jsonx.Undefined, nil
	}))
	o.Set("close", callback(func(ctx context.Context, _ []any) (any, error) {
		return jsonx.Undefined, h.CloseContext(ctx)
	}))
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
function hostConsoleLog({level,message,error,stage,fields}){
 const data={stage,...fields};
 if(error===undefined)console[level](message,data);
 else console[level](message,error,data)
}
function createHostScope(options){
 options??={};
 const {waitUntil,onBackgroundError}=options;
 const onLog=options.onLog??hostConsoleLog;
 const signal=options.signal??new AbortController().signal;
 const s=go.hostScope(
  entry=>{
   if(entry.error instanceof PipelineRef){
    const error=entry.error.value;
    entry.error=isSecret(error)?"[REDACTED]":error
   }
   onLog(entry)
  },
  waitUntil&&(wait=>{refreshSignals();waitUntil(wait())}),
  onBackgroundError&&((error,source)=>{onBackgroundError(pipelineUnwrap(error),source)}),
  signal
 );
 const scope=makeScope(s);
 const abort=()=>s.abort(signal.reason);
 if(signal.aborted)abort();else signal.addEventListener("abort",abort,{once:true});
 scope.signal=signal;
 scope.drainBackground=s.drain;
 scope.close=()=>{
  try{s.close()}finally{
   signal.removeEventListener("abort",abort);
   refreshSignals()
  }
 };
 return scope
}
P.createHostScope=createHostScope;
`
