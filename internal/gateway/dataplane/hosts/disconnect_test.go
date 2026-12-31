package hosts

import (
	"context"
	"net/http/httptest"
	"testing"
	"testing/synctest"

	c "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func TestHTTPDisconnectArchive(t *testing.T) {
	for _, mode := range []string{"head", "stream", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				release := make(chan struct{})
				var a archive
				options := a.options()
				model := j.NewObject(j.M("options", j.NewObject(j.M("onClientDisconnect", "complete"))))
				if mode == "cancel" {
					model = j.NewObject()
				}
				target := p.Spec{core.Upstream.Required(), core.RequestModel.Required()}
				route := p.MustStep(p.StepDef{Name: "route",
					Request:  p.Edge{Needs: c.InboundHTTPRequest, Consumes: p.Keys{c.InboundHTTPURL, c.InboundHTTPMethod, c.InboundHTTPBody, core.InboundHTTPHeaders}, Provides: target},
					Response: p.Edge{Needs: c.GatewayCoreResponse, Consumes: p.Keys{core.Response}, Provides: c.InboundHTTPResponse},
					Execute: func(_ context.Context, _ p.Record, s *p.StepScope) (p.Record, error) {
						res, err := s.Next(p.NewRecord(core.Upstream.Of(&shared.UpstreamSnapshot{}), core.RequestModel.Of(model))).Wait()
						if err != nil {
							return p.Record{}, err
						}
						r := core.Response.Get(res)
						if !r.OK() {
							return c.JSONErrorHTTPResponse(499, "", nil), nil
						}
						body, _ := p.AsStream[protocol.SSEFrame](r.Value.Body)
						return p.NewRecord(c.InboundHTTPResponseKey.Of(c.InboundHTTPResponseValue(r.Value.Head, protocol.BufferedHTTPBody{}, &body))), nil
					}})
				drained := false
				source := p.MustTerminal(p.TerminalDef{Name: "source", Request: target, Response: c.GatewayCoreResponse, Execute: func(ctx context.Context, _ p.Record, s *p.StageScope) (p.Record, error) {
					services := p.ServicesOf[*c.GatewayServices](s)
					if mode != "cancel" {
						services.AttemptRetention.Arm()
					}
					if mode == "head" {
						cancel()
						<-release
						drained = ctx.Err() == nil
						return p.NewRecord(core.Response.Of(core.OperationOK(core.ResponseHead{Status: 200}, true))), nil
					}
					stream, err := p.NewStream(s, p.StreamOptions{}, func(ctx context.Context, _ *p.StageScope, y p.Yield[protocol.SSEFrame]) error {
						y.Ok(protocol.NewSSEFrame("first"))
						cancel()
						select {
						case <-ctx.Done():
							return nil
						case <-release:
						}
						drained = true
						y.Ok(protocol.NewSSEFrame("tail"))
						return nil
					})
					return p.NewRecord(core.Response.Of(core.OperationOK(core.ResponseHead{Status: 200}, stream))), err
				}})
				entry, err := p.Compile(p.MustCompose(p.PipelineDef{Name: "disconnect", Spaces: []*p.Space{c.GatewaySpace, core.UpstreamSpace}, Request: c.InboundHTTPRequest, Response: c.InboundHTTPResponse, Stages: []p.Stage{route, c.NewRetainAttemptStage(core.OpenAIResponses), source}}))
				if err != nil {
					t.Fatal(err)
				}
				w := httptest.NewRecorder()
				if err := ServePipelineHTTP(w, mockRequest(ctx, "POST"), c.CompiledGatewayHTTPRoute{Entry: entry}, options); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				if mode != "cancel" && len(a.writes) > 0 {
					t.Fatal("archived before drain")
				}
				close(release)
				a.work.Wait()
				if len(a.writes) != 1 || drained != (mode != "cancel") {
					t.Fatal(len(a.writes), drained)
				}
				record := a.writes[0]
				if *record.Response.Status != w.Code {
					t.Fatal(record.Response.Status, w.Code)
				}
				if mode == "cancel" {
					if record.Meta.Has("clientDisconnected") || record.Capture.Response.Error == nil || *record.Capture.Response.Error != "Stream aborted" {
						t.Fatal(record.Meta)
					}
					return
				}
				if record.Meta.Field("clientDisconnected") != true || record.Meta.Field("error") != nil {
					t.Fatal(record.Meta)
				}
				if mode == "head" {
					if w.Code != 499 || w.Body.Len() != 0 || record.Capture.Response != nil || len(record.Response.Headers) != 0 {
						t.Fatal(w.Code, w.Body, record.Response)
					}
				} else if w.Code != 200 || w.Body.String() != "data: first\n\n" || !record.Capture.Response.Complete || string(record.Capture.Response.Body.Bytes) != w.Body.String() {
					t.Fatal(w.Code, w.Body, record.Capture.Response)
				}
			})
		})
	}
}

func TestHTTPLateDisconnectCleanup(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		r := mockRequest(ctx, "POST")
		auth, err := requestAuth(r.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !enabled {
			auth.APIKey.DumpRetentionSeconds = nil
		}
		release := make(chan struct{})
		var cleaned bool
		var a archive
		stage := p.MustTerminal(p.TerminalDef{Name: "late", Request: c.InboundHTTPRequest, Response: c.InboundHTTPResponse, Execute: func(_ context.Context, _ p.Record, s *p.StageScope) (p.Record, error) {
			v := p.ServicesOf[*c.GatewayServices](s)
			cancel()
			<-release
			if v.ClientSignal.Err() == nil {
				t.Error("missing client cancellation")
			}
			v.OnRetained()
			v.OnAfterDrain(func(context.Context) { cleaned = true })
			return c.JSONErrorHTTPResponse(200, "late", nil), nil
		}})
		entry := compile(t, c.InboundHTTPRequest, c.InboundHTTPResponse, stage)
		w := httptest.NewRecorder()
		err = ServePipelineHTTP(w, r, c.CompiledGatewayHTTPRoute{Entry: entry}, a.options())
		close(release)
		a.work.Wait()
		cancel()
		if err != nil || w.Code != 499 || !cleaned {
			t.Fatal(enabled, err, w.Code, cleaned)
		}
		if enabled && (len(a.writes) != 1 || *a.writes[0].Response.Status != 499 || a.writes[0].Capture.Response != nil) {
			t.Fatal(a.writes)
		}
	}
}

func TestHTTPByteStreamAbort(t *testing.T) {
	var a archive
	var signal context.Context
	ctx, cancel := context.WithCancel(t.Context())
	stage := p.MustTerminal(p.TerminalDef{Name: "bytes", Request: c.InboundHTTPRequest, Response: c.InboundHTTPResponse, Execute: func(_ context.Context, _ p.Record, s *p.StageScope) (p.Record, error) {
		signal = p.ServicesOf[*c.GatewayServices](s).ClientSignal
		stream, err := p.NewStream(s, p.StreamOptions{}, func(_ context.Context, _ *p.StageScope, y p.Yield[[]byte]) error {
			y.Ok([]byte("first"))
			y.Err(&core.TransportFailure{Kind: core.FailureAborted})
			return nil
		})
		return p.NewRecord(c.InboundHTTPResponseKey.Of(c.HTTPResponseValue{Head: core.ResponseHead{Status: 200}, Bytes: &stream})), err
	}})
	entry := compile(t, c.InboundHTTPRequest, c.InboundHTTPResponse, stage)
	w := httptest.NewRecorder()
	err := ServePipelineHTTP(w, mockRequest(ctx, "POST"), c.CompiledGatewayHTTPRoute{Entry: entry}, a.options())
	cancel()
	a.work.Wait()
	if err != nil || w.Code != 200 || w.Body.String() != "first" || len(a.writes) != 1 || signal.Err() != nil {
		t.Fatal(err, w.Code, w.Body, len(a.writes), signal.Err())
	}
	res := a.writes[0].Capture.Response
	if res.Complete || res.Error == nil || *res.Error != "Stream aborted" || string(res.Body.Bytes) != "first" {
		t.Fatal(res)
	}
}
