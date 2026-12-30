package host

import (
	"testing"

	models "github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestScheduledUsageRefreshExport(t *testing.T) {
	fn, err := testRealm(t).run(t.Context(), "evaluate", `(async (resolve,record,lastObservedAt,now)=>{
 const {runScheduledUsageRefresh}=resolve("@floway-dev/upstream");
 const calls=[];
 const opts={repo:"repo",async fetcher(r){
  if(r!==record)throw Error("unexpected record");
  calls.push("fetcher");
  return "f"
 }};
 Date.now=()=>now;
 await runScheduledUsageRefresh(record,opts,lastObservedAt,async(f,repo)=>{calls.push(["refresh",f,repo])});
 return calls
})`)
	if err != nil {
		t.Fatal(err)
	}
	testvec.RunFile(t, "../../../upstreams/core/testdata/vectors/runScheduledUsageRefresh.json", testvec.Options{}, func(c *testvec.Case) {
		got, err := Call(c.Context(), &Function{fn.(*Reference)}, nil, ServerImport, c.Arg(0), c.Arg(1), c.Arg(2))
		c.Check(got, err)
	})
}

func TestRuntimeRepoMetricValidation(t *testing.T) {
	store := initRepoFixture(t)
	ctx := t.Context()
	fn, err := testRealm(t).run(ctx, "evaluate", `(async repo=>{
 for(const args of [[NaN,1],["7",1],[2],[2,null],[2,0.1]]){
  let error;
  try {await repo.recordUpstreamMetric("u","usage",{},...args)} catch(e){error=e}
  if(!(error instanceof TypeError)||error.message!=="Invalid upstream metric observation") throw Error(String(error))
 }
 await repo.recordUpstreamMetric("u","usage",{},0,0);
})`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Call(ctx, &Function{fn.(*Reference)}, nil, runtimeRepo(models.NewRefresher(store).Runtime)); err != nil {
		t.Fatal(err)
	}
	samples, err := store.UpstreamMetrics.ListAll(ctx)
	if err != nil || len(samples) != 1 || samples[0].Value != 0 || samples[0].Timestamp != 0 {
		t.Fatalf("stored %#v, %v", samples, err)
	}
}

func TestWebSocketOptionalCallbacks(t *testing.T) {
	for _, o := range []*jsonx.Object{object(), object("resolveMaxMessageBytes", jsonx.Undefined, "createControlEventHandler", jsonx.Undefined)} {
		opts := webSocketOptions(o)
		if opts.MaxMessageBytes != nil || opts.NewControlEventHandler != nil {
			t.Fatal("installed an absent callback")
		}
	}
}
