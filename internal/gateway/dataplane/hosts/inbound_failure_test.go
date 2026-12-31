package hosts

import (
	"context"
	"io"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
)

func TestInboundFailureDumps(t *testing.T) {
	ctx := t.Context()
	db, err := sqldb.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("CREATE TABLE site_settings(id,site_name,public_origin,offload_large_request_fields)"); err != nil {
		t.Fatal(err)
	}
	for _, transport := range []string{"HTTP", "WS"} {
		t.Run(transport, func(t *testing.T) {
			var a archive
			o := a.options()
			r := mockRequest(ctx, "POST")
			b := o.Resolvers.Bindings(r)
			b.Repo = repo.New(db, repo.Options{})
			schema := openairesponses.PayloadSpillSchema
			if transport == "HTTP" {
				r.ContentLength = offloadBodyThreshold
				anchors := common.RoutePluginAnchors{ReadBody: true}
				entry, e := pipeline.Compile(anchors.ComposeHTTP(pipeline.PipelineDef{Name: "decode", Request: common.InboundHTTPRequest, Response: common.InboundHTTPResponse, Spaces: []*pipeline.Space{common.GatewaySpace}, Stages: []pipeline.Stage{pipeline.MustTerminal(pipeline.TerminalDef{Name: "unused", Request: common.InboundHTTPRequest, Response: common.InboundHTTPResponse})}}))
				if e != nil {
					t.Fatal(e)
				}
				w := httptest.NewRecorder()
				e = ServePipelineHTTP(w, r, common.CompiledGatewayHTTPRoute{RawBody: true, Entry: entry, SpillSchema: schema, RenderHostError: common.RenderOpenAIHostError}, o)
				a.work.Wait()
				if e != nil || w.Code != 500 {
					t.Fatal(e, w.Code, w.Body)
				}
			} else {
				host := pipeline.NewHost(ctx, pipeline.HostOptions{})
				defer host.Close()
				writes := &turnDumps{ctx: ctx, host: host}
				ws := (&connection{ctx: ctx}).services(r, b, o, "", writes)
				auth, e := requestAuth(r.Context())
				if e != nil {
					t.Fatal(e)
				}
				turn, e := ws.BeginJSONTurn(common.TurnOptions{Message: httpx.Message{Text: strings.Repeat(" ", offloadBodyThreshold)}, Auth: auth, StartedAt: time.Now(), Schema: schema})
				if e == nil || turn.ParseError != nil || turn.Finish == nil || turn.Services == nil || turn.Services.Dump == nil {
					t.Fatal(turn, e)
				}
				if err := turn.Services.Dump.Failed(e); err != nil {
					t.Fatal(err)
				}
				turn.Finish(new(common.PanicHTTPStatus(e)), nil)
				writes.drain()
			}
			if len(a.writes) != 1 {
				t.Fatalf("got %d dumps", len(a.writes))
			}
			record := a.writes[0]
			failure, _ := record.Meta.Field("error").(*jsonx.Object)
			if record.Response.Status == nil || *record.Response.Status != 500 || failure.Field("kind") != "failed" || failure.Field("reason") != "site_settings singleton row missing" {
				t.Fatal(record.Response.Status, failure)
			}
		})
	}
}

func TestInboundPackLifetime(t *testing.T) {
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
	var a archive
	o := a.options()
	r := mockRequest(ctx, "POST")
	b := o.Resolvers.Bindings(r)
	b.FileStore, b.Repo = files, storage
	auth, err := requestAuth(r.Context())
	if err != nil {
		t.Fatal(err)
	}
	auth.APIKey.ServerSecret = repo.GenerateServerSecret()
	text := strings.Repeat("a", 128<<10)
	body := `{"input":"` + text + `"}`
	body += strings.Repeat(" ", offloadBodyThreshold-len(body))
	r.ContentLength = int64(len(body))
	r.Body = io.NopCloser(strings.NewReader(body))
	w := httptest.NewRecorder()
	reply := pipeline.MustTerminal(pipeline.TerminalDef{Name: "inspect", Request: common.InboundHTTPRequest, Response: common.InboundHTTPResponse, Execute: func(ctx context.Context, r pipeline.Record, s *pipeline.StageScope) (pipeline.Record, error) {
		services := pipeline.ServicesOf[*common.GatewayServices](s)
		input := common.InboundHTTPBody.Get(r).Value.(*jsonx.Object).Field("input")
		checkInboundText(t, ctx, services.SubRequestServices().FileStore, "input", input, text, true)
		if services.FileStore == files || services.UpstreamServices.FileStore != services.FileStore {
			t.Error("missing request pack")
		}
		return common.JSONErrorHTTPResponse(200, "ok", nil), nil
	}})
	anchors := common.RoutePluginAnchors{ReadBody: true}
	entry, err := pipeline.Compile(anchors.ComposeHTTP(pipeline.PipelineDef{Name: "read", Request: common.InboundHTTPRequest, Response: common.InboundHTTPResponse, Spaces: []*pipeline.Space{common.GatewaySpace}, Stages: []pipeline.Stage{reply}}))
	if err != nil {
		t.Fatal(err)
	}
	err = ServePipelineHTTP(w, r, common.CompiledGatewayHTTPRoute{RawBody: true, Entry: entry, SpillSchema: openairesponses.PayloadSpillSchema, RenderHostError: common.RenderOpenAIHostError}, o)
	a.work.Wait()
	if err != nil || w.Code != 200 || len(files.deleted) != 1 || len(a.writes) != 1 {
		t.Fatal(err, w.Code, w.Body, files.deleted, len(a.writes))
	}
}

func TestInboundPackReleaseOrder(t *testing.T) {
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
	var a archive
	r := mockRequest(ctx, "POST")
	b := a.options().Resolvers.Bindings(r)
	b.FileStore = files
	b.Repo = repo.New(db, repo.Options{FileStore: files})
	auth, err := requestAuth(r.Context())
	if err != nil {
		t.Fatal(err)
	}
	packs := newConnectionPacks(files)
	for range 3 {
		request := &inboundOffload{bindings: b, auth: auth}
		if err := request.startPack(ctx); err != nil {
			t.Fatal(err)
		}
		key, err := request.allocateFileKey(jsonx.BlobBase64Binary)
		if err != nil {
			t.Fatal(err)
		}
		if err = request.pack.Put(ctx, key, []byte("body")); err != nil {
			t.Fatal(err)
		}
		if _, err = request.pack.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if err = packs.register(request); err != nil {
			t.Fatal(err)
		}
	}
	packs.discardAll(ctx)
	want := slices.Clone(files.uploads)
	slices.Reverse(want)
	if len(want) != 3 || !slices.Equal(files.deleted, want) {
		t.Fatalf("cleanup=%v want=%v", files.deleted, want)
	}
}
