package hosts

import (
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/host"
	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
)

func TestHTTPStageOffloadServices(t *testing.T) {
	ctx := t.Context()
	db, err := sqldb.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = migrations.Apply(ctx, db, migrations.Files); err != nil {
		t.Fatal(err)
	}
	files := &inboundPackFiles{data: map[string][]byte{}}
	storage := repo.New(db, repo.Options{FileStore: files})
	if err = storage.SiteSettings.Save(ctx, repo.SiteSettings{OffloadLargeRequestFields: new(true)}); err != nil {
		t.Fatal(err)
	}
	module, err := host.LoadServerModule(ctx, "file:///offload-services/index.mjs", plugins.LoadOptions{PluginID: "offload-services", HostImport: host.ServerImport, Source: `export default h=>({setup(c){
 const {defineStep,service}=h("@floway-dev/pipeline"), seen=new WeakMap();
 c.steps(defineStep({name:"before-read-body",services:{needs:service()},execute(r,s){
  const v=s.services;
  if(typeof v.onClientDisconnectRetained!=="function"||"onRetained" in v||v.onClientDisconnectRetained()!==undefined)throw Error("retention hook");
  seen.set(v.auth,v.fileStore);
  v.onAfterDrain(()=>c.event(v.clientSignal.aborted?"aborted":"before"));
  return s.next(r)
 }}),defineStep({name:"after-parse",services:{needs:service()},execute(r,s){
  const v=s.services, child=v.subRequestServices();
  if(!seen.has(v.auth)||child.auth!==v.auth||seen.get(v.auth)===v.fileStore)throw Error("offload identity");
  v.onAfterDrain(()=>c.event("after"));
  child.onAfterDrain(async()=>{await Promise.resolve();c.event("child")});
  return s.next(r)
 }}))
}})`})
	if err != nil {
		t.Fatal(err)
	}
	anchors := common.RoutePluginAnchors{ReadBody: true}
	var events []string
	setup := jsonx.NewObject()
	setup.Set("steps", host.SetupCallback(func(args []any) {
		anchors.BeforeReadBody = []pipeline.Stage{args[0].(pipeline.Stage)}
		anchors.AfterParse = []pipeline.Stage{args[1].(pipeline.Stage)}
	}))
	setup.Set("event", host.SetupCallback(func(args []any) {
		files.mu.Lock()
		defer files.mu.Unlock()
		if len(files.uploads) != 1 || (len(files.deleted) == 1) != (args[0] == "before") {
			t.Errorf("%s: uploads %v deleted %v", args[0], files.uploads, files.deleted)
		}
		events = append(events, args[0].(string))
	}))
	if err = module.Setup(ctx, setup); err != nil {
		t.Fatal(err)
	}
	parse := pipeline.MustStep(pipeline.StepDef{Name: "parse", Execute: func(_ context.Context, r pipeline.Record, s *pipeline.StepScope) (pipeline.Record, error) {
		return s.Next(r).Wait()
	}})
	end := pipeline.MustTerminal(pipeline.TerminalDef{Name: "end", Request: common.InboundHTTPRequest, Response: common.InboundHTTPResponse, Execute: func(context.Context, pipeline.Record, *pipeline.StageScope) (pipeline.Record, error) {
		return common.JSONErrorHTTPResponse(200, "ok", nil), nil
	}})
	entry, err := pipeline.Compile(anchors.ComposeHTTP(pipeline.PipelineDef{Name: "offload", Spaces: []*pipeline.Space{common.GatewaySpace}, Request: common.InboundHTTPRequest, Response: common.InboundHTTPResponse, Stages: anchors.HTTP([]pipeline.Stage{parse, end})}))
	if err != nil {
		t.Fatal(err)
	}
	var a archive
	o := a.options()
	r := mockRequest(ctx, "POST")
	auth, err := requestAuth(r.Context())
	if err != nil {
		t.Fatal(err)
	}
	auth.APIKey.ServerSecret = repo.GenerateServerSecret()
	auth.APIKey.DumpRetentionSeconds = nil
	b := o.Resolvers.Bindings(r)
	b.Repo, b.FileStore = storage, files
	body := `{"input":"` + strings.Repeat("a", offloadBodyThreshold) + `"}`
	r.Body = io.NopCloser(strings.NewReader(body))
	r.ContentLength = int64(len(body))
	w := httptest.NewRecorder()
	err = ServePipelineHTTP(w, r, common.CompiledGatewayHTTPRoute{RawBody: true, Entry: entry, SpillSchema: openairesponses.PayloadSpillSchema, RenderHostError: common.RenderOpenAIHostError}, o)
	a.work.Wait()
	if err != nil || w.Code != 200 || !slices.Equal(events, []string{"child", "after", "before"}) {
		t.Fatal(err, w.Code, w.Body, events)
	}
}

func TestHTTPAfterDrain(t *testing.T) {
	for _, status := range []int{200, 500, 499} {
		ctx, cancel := context.WithCancel(t.Context())
		var a archive
		var events []string
		release := make(chan struct{})
		end := pipeline.MustTerminal(pipeline.TerminalDef{Name: "reply", Request: common.InboundHTTPRequest, Response: common.InboundHTTPResponse, Execute: func(_ context.Context, _ pipeline.Record, s *pipeline.StageScope) (pipeline.Record, error) {
			v := pipeline.ServicesOf[*common.GatewayServices](s)
			v.OnAfterDrain(func(ctx context.Context) {
				if ctx.Err() != nil || a.discards != 1 {
					t.Errorf("cleanup context %v, dump discards %d", ctx.Err(), a.discards)
				}
				events = append(events, "parent")
			})
			v.SubRequestServices().OnAfterDrain(func(context.Context) { events = append(events, "child") })
			if err := s.Detach(func(context.Context, any, *pipeline.Logger) error {
				<-release
				events = append(events, "background")
				return nil
			}); err != nil {
				return pipeline.Record{}, err
			}
			if status == 499 {
				cancel()
			}
			if status == 500 {
				return pipeline.Record{}, errors.New("failed")
			}
			return common.JSONErrorHTTPResponse(200, "ok", nil), nil
		}})
		entry := compile(t, common.InboundHTTPRequest, common.InboundHTTPResponse, end)
		w := httptest.NewRecorder()
		err := ServePipelineHTTP(w, mockRequest(ctx, "POST"), common.CompiledGatewayHTTPRoute{Entry: entry, RenderHostError: common.RenderOpenAIHostError}, a.options())
		close(release)
		a.work.Wait()
		cancel()
		if err != nil || w.Code != status || !slices.Equal(events, []string{"background", "child", "parent"}) {
			t.Fatal(status, err, w.Code, events)
		}
	}
}
