package host

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestPluginSQLListCancellation(t *testing.T) {
	r := testRealm(t)
	factory, err := r.run(t.Context(), "evaluate", `((h,started)=>{
  const {SqlRepo}=h("@floway-dev/gateway-repo");
  let first=true;
  const db=new SqlRepo({prepare(){return {all(){
   if(!first)return {results:[]};
   first=false;
   return new Promise(()=>started(null))
  }}}});
  return meta=>meta?db.upstreams.listMeta():db.upstreams.listIds()
 })`)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	f, err := Call(t.Context(), &Function{factory.(*Reference)}, nil, ServerImport, func(any) { close(started) })
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, e := Call(ctx, f, nil, true); done <- e }()
	select {
	case <-started:
	case e := <-done:
		t.Fatalf("query did not start: %v", e)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	second, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	if _, err := Call(second, f, nil, false); err != nil {
		t.Fatal(err)
	}
}
