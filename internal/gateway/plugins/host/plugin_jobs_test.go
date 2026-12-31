package host

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
)

func TestPluginJobContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := testRealm(t)
		ctx := t.Context()
		fn, err := r.run(ctx, "evaluate", `(async ctx=>{
   if(ctx.pluginId!=="demo"||typeof ctx.kv.get!=="function"||typeof ctx.files.get!=="function"||Object.keys(ctx).join()!=="pluginId,signal,runtimeLocation,kv,files"||
      !(ctx.signal instanceof AbortSignal)||ctx.signal.aborted)throw Error("bad run context");
   await new Promise(resolve=>setTimeout(resolve,5));
   if(ctx.runtimeLocation!==null)throw Error(ctx.runtimeLocation);
   return {get value(){throw Error("unused")}}
  })`)
		if err != nil {
			t.Fatal(err)
		}
		job := &Function{fn.(*Reference)}
		start := time.Now()
		if err = RunScheduledJob(ctx, job, "demo", nil, plugins.Repository{}, nil); err != nil {
			t.Fatal(err)
		}
		if delta := time.Since(start); delta != 5*time.Millisecond {
			t.Fatalf("elapsed: %v", delta)
		}
		loc := "SJC"
		if err = RunScheduledJob(ctx, job, "demo", &loc, plugins.Repository{}, nil); err == nil || err.Error() != "SJC" {
			t.Fatalf("handler error: %v", err)
		}
	})
}

func TestPluginJobAbort(t *testing.T) {
	db := initRepoFixture(t)
	synctest.Test(t, func(t *testing.T) {
		r := testRealm(t)
		fn, err := r.run(t.Context(), "evaluate", `(async ({signal,kv})=>{
   await new Promise(resolve=>signal.addEventListener("abort",resolve));
   await kv.set("late",signal.reason.message);
   signal.throwIfAborted()
  })`)
		if err != nil {
			t.Fatal(err)
		}
		signal, abort := context.WithCancelCause(t.Context())
		reason := errors.New("timeout")
		time.AfterFunc(time.Second, func() { abort(reason) })
		if err = RunScheduledJob(signal, &Function{fn.(*Reference)}, "demo", nil, plugins.FromRepo(db), nil); err != reason {
			t.Fatalf("abort: %v", err)
		}
	})
	item, err := db.PluginStorage.ForPlugin("demo").KVGet(t.Context(), "late", 0)
	if err != nil || item == nil || item.ValueJSON != `"timeout"` {
		t.Fatalf("after abort: %+v %v", item, err)
	}
}

func TestPluginJobThrownValues(t *testing.T) {
	r := testRealm(t)
	for _, tc := range []struct{ value, want string }{{"undefined", "undefined"}, {"{}", "[object Object]"}, {"''", ""}, {"'s'", "s"}} {
		fn, err := r.run(t.Context(), "evaluate", "(async ()=>{throw "+tc.value+"})")
		if err != nil {
			t.Fatal(err)
		}
		err = RunScheduledJob(context.Background(), &Function{fn.(*Reference)}, "demo", nil, plugins.Repository{}, nil)
		if err == nil || err.Error() != tc.want {
			t.Errorf("throw %s: %v", tc.value, err)
		}
	}
}
