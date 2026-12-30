package common

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	upstream "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type usageProbe struct {
	identity              contracts.MeteredModelIdentity
	statuses              []StreamUsageCompletionStatus
	observeErr, finishErr error
}

func (a *usageProbe) Observe(any) error { return a.observeErr }
func (a *usageProbe) Finish(status StreamUsageCompletionStatus) ([]UsageEntry, error) {
	a.statuses = append(a.statuses, status)
	if a.finishErr != nil {
		return nil, a.finishErr
	}
	entry, err := UsageEntryFromTokenUsage(a.identity, jsonx.NewObject(jsonx.M("output", jsonx.Int(3))))
	return []UsageEntry{entry}, err
}

func TestRecordMeteringStage(t *testing.T) {
	db, err := sqldb.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrations.Apply(t.Context(), db, migrations.Files); err != nil {
		t.Fatal(err)
	}
	services := meteringServices()
	services.GatewayRepo = repo.New(db, repo.Options{})
	aborted := protocol.AbortedStreamError(t.Context())
	broken := protocol.TransportStreamError(errors.New("wire"))
	finish := errors.New("finish")
	observe := errors.New("observe")
	for _, tc := range []struct {
		name                             string
		streamErr, observeErr, finishErr error
		status                           StreamUsageCompletionStatus
		performance                      string
	}{
		{"complete", nil, nil, nil, StreamUsageCompletionStatus{CompletedNormally: true}, "success"},
		{"in-band", nil, nil, nil, StreamUsageCompletionStatus{CompletedNormally: true}, "failed"},
		{"abort", aborted, nil, nil, StreamUsageCompletionStatus{Aborted: true}, ""},
		{"broken", broken, nil, nil, StreamUsageCompletionStatus{}, "failed"},
		{"finish-before-error", broken, nil, finish, StreamUsageCompletionStatus{}, "zero"},
		{"finish-at-eof", nil, nil, finish, StreamUsageCompletionStatus{CompletedNormally: true}, "success"},
		{"token-error", nil, nil, nil, StreamUsageCompletionStatus{Panicked: true}, ""},
		{"observe-error", nil, observe, finish, StreamUsageCompletionStatus{Panicked: true}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer func() {
				if err := services.GatewayRepo.Performance.DeleteAll(t.Context()); err != nil {
					t.Error(err)
				}
				if err := services.GatewayRepo.Usage.DeleteAll(t.Context()); err != nil {
					t.Error(err)
				}
			}()
			probe := &usageProbe{observeErr: tc.observeErr, finishErr: tc.finishErr}
			stage := NewRecordMeteringStage(core.OpenAIResponses, RecordMeteringOptions{
				Operation: "chat",
				IsFirstOutputToken: func(v any) bool {
					if tc.name == "token-error" {
						panic(jsonx.TypeErrorf("missing output"))
					}
					return v == "token"
				},
				IsInBandError: func(v any) bool { return tc.name == "in-band" },
				Usage: MeteringUsageOptions{CreateStreamAccumulator: func(in MeteringStreamUsageContext) (StreamUsageAccumulator, error) {
					probe.identity = in.Identity
					return probe, nil
				}},
			})
			terminal := pipeline.MustTerminal(pipeline.TerminalDef{Name: "source", Request: core.UpstreamRequest, Response: core.OperationResponseSpec,
				Execute: func(_ context.Context, _ pipeline.Record, scope *pipeline.StageScope) (pipeline.Record, error) {
					stream, err := pipeline.NewStream(scope, pipeline.StreamOptions{}, func(_ context.Context, _ *pipeline.StageScope, y pipeline.Yield[string]) error {
						y.Ok("token")
						if tc.streamErr != nil {
							y.Err(tc.streamErr)
						}
						return nil
					})
					if err != nil {
						return pipeline.Record{}, err
					}
					return pipeline.NewRecord(core.Response.Of(core.OperationOK(core.ResponseHead{Status: 200}, stream)), core.DialStartedAt.Of(time.Now())), nil
				}})
			p := pipeline.MustCompose(pipeline.PipelineDef{Name: "meter", Spaces: []*pipeline.Space{GatewaySpace, core.UpstreamSpace}, Request: core.UpstreamRequest, Response: GatewayCoreResponse, Stages: []pipeline.Stage{stage, terminal}})
			compiled, err := pipeline.Compile(p)
			if err != nil {
				t.Fatal(err)
			}
			host := pipeline.NewHost(t.Context(), pipeline.HostOptions{OnBackgroundError: func(err error, _ pipeline.BackgroundErrorSource) error { t.Errorf("background: %v", err); return err }})
			defer host.DrainBackground()
			defer host.Close()
			req := pipeline.NewRecord(core.Upstream.Of(&upstream.UpstreamSnapshot{ID: "u"}), core.RequestModel.Of(jsonx.NewObject(jsonx.M("id", "m"))), core.Payload.Of(jsonx.NewObject()))
			call := host.Run(compiled, req, services)
			defer host.Cancel(call)
			res, err := call.Wait()
			if err != nil {
				t.Fatal(err)
			}
			if _, present := core.DialStartedAt.Lookup(res); present {
				t.Fatal("dial timestamp leaked")
			}
			stream, ok := pipeline.AsStream[string](core.Response.Get(res).Value.Body)
			if !ok {
				t.Fatal("missing stream")
			}
			r, err := stream.Open(host)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Discard()
			item, ok, err := r.Next()
			if tc.observeErr == nil && tc.name != "token-error" {
				if err != nil || !ok || item.Value != "token" || len(probe.statuses) != 0 {
					t.Fatalf("first item %v %v %v", item, ok, err)
				}
				item, ok, err = r.Next()
			}
			if tc.name == "token-error" {
				body, _ := OpenAIInternalErrorPayload(err).Object("error")
				detail, _ := body.Object("provider_specific_fields")
				if ok || detail.Field("name") != "TypeError" || detail.Field("cause") != jsonx.Undefined {
					t.Fatalf("token error class %v, cause %v", detail.Field("name"), detail.Field("cause"))
				}
			} else if tc.observeErr != nil || tc.finishErr != nil {
				first := tc.observeErr
				if first == nil {
					first = tc.finishErr
				}
				if !errors.Is(err, first) || ok {
					t.Fatalf("got %v, %v, want %v", item, err, first)
				}
			} else if err != nil || item.Err != tc.streamErr || ok != (tc.streamErr != nil) {
				t.Fatalf("end %v %v %v", item, ok, err)
			}
			if len(probe.statuses) != 1 || probe.statuses[0] != tc.status {
				t.Fatalf("settled with %+v", probe.statuses)
			}
			host.DrainBackground()
			performance := services.GatewayRepo.Performance
			rows, err := performance.ListAll(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if tc.performance == "" {
				if len(rows) != 0 {
					t.Fatal("unexpected performance sample")
				}
			} else {
				if len(rows) != 1 {
					t.Fatalf("got %d performance rows", len(rows))
				}
				row := rows[0]
				counts := map[string]int64{"success": row.TTFTSamplesOK, "failed": row.ErrorsWithOutput, "zero": row.ErrorsNoOutput, "neutral": row.Neutral}
				if row.Requests != 1 || counts[tc.performance] != 1 {
					t.Fatalf("performance %+v", row)
				}

			}
			usage := services.GatewayRepo.Usage
			charges, err := usage.ListAll(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if tc.finishErr == nil {
				if len(charges) != 1 || charges[0].Requests != 1 || charges[0].KeyID != "key1" || len(charges[0].Metrics) != 1 || charges[0].Metrics[0].Quantity != "3" {
					t.Fatalf("charges %+v", charges)
				}

			} else if len(charges) != 0 {
				t.Fatalf("unexpected charges %+v", charges)
			}
		})
	}
}
