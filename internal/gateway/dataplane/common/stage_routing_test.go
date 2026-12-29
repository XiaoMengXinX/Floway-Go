package common

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type stageDump struct {
	dump.DumpStore
	dump.DumpBroker
	record contracts.DumpWriteRecord
}

func (*stageDump) PrepareRequestBody(context.Context, []byte) (contracts.PreparedDumpRequestBody, error) {
	return contracts.PreparedDumpRequestBody{}, nil
}
func (s *stageDump) Put(_ context.Context, _ string, r contracts.DumpWriteRecord) error {
	s.record = r
	return nil
}
func (*stageDump) Publish(context.Context, string, contracts.DumpMetadata) error { return nil }
func (*stageDump) GetByID(_ context.Context, id string) (*repo.StoredUpstream, error) {
	return &repo.StoredUpstream{UpstreamRecord: shared.UpstreamRecord{ID: id}}, nil
}
func (s *stageDump) services(t *testing.T) *GatewayServices {
	t.Helper()
	d, err := dump.NewDumpAccumulator(t.Context(), "key", dump.RequestSnapshot{}, nil, 0, dump.AccumulatorOptions{Store: s, Broker: s, Upstreams: s})
	if err != nil {
		t.Fatal(err)
	}
	return &GatewayServices{Dump: d}
}

func TestStageResolveMissing(t *testing.T) {
	t.Parallel()
	var saved stageDump
	s := saved.services(t)
	s.GatewayRepo = &repo.Repo{}
	s.Auth = &GatewayAuth{User: &repo.User{}, UpstreamIDs: []string{}, ClientSettings: &contracts.ClientSettings{}}
	stage := NewResolveCandidatesStage(ResolveCandidatesOptions{Kind: shared.Generation, MissingModelError: func(m string) core.OperationResult { return core.ProtocolErrorResult(404, m, nil) }})
	host := stageHost(t, t.Context())
	tail := stageTail(GatewayCoreResponse, func(context.Context, pipeline.Record, *pipeline.StageScope) (pipeline.Record, error) {
		return pipeline.Record{}, errors.New("unexpected next")
	})
	r := stageResult(t, stageCall(t, host, s, pipeline.NewRecord(ModelID.Of("missing")), GatewayCoreResponse, stage, tail))
	if f := core.OperationErrorOf(core.Response.Get(r)); f == nil || f.Protocol != "missing" {
		t.Fatal(f)
	}
	if err := s.Dump.WriteCaptured(t.Context(), dump.ResponseSnapshot{}); err != nil {
		t.Fatal(err)
	}
	if saved.record.Meta.Field("model") != "missing" || stageDumpErrorKind(saved.record.Meta) != "gateway" {
		t.Fatal(saved.record.Meta)
	}
}

func stageDumpErrorKind(meta *jsonx.Object) any {
	f, _ := meta.Object("error")
	return f.Field("kind")
}

func TestStageFailover(t *testing.T) {
	t.Parallel()
	broken := errors.New("disconnected")
	errorAt := func(value string) core.OperationResult {
		return core.ProtocolErrorResult(503, value, pipeline.Headers{pipeline.Plain("Retry-after", value)})
	}
	ok := core.OperationOK(core.ResponseHead{Status: 200}, "ok")
	aborted := core.AbortedErrorResult(t.Context(), broken)
	for _, tc := range []struct {
		name             string
		replies          []core.OperationResult
		attempts, winner int
		wantErr          error
	}{
		{"earliest", []core.OperationResult{errorAt(" 20 "), errorAt("0.5"), errorAt("6"), errorAt("invalid")}, 4, 1, nil},
		{"tie", []core.OperationResult{errorAt("Sun, 06 Nov 2095 08:49:37 GMT"), errorAt("Sun, 06 Nov 2095 08:49:37 GMT")}, 2, 0, nil},
		{"undated", []core.OperationResult{errorAt(""), errorAt("-1")}, 2, 1, nil},
		{"success", []core.OperationResult{errorAt("1"), ok, errorAt("0")}, 2, 1, nil},
		{"aborted", []core.OperationResult{errorAt("4"), aborted, ok}, 2, 1, nil},
		{"midstream", []core.OperationResult{errorAt("4"), core.TransportErrorResult(broken, &core.ResponseHead{Status: 206}), ok}, 2, -1, broken},
		{"transport", []core.OperationResult{errorAt(""), core.TransportErrorResult(broken, nil)}, 2, -1, broken},
		{"empty", nil, 0, -1, errors.New(`Invariant broken: failover stage "gateway:run-failover" exhausted candidates with neither success nor failure`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var saved stageDump
			s := saved.services(t)
			host := stageHost(t, t.Context())
			var candidates []catalog.ModelCandidate
			for i := range tc.replies {
				candidates = append(candidates, catalog.ModelCandidate{Upstream: &shared.UpstreamSnapshot{ID: string(rune('a' + i))}, Model: jsonx.NewObject()})
			}
			var calls []context.Context
			tail := stageTail(GatewayCoreResponse.With(UpstreamTranslation.Optional()), func(ctx context.Context, req pipeline.Record, _ *pipeline.StageScope) (pipeline.Record, error) {
				i := len(calls)
				calls = append(calls, ctx)
				u := core.Upstream.Get(req)
				if req.Len() != 3 || Candidate.Get(req).Upstream != candidates[i].Upstream || u != candidates[i].Upstream || core.RequestModel.Get(req) != candidates[i].Model {
					return pipeline.Record{}, errors.New("candidate mismatch")
				}
				if !tc.replies[i].OK() {
					s.Dump.MarkUpstreamAttemptError(u.ID)
				}
				meta := UpstreamTranslationMeta{TargetAPI: u.ID, ErrorEnvelope: &ErrorEnvelope{Status: 503, Body: []byte(u.ID)}}
				return pipeline.NewRecord(core.Response.Of(tc.replies[i]), UpstreamTranslation.Of(meta)), nil
			})
			res, err := stageCall(t, host, s, pipeline.NewRecord(Candidates.Of(candidates)), GatewayCoreResponse, ApplyTranslationDumpStage, RunFailoverStage, tail).Wait()
			if len(calls) != tc.attempts {
				t.Fatalf("attempts=%d err=%v", len(calls), err)
			}
			for i, ctx := range calls {
				wantActive := i == tc.winner && tc.name != "aborted"
				if (ctx.Err() == nil) != wantActive {
					t.Errorf("attempt %d: %v", i, ctx.Err())
				}
			}
			if tc.wantErr != nil {
				if err == nil || err.Error() != tc.wantErr.Error() {
					t.Fatalf("error: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := core.Response.Get(res)
			if got.Err != tc.replies[tc.winner].Err || got.Value.Body != tc.replies[tc.winner].Value.Body {
				t.Fatal(got)
			}
			if tc.name == "aborted" {
				return
			}
			if err := s.Dump.WriteCaptured(t.Context(), dump.ResponseSnapshot{}); err != nil {
				t.Fatal(err)
			}
			wantID := candidates[tc.winner].Upstream.ID
			meta := saved.record.Meta
			u, _ := meta.Object("upstream")
			view := saved.record.Response.Upstream
			if u.Field("id") != wantID || meta.Field("targetApi") != wantID || view == nil || string(view.Body.Bytes) != wantID {
				t.Fatalf("dump: %+v", saved.record)
			}
			if !got.OK() && stageDumpErrorKind(meta) != "upstream" {
				t.Error("incorrect error attribution")
			}
		})
	}
}

func TestStageRetryAfter(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		for _, tc := range []struct {
			raw string
			ms  float64
		}{
			{"Mon, 00 Jan 2030 08:49:37 GMT", float64(time.Date(2029, 12, 31, 8, 49, 37, 0, time.UTC).UnixMilli() - time.Now().UnixMilli())},
			{"Sun, 01 Jan 2000 24:00:00 GMT", 86400000},
			{"Mon, +1 Jan 2035 00:00:00 GMT", -1},
			{"Mon, 06 Nov 1994 08:49:37 GMT", -1},
			{"Sun, 31 Feb 2030 08:49:37 GMT", 1898758177000 - float64(time.Now().UnixMilli())},
			{" 1.25 ", 1250}, {"Sun, 06 Nov 1994 08:49:37 GMT", 0}, {"Sat, 01 Jan 2000 00:00:30 GMT", 30000}, {"1e2", -1}, {"", -1},
		} {
			got, err := retryTimeForHead(&core.ResponseHead{Headers: pipeline.Headers{pipeline.Plain("retry-after", tc.raw)}})
			if err != nil || (got == nil) != (tc.ms < 0) || got != nil && *got != float64(time.Now().UnixMilli())+tc.ms {
				t.Fatalf("%s: %v %v", tc.raw, got, err)
			}
		}
	})
}

func TestStageDispatch(t *testing.T) {
	op := core.OpenAIChatCompletions
	var events []string
	dial := time.Now()
	failure := errors.New("stream ended")
	target := stageTail(core.OperationResponseSpec, func(_ context.Context, req pipeline.Record, p *pipeline.StageScope) (pipeline.Record, error) {
		events = append(events, "target")
		if req.Len() != 4 {
			return pipeline.Record{}, errors.New("extra keys in target")
		}
		result := core.ProtocolErrorResult(400, "bad", nil)
		switch core.Payload.Get(req) {
		case "stream":
			stream, err := pipeline.NewStream(p, pipeline.StreamOptions{}, func(ctx context.Context, _ *pipeline.StageScope, y pipeline.Yield[string]) error {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				y.Ok("first")
				y.Err(failure)
				return nil
			})
			if err != nil {
				return pipeline.Record{}, err
			}
			result = core.OperationOK(core.ResponseHead{Status: 200}, stream)
		case "scalar":
			result = core.OperationOK(core.ResponseHead{Status: 200}, "value")
		case "reject":
			return pipeline.Record{}, failure
		}
		return pipeline.NewRecord(core.Response.Of(result), core.DialStartedAt.Of(dial)), nil
	})
	compose := func(tail pipeline.Stage) *pipeline.Pipeline {
		return pipeline.MustCompose(pipeline.PipelineDef{Name: "branch", Spaces: []*pipeline.Space{GatewaySpace}, Request: GatewayTargetRequest, Response: core.OperationResponseSpec, Stages: []pipeline.Stage{tail}})
	}
	reg := &core.Registration{Kind: "test", Pipelines: map[core.ProtocolOp]*pipeline.Pipeline{op: compose(target)}}
	previous, err := core.Registry.ReplaceAllBuiltinsForTesting([]*core.Registration{reg})
	if err != nil {
		t.Fatal(err)
	}
	defer core.Registry.ReplaceAllBuiltinsForTesting(previous)
	compiled, err := pipeline.Compile(compose(NewUpstreamBranchDispatchStage(op)))
	if err != nil {
		t.Fatal(err)
	}
	branch := &CompiledUpstreamBranch{Pipeline: compiled}
	for _, slot := range GatewayTargetRequest {
		branch.RequestKeys = append(branch.RequestKeys, slot.Key)
	}
	old := dynamicBranchResolver
	defer SetDynamicUpstreamBranchResolver(old)
	unsupported := func(kind string) core.OperationResult { return core.ProtocolErrorResult(400, kind, nil) }
	stage := NewDispatchUpstreamStage(op, DispatchUpstreamOptions{UnsupportedUpstreamError: unsupported})
	for _, mode := range []string{"static", "override", "override missing", "uninitialized", "missing", "protocol", "reject", "scalar", "stream"} {
		t.Run(mode, func(t *testing.T) {
			events = nil
			host := stageHost(t, t.Context())
			s := &GatewayServices{Dump: &dump.DumpAccumulator{}, EvictMismatchedOutboundWebSocket: func(target OutboundWebSocketDispatchTarget) error {
				if target.UpstreamID != "id" || target.UpstreamVersion != 2 || target.Op != op {
					t.Error(target)
				}
				events = append(events, "evict")
				return nil
			}}
			if mode != "static" {
				s.WithUpstreamKind = func(ctx context.Context, kind string, f func(context.Context) error) error {
					events = append(events, "activate")
					return f(ctx)
				}
			}
			SetDynamicUpstreamBranchResolver(func(got core.ProtocolOp, kind string) (*CompiledUpstreamBranch, error) {
				if got != op || kind != "test" {
					t.Error(got, kind)
				}
				if mode == "missing" {
					return nil, nil
				}
				return branch, nil
			})
			if mode == "uninitialized" {
				SetDynamicUpstreamBranchResolver(nil)
			}
			if mode == "override" || mode == "override missing" {
				overrides := UpstreamDispatchTestOverrides{}
				if mode == "override" {
					overrides["test"] = map[core.ProtocolOp]UpstreamDispatchTestHandler{op: func(context.Context, pipeline.Record, *pipeline.BranchScope) (pipeline.Record, error) {
						events = append(events, "override")
						return pipeline.NewRecord(core.Response.Of(unsupported("override"))), nil
					}}
				}
				defer SetDispatchUpstreamOverridesForTesting(SetDispatchUpstreamOverridesForTesting(overrides))
			}
			req := pipeline.NewRecord(core.Upstream.Of(&shared.UpstreamSnapshot{Kind: "test", ID: "id", Version: 2}), core.RequestModel.Of(jsonx.NewObject()), core.Payload.Of(mode), core.InboundHTTPHeaders.Of(nil), ModelID.Of("extra"))
			res, err := stageCall(t, host, s, req, core.OperationResponseSpec, stage).Wait()
			if mode == "uninitialized" {
				if err == nil || err.Error() != "Dynamic upstream branch resolver not initialized" {
					t.Fatal(err)
				}
				return
			}
			if mode == "reject" {
				if err != failure {
					t.Fatal(err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := core.Response.Get(res)
			id := s.Dump.ConsumeFailoverAttemptUpstreamError()
			want := []string{"activate", "evict", "target"}
			switch mode {
			case "override":
				want = []string{"evict", "override"}
			case "override missing":
				want = nil
			case "missing":
				want = []string{"activate"}
			case "static":
				want = []string{"evict", "target"}
			case "stream":
				items, err := readStageStream[string](t, host, got.Value.Body)
				if err != failure || !slices.Equal(items, []string{"first"}) {
					t.Fatal(items, err)
				}
			case "scalar":
				if got.Value.Body != "value" {
					t.Fatal(got)
				}
			}
			if !slices.Equal(events, want) {
				t.Fatalf("order: %v want %v", events, want)
			}
			if mode == "override missing" || mode == "missing" {
				if core.OperationErrorOf(got).Protocol != "test" || id != nil {
					t.Fatal(got, id)
				}
			} else if !got.OK() && (id == nil || *id != "id") {
				t.Fatal("attempt not marked")
			}
			if slices.Contains(want, "target") && core.DialStartedAt.Get(res) != dial {
				t.Error("lost dial time")
			}
		})
	}
}

func TestExplicitEmptyStageName(t *testing.T) {
	for _, step := range []*pipeline.Step{NewRecordMeteringStage(core.OpenAIResponses, RecordMeteringOptions{Name: ""}), NewResolveCandidatesStage(ResolveCandidatesOptions{Name: ""}), NewStampResponseIDStage(core.OpenAIResponses, StampResponseIDOptions[string]{Name: ""})} {
		if step.Name() != "" {
			t.Fatal(step.Name())
		}
	}
}

func refusingHost(t *testing.T) (*pipeline.Host, error) {
	refused := errors.New("refused")
	host := pipeline.NewHost(t.Context(), pipeline.HostOptions{WaitUntil: func(*pipeline.Task) error { return refused }})
	t.Cleanup(func() {
		if err := host.Close(); err != nil {
			t.Error(err)
		}
		host.DrainBackground()
	})
	return host, refused
}

func cleanupBody(scope *pipeline.StageScope) (pipeline.Stream[string], error) {
	return pipeline.NewStream(scope, pipeline.StreamOptions{OnDisposeUnopened: func() func() error { return func() error { return nil } }}, func(context.Context, *pipeline.StageScope, pipeline.Yield[string]) error { return nil })
}

func TestFailoverCleanupErrorOverridesAttemptError(t *testing.T) {
	secondAttempt := false
	host, refused := refusingHost(t)
	candidates := []catalog.ModelCandidate{
		{Upstream: &shared.UpstreamSnapshot{ID: "a"}, Model: jsonx.NewObject()},
		{Upstream: &shared.UpstreamSnapshot{ID: "b"}, Model: jsonx.NewObject()},
	}
	tail := stageTail(GatewayCoreResponse, func(_ context.Context, req pipeline.Record, scope *pipeline.StageScope) (pipeline.Record, error) {
		if core.Upstream.Get(req).ID == "b" {
			secondAttempt = true
			return pipeline.Record{}, errors.New("attempt failed")
		}
		extra, err := cleanupBody(scope)
		if err != nil {
			return pipeline.Record{}, err
		}
		failure := core.ProtocolErrorResult(429, extra, nil)
		if err := pipeline.CarryResources(&failure, extra); err != nil {
			return pipeline.Record{}, err
		}
		return pipeline.NewRecord(core.Response.Of(failure)), nil
	})
	_, err := stageCall(t, host, &GatewayServices{}, pipeline.NewRecord(Candidates.Of(candidates)), GatewayCoreResponse, RunFailoverStage, tail).Wait()
	if !secondAttempt {
		t.Fatal("second attempt did not run")
	}
	if err != refused {
		t.Fatalf("got %v, want %v", err, refused)
	}
}

func TestDispatchStreamCancelFailure(t *testing.T) {
	host, refused := refusingHost(t)
	tail := stageTail(GatewayCoreResponse, func(_ context.Context, _ pipeline.Record, scope *pipeline.StageScope) (pipeline.Record, error) {
		body, err := pipeline.NewStream(scope, pipeline.StreamOptions{}, func(context.Context, *pipeline.StageScope, pipeline.Yield[any]) error { return nil })
		if err != nil {
			return pipeline.Record{}, err
		}
		extra, err := cleanupBody(scope)
		if err != nil {
			return pipeline.Record{}, err
		}
		result := core.OperationOK(core.ResponseHead{Status: 200}, []any{body, extra})
		err = pipeline.CarryResources(&result, body, extra)
		return pipeline.NewRecord(core.Response.Of(result)), err
	})
	step := pipeline.MustStep(pipeline.StepDef{Name: "hold", ShortCircuit: GatewayCoreResponse, Response: pipeline.Edge{Needs: GatewayCoreResponse}, Execute: func(_ context.Context, req pipeline.Record, scope *pipeline.StepScope) (pipeline.Record, error) {
		call := scope.Next(req)
		res, err := call.Wait()
		if err != nil {
			return pipeline.Record{}, err
		}
		result := core.Response.Get(res)
		body, _ := pipeline.AsStream[any](result.Value.Body.([]any)[0])
		wrapped, err := holdBranchStream(&scope.StageScope, call, body)
		return pipeline.NewRecord(core.Response.Of(core.OperationOK(result.Value.Head, wrapped))), err
	}})
	res := stageResult(t, stageCall(t, host, &GatewayServices{}, pipeline.Record{}, GatewayCoreResponse, step, tail))
	_, err := readStageStream[any](t, host, core.Response.Get(res).Value.Body)
	if err != refused {
		t.Fatalf("got %v, want %v", err, refused)
	}
}
