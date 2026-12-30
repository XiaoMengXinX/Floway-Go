package common

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func TestRetainedAttempt(t *testing.T) {
	for _, mode := range []string{"head", "unopened", "pending", "timeout", "teardown", "before-send"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				if mode == "timeout" {
					defer SetClientDisconnectDrainTimeoutForTesting(SetClientDisconnectDrainTimeoutForTesting(time.Second))
				}
				ctx, cancel := context.WithCancelCause(t.Context())
				defer cancel(nil)
				reason := errors.New("gone")
				services := meteringServices()
				services.ClientSignal = ctx
				services.attempts = new(attemptSet)
				services.Dump = &dump.DumpAccumulator{}
				var failure string
				services.Dump.ObserveForTesting(func(name string, args ...any) {
					if name == "Failed" {
						failure = args[0].(error).Error()
					}
				})
				closed := 0
				services.OnRetained = func() func() { return func() { closed++ } }
				ready, release := make(chan struct{}), make(chan struct{})
				var pulled int
				terminal := p.MustTerminal(p.TerminalDef{Name: "source", Request: core.UpstreamRequest, Response: GatewayCoreResponse, Execute: func(ctx context.Context, _ p.Record, s *p.StageScope) (p.Record, error) {
					retention := p.ServicesOf[*GatewayServices](s).AttemptRetention
					if mode != "before-send" {
						retention.Arm()
					}
					close(ready)
					switch mode {
					case "head":
						<-release
					case "timeout", "teardown", "before-send":
						<-ctx.Done()
						return p.NewRecord(core.Response.Of(core.AbortedErrorResult(ctx, nil))), nil
					}
					stream, err := p.NewStream(s, p.StreamOptions{}, func(ctx context.Context, _ *p.StageScope, y p.Yield[string]) error {
						pulled++
						y.Ok("a")
						<-release
						if ctx.Err() != nil {
							return errors.New("upstream cancelled during drain")
						}
						pulled++
						y.Ok("b")
						return nil
					})
					return p.NewRecord(core.Response.Of(core.OperationOK(core.ResponseHead{Status: 200}, stream))), err
				}})
				stages := []p.Stage{NewRetainAttemptStage(core.OpenAIResponses)}
				bill := mode == "head" || mode == "unopened" || mode == "pending"
				if bill {
					db, err := sqldb.Open(":memory:")
					if err != nil {
						t.Fatal(err)
					}
					defer db.Close()
					if err := migrations.Apply(t.Context(), db, migrations.Files); err != nil {
						t.Fatal(err)
					}
					services.GatewayRepo = repo.New(db, repo.Options{})
					stages = append(stages, NewRecordMeteringStage(core.OpenAIResponses, RecordMeteringOptions{Operation: "chat", Usage: MeteringUsageOptions{CreateStreamAccumulator: func(c MeteringStreamUsageContext) (StreamUsageAccumulator, error) {
						return &usageProbe{identity: c.Identity}, nil
					}}}))
				}
				compiled, err := p.Compile(p.MustCompose(p.PipelineDef{Name: "retention", Spaces: []*p.Space{GatewaySpace, core.UpstreamSpace}, Request: core.UpstreamRequest, Response: GatewayCoreResponse, Stages: append(stages, terminal)}))
				if err != nil {
					t.Fatal(err)
				}
				host := p.NewHost(ctx, p.HostOptions{OnBackgroundError: func(err error, source p.BackgroundErrorSource) error { t.Errorf("%s: %v", source, err); return err }})
				model := j.NewObject(j.M("id", "m"), j.M("options", j.NewObject(j.M("onClientDisconnect", "complete"))))
				call := host.Run(compiled, p.NewRecord(core.Upstream.Of(&shared.UpstreamSnapshot{ID: "u"}), core.RequestModel.Of(model), core.Payload.Of(j.NewObject())), services)
				<-ready
				var reader *p.Reader[string]
				if mode == "pending" || mode == "unopened" {
					res, err := call.Wait()
					if err != nil {
						t.Fatal(err)
					}
					body, _ := p.AsStream[string](core.Response.Get(res).Value.Body)
					reader, err = body.Open(host)
					if err != nil {
						t.Fatal(err)
					}
					if mode == "pending" {
						item, ok, err := reader.Next()
						if !ok || item.Value != "a" || err != nil {
							t.Fatal(item, err)
						}
						pending := reader.Start()
						synctest.Wait()
						cancel(reason)
						item, ok, err = pending.Wait()
						if !ok || AbortedOperationStreamReason(item.Err) != reason || err != nil {
							t.Fatal(item, err)
						}
					} else {
						cancel(reason)
					}
				} else if mode != "teardown" {
					cancel(reason)
					res, err := call.Wait()
					if err != nil {
						t.Fatal(err)
					}
					if e := core.OperationErrorOf(core.Response.Get(res)); e == nil || e.Kind != core.FailureAborted || e.Cause != reason {
						t.Fatal(e)
					}
				}
				if err := host.Cancel(call); err != nil {
					t.Fatal(err)
				}
				if reader != nil {
					if err := reader.Discard(); err != nil {
						t.Fatal(err)
					}
				}
				if err := host.Close(); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				retained := bill || mode == "timeout"
				if services.Retained() != retained || closed != 0 || services.AttemptRetention != nil {
					t.Fatal("retention or service isolation", closed)
				}
				close(release)
				if mode == "timeout" {
					time.Sleep(time.Second)
				}
				host.DrainBackground()
				if mode == "timeout" && failure != "Client disconnect drain timeout" {
					t.Fatal(failure)
				}
				if retained && closed != 1 {
					t.Fatal("cleanup", closed)
				}
				if bill {
					rows, err := services.GatewayRepo.Usage.ListAll(t.Context())
					if err != nil || pulled != 2 || len(rows) != 1 || rows[0].Requests != 1 || rows[0].Metrics[0].Quantity != "3" {
						t.Fatal(pulled, rows, err)
					}
				}
			})
		})
	}
}

func TestRetainedAttemptDump(t *testing.T) {
	const inBand = "Upstream SSE reported an error"
	for _, tc := range []struct {
		name          string
		before, after string // stream events around the disconnect
		want          []string
	}{
		{"transport", "", "", []string{"SetUpstream u", "Failed wire"}},
		{"error before disconnect", "error", "token", nil},
		{"error after disconnect", "token", "error", []string{"Failed " + inBand}},
		{"errors around disconnect", "error", "error", []string{"Failed " + inBand}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				db, err := sqldb.Open(":memory:")
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				if err := migrations.Apply(t.Context(), db, migrations.Files); err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithCancelCause(t.Context())
				defer cancel(nil)
				services := meteringServices()
				services.GatewayRepo = repo.New(db, repo.Options{})
				services.ClientSignal = ctx
				services.attempts = new(attemptSet)
				services.Dump = &dump.DumpAccumulator{}
				var got []string
				services.Dump.ObserveForTesting(func(name string, args ...any) {
					if name == "SetUpstream" || name == "Failed" {
						got = append(got, fmt.Sprint(name, " ", args[0]))
					}
				})
				ready, release := make(chan struct{}), make(chan struct{})
				terminal := p.MustTerminal(p.TerminalDef{Name: "source", Request: core.UpstreamRequest, Response: GatewayCoreResponse, Execute: func(_ context.Context, _ p.Record, s *p.StageScope) (p.Record, error) {
					p.ServicesOf[*GatewayServices](s).AttemptRetention.Arm()
					close(ready)
					if tc.before == "" {
						<-release
						return p.NewRecord(core.Response.Of(p.Err[core.OperationResponse](&core.OperationError{Kind: core.FailureTransport, Cause: errors.New("wire")}))), nil
					}
					stream, err := p.NewStream(s, p.StreamOptions{}, func(_ context.Context, _ *p.StageScope, y p.Yield[string]) error {
						y.Ok(tc.before)
						<-release
						y.Ok(tc.after)
						return nil
					})
					return p.NewRecord(core.Response.Of(core.OperationOK(core.ResponseHead{Status: 200}, stream))), err
				}})
				metering := NewRecordMeteringStage(core.OpenAIResponses, RecordMeteringOptions{
					Operation:     "chat",
					IsInBandError: func(v any) bool { return v == "error" },
					Usage: MeteringUsageOptions{CreateStreamAccumulator: func(c MeteringStreamUsageContext) (StreamUsageAccumulator, error) {
						return &usageProbe{identity: c.Identity}, nil
					}},
				})
				compiled, err := p.Compile(p.MustCompose(p.PipelineDef{Name: "retention", Spaces: []*p.Space{GatewaySpace, core.UpstreamSpace}, Request: core.UpstreamRequest, Response: GatewayCoreResponse, Stages: []p.Stage{NewRetainAttemptStage(core.OpenAIResponses), metering, terminal}}))
				if err != nil {
					t.Fatal(err)
				}
				host := p.NewHost(ctx, p.HostOptions{OnBackgroundError: func(err error, source p.BackgroundErrorSource) error { t.Errorf("%s: %v", source, err); return err }})
				model := j.NewObject(j.M("id", "m"), j.M("options", j.NewObject(j.M("onClientDisconnect", "complete"))))
				call := host.Run(compiled, p.NewRecord(core.Upstream.Of(&shared.UpstreamSnapshot{ID: "u"}), core.RequestModel.Of(model), core.Payload.Of(j.NewObject())), services)
				<-ready
				var reader *p.Reader[string]
				if tc.before != "" {
					res, err := call.Wait()
					if err != nil {
						t.Fatal(err)
					}
					body, _ := p.AsStream[string](core.Response.Get(res).Value.Body)
					if reader, err = body.Open(host); err != nil {
						t.Fatal(err)
					}
					if item, ok, err := reader.Next(); !ok || item.Value != tc.before || err != nil {
						t.Fatal(item, ok, err)
					}
					pending := reader.Start()
					synctest.Wait()
					cancel(errors.New("gone"))
					if _, _, err := pending.Wait(); err != nil {
						t.Fatal(err)
					}
				} else {
					cancel(errors.New("gone"))
					if _, err := call.Wait(); err != nil {
						t.Fatal(err)
					}
				}
				if err := host.Cancel(call); err != nil {
					t.Fatal(err)
				}
				if reader != nil {
					if err := reader.Discard(); err != nil {
						t.Fatal(err)
					}
				}
				if err := host.Close(); err != nil {
					t.Fatal(err)
				}
				close(release)
				host.DrainBackground()
				if !slices.Equal(got, tc.want) {
					t.Errorf("dump calls %q, want %q", got, tc.want)
				}
				samples, err := services.GatewayRepo.Performance.ListAll(t.Context())
				if err != nil || len(samples) != 1 || samples[0].Requests != 1 || samples[0].ErrorsWithOutput+samples[0].ErrorsNoOutput != 1 {
					t.Errorf("performance %+v, %v", samples, err)
				}
				charges, err := services.GatewayRepo.Usage.ListAll(t.Context())
				if err != nil || (tc.before == "") != (len(charges) == 0) || len(charges) > 0 && (charges[0].Requests != 1 || charges[0].Metrics[0].Quantity != "3") {
					t.Errorf("usage %+v, %v", charges, err)
				}
			})
		})
	}
}
