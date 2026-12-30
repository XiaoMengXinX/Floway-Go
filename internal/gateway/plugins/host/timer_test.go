package host

import (
	"context"
	"testing"
	"testing/synctest"
	"time"
)

func TestClearTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := testRealm(t)
		calls, err := r.run(t.Context(), "evaluate", `(()=>{
 const calls=[],record=x=>calls.push(x);
 const a=setTimeout(record,1,"object"),b=setTimeout(record,2,"number");
 clearTimeout(a);clearTimeout(a);
 setTimeout(()=>clearTimeout(+b),1);
 const c=setTimeout(record,2,"string"),d=setTimeout(record,3,"kept");
 clearTimeout(String(+c));clearTimeout("0"+(+d));
 let ticks=0;
 const interval=setInterval(()=>{record(++ticks);if(ticks===2)clearInterval(interval)},4);
 return calls
})()`)
		if err != nil {
			t.Fatal(err)
		}
		synctest.Sleep(12 * time.Millisecond)
		got, err := r.run(t.Context(), "inspect", calls, `calls=>calls.join()`)
		if err != nil || got != "kept,1,2" {
			t.Fatalf("timer calls = %v, err = %v", got, err)
		}
	})
}

func TestTimerAfterRequestCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := testRealm(t)
		ctx, cancel := context.WithCancel(t.Context())
		calls, err := r.run(ctx, "evaluate", `(()=>{
 const calls=[];
 (async()=>{await new Promise(resolve=>setTimeout(resolve,10));calls.push("await")})();
 setTimeout(()=>calls.push("timeout"),30);
 return calls
})()`)
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		synctest.Sleep(30 * time.Millisecond)
		got, err := r.run(t.Context(), "inspect", calls, `calls=>calls.join()`)
		if err != nil || got != "await,timeout" {
			t.Fatalf("timer calls = %v, err = %v", got, err)
		}
	})
}

func TestClearTimeoutReleasesWaiter(t *testing.T) {
	// A waiter left behind at bubble exit cannot reach its deadline.
	synctest.Test(t, func(t *testing.T) {
		r := testRealm(t)
		_, err := r.run(context.Background(), "evaluate", `clearTimeout(setTimeout(()=>{},600000))`)
		if err != nil {
			t.Fatal(err)
		}
	})
}
