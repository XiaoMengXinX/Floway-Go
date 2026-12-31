// Package routetest runs the model and search route golden scenarios with local exchanges.
package routetest

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common/testbody"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/websearch"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type Suite struct {
	Op         core.ProtocolOp
	Routes     map[string]common.GatewayHTTPRoute
	SubRequest *pipeline.Pipeline
	Search     func(*j.Object, func()) (*websearch.Service, func() *j.Object)
}

type runKey struct{}
type run struct {
	t                       *testing.T
	raw                     *j.Object
	services                *common.GatewayServices
	cancel                  context.CancelCauseFunc
	mu                      sync.Mutex
	dispatches, trace, logs *j.Array
	next                    int
	saved                   capture
	id                      string
}

func obj(o *j.Object, k string) *j.Object { v, _ := o.Object(k); return v }
func list(o *j.Object, k string) *j.Array { v, _ := o.Array(k); return v }
func text(o *j.Object, k string) string   { v, _ := o.String(k); return v }
func number(o *j.Object, k string) int    { v, _ := j.ReadSafeInteger(o.Field(k)); return int(v) }
func fields(values ...any) *j.Object {
	o := j.NewObject()
	for i := 0; i < len(values); i += 2 {
		o.Set(values[i].(string), coretest.Value(values[i+1]))
	}
	return o
}
func check(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (s Suite) Scenario(t *testing.T) func(*testvec.Case) {
	t.Helper()
	if !core.Registry.Has("custom") {
		check(t, core.Registry.RegisterBuiltin(&core.Registration{Kind: "custom", Pipelines: map[core.ProtocolOp]*pipeline.Pipeline{s.Op: mockPipeline(s.Op)}}))
	}
	compiled := make(map[string]*pipeline.Compiled)
	for name, route := range s.Routes {
		entry, err := pipeline.Compile(route.Pipeline)
		check(t, err)
		compiled[name] = entry
	}
	if s.SubRequest != nil {
		entry, err := pipeline.Compile(s.SubRequest)
		check(t, err)
		compiled["sub:"+string(s.Op)] = entry
	}
	db, err := sqldb.Open(":memory:")
	check(t, err)
	t.Cleanup(func() { db.Close() })
	check(t, migrations.Apply(t.Context(), db, migrations.Files))
	storage := repo.New(db, repo.Options{})
	// Scenarios share only the migrated schema. Each owns its host and virtual clock.
	return func(c *testvec.Case) {
		raw := c.Raw.ShallowCopy()
		raw.Delete("expect")
		raw = c.Decode(raw).(*j.Object)
		name := text(raw, "route")
		if compiled[name] == nil {
			c.Fatalf("unknown route %s", name)
		}
		seed(c, storage, raw)
		defer func() {
			check(c, storage.Usage.DeleteAll(c.Context()))
			check(c, storage.Performance.DeleteAll(c.Context()))
			check(c, storage.Upstreams.DeleteAll(c.Context()))
		}()
		var actual *j.Object
		synctest.Test(c.TB.(*testing.T), func(t *testing.T) {
			r := &run{t: t, raw: raw, trace: j.NewArray(), dispatches: j.NewArray(), logs: j.NewArray()}
			actual = r.execute(storage, compiled[name], s.Routes[name], s.Search)
		})
		if actual != nil {
			compare(c, actual)
		}
	}
}

// The scenario defaults use the first enum and preset values.
var defaults = func() *j.Object {
	options := j.NewObject()
	for _, spec := range shared.UpstreamOptionSpecs {
		switch spec.Kind {
		case shared.BooleanOption:
			options.Set(spec.ID, false)
		case shared.EnumOption:
			options.Set(spec.ID, spec.Values[0])
		case shared.NumberOption:
			if spec.Min != nil {
				options.Set(spec.ID, j.Float(*spec.Min))
			}
		case shared.BudgetThresholdsOption:
			options.Set(spec.ID, shared.DefaultBudgetToEffortThresholds())
		case shared.PresetOrStringOption:
			options.Set(spec.ID, fields("preset", spec.Presets[0]))
		}
	}
	return options
}()

func seed(t testing.TB, storage *repo.Repo, raw *j.Object) {
	for _, v := range list(raw, "upstreams").All() {
		u := v.(*j.Object)
		kind := text(u, "kind")
		if kind == "" {
			kind = "custom"
		}
		id := text(u, "id")
		write := &repo.UpstreamModelsWrite{CacheAction: repo.UpstreamModelsCacheAction{Kind: repo.SetModelsCacheFresh, Revision: 1, FetchedAt: 1}}
		for _, item := range list(u, "models").All() {
			m := item.(*j.Object).ShallowCopy()
			m.Set("upstreamModelId", "wire-"+text(m, "id"))
			m.Set("limits", j.NewObject())
			m.Set("opaqueBlobCompatibilityScope", fields("bindToUpstream", true))
			m.Set("options", shared.ResolveEffectiveOptions(defaults, obj(m, "options")))
			write.Models = append(write.Models, repo.UpstreamModelEntry{Model: m, Source: repo.AutoModel})
		}
		_, err := storage.Upstreams.InsertAtEnd(t.Context(), repo.UpstreamInsertion{Upstream: shared.UpstreamRecord{ID: id, Name: id, Kind: kind, Enabled: true, Config: j.NewObject(), OptionOverrides: j.NewObject()}, ModelsWrite: write})
		check(t, err)
	}
}

func mockPipeline(op core.ProtocolOp) *pipeline.Pipeline {
	build := pipeline.MustStep(pipeline.StepDef{
		Name:    "test:dispatch",
		Request: pipeline.Edge{Needs: common.GatewayTargetRequest, Provides: pipeline.Spec{core.OutboundHTTPURL.Required(), core.OutboundHTTPMethod.Required(), core.OutboundHTTPHeaders.Required(), core.OutboundHTTPBody.Required()}},
		Execute: func(ctx context.Context, req pipeline.Record, scope *pipeline.StepScope) (pipeline.Record, error) {
			r := ctx.Value(runKey{}).(*run)
			u := core.Upstream.Get(req)
			item := fields("upstreamId", u.ID, "op", string(op), "model", core.RequestModel.Get(req).Field("id"), "headers", core.InboundHTTPHeaders.Get(req), "payload", payloadValue(core.Payload.Get(req)))
			r.dispatches.Append(item)
			return scope.Next(req.With(core.OutboundHTTPURL.Of("https://"+u.ID+".example/"+string(op)), core.OutboundHTTPMethod.Of("POST"), core.OutboundHTTPHeaders.Of(nil), core.OutboundHTTPBody.Of(protocol.HTTPRequestBody{Kind: protocol.BodyNone}))).Wait()
		},
	})
	return pipeline.MustCompose(pipeline.PipelineDef{Name: "test:" + string(op), Spaces: []*pipeline.Space{core.UpstreamSpace, op.Space()}, Request: common.GatewayTargetRequest, Response: core.OperationResponseSpec,
		Stages: []pipeline.Stage{build, core.NewDecodeProtocolResponseStage(op, core.DecodeResponseOptions{}), core.ReadHTTPResponseStage, core.SendHTTPStage}})
}

func (r *run) abort() { r.event("abort"); r.cancel(errors.New("client gone")) }
func (r *run) event(name string, positions ...int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e := j.NewArray(name)
	for _, i := range positions {
		e.Append(j.Int(int64(i)))
	}
	r.trace.Append(e)
}

func (r *run) execute(storage *repo.Repo, compiled *pipeline.Compiled, route common.GatewayHTTPRoute, search func(*j.Object, func()) (*websearch.Service, func() *j.Object)) *j.Object {
	t := r.t
	ctx, cancel := context.WithCancelCause(context.WithValue(t.Context(), runKey{}, r))
	r.cancel = cancel
	defer cancel(nil)
	time.Sleep(time.UnixMilli(1800000000000).Sub(time.Now()))
	auth := &common.GatewayAuth{User: &repo.User{ID: 1, IsAdmin: true}, APIKey: &repo.APIKey{ID: "key_pipeline_test"}, ClientSettings: &contracts.ClientSettings{}}
	if ids := list(r.raw, "upstreamIds"); ids != nil {
		auth.UpstreamIDs = []string{}
		for _, id := range ids.All() {
			auth.UpstreamIDs = append(auth.UpstreamIDs, id.(string))
		}
	}
	if obj(r.raw, "settings").Field("earlyStreamResponse") == true {
		auth.ClientSettings.EarlyStreamResponse.ByProtocol = map[contracts.StreamingHTTPProtocol]contracts.Sourced[bool]{"openaiCompletions": {Value: true}}
	}
	s := &common.GatewayServices{GatewayRepo: storage, Auth: auth, RuntimeLocation: "LOCAL", StartedAt: time.Now()}
	s.Fetcher = r.fetcher
	r.services = s
	var webResult func() *j.Object
	if search != nil {
		s.LocalWebSearch, webResult = search(obj(r.raw, "webSearch"), r.abort)
	}
	if r.raw.Field("dump") != false {
		d, err := dump.NewDumpAccumulator(t.Context(), auth.APIKey.ID, dump.RequestSnapshot{}, nil, time.Now().UnixMilli(), dump.AccumulatorOptions{Store: &r.saved, Broker: &r.saved, Upstreams: storage.Upstreams})
		check(t, err)
		s.Dump = d
		s.Capture = d.HTTPCapture
	}
	request := obj(r.raw, "request")
	sub := strings.HasPrefix(text(r.raw, "route"), "sub:")
	headers := pipeline.Headers{}
	if h := list(request, "headers"); h != nil {
		headers = coretest.Headers(h)
	} else if !sub {
		headers = pipeline.Headers{pipeline.Plain("content-type", "application/json")}
	}
	req := pipeline.NewRecord(core.InboundHTTPHeaders.Of(headers))
	if sub {
		req = req.With(core.Payload.Of(request.Field("payload")))
	} else {
		body := testbody.RequestBody(obj(request, "body"))
		req = req.With(common.InboundHTTPURL.Of("https://gw.example/"), common.InboundHTTPMethod.Of("POST"), common.InboundHTTPBody.Of(body))
	}
	if r.raw.Field("abort") == "start" {
		r.abort()
	}
	host := pipeline.NewHost(ctx, pipeline.HostOptions{OnLog: func(e pipeline.LogEntry) {
		r.mu.Lock()
		defer r.mu.Unlock()
		line := fields("level", string(e.Level), "stage", e.Stage, "message", e.Message)
		if e.Error != nil {
			line.Set("error", coretest.Value(e.Error))
		}
		r.logs.Append(line)
	}, OnBackgroundError: func(err error, source pipeline.BackgroundErrorSource) error {
		t.Errorf("background %s: %v", source, err)
		return err
	}})
	call := host.Run(compiled, req, s)
	res, err := call.Wait()
	out := j.NewObject()
	if !sub && errors.Is(err, context.Canceled) && ctx.Err() != nil {
		res = pipeline.NewRecord(common.InboundHTTPResponseKey.Of(common.HTTPResponseValue{Head: core.ResponseHead{Status: 499}, Body: protocol.BufferedHTTPBody{Kind: protocol.BodyNone}}))
	} else if err != nil {
		out.Set("thrown", obj(coretest.Value(err).(*j.Object), "$error"))
		if !sub && ctx.Err() == nil {
			if s.Dump != nil {
				check(t, s.Dump.Failed(err))
			}
			res = route.RenderHostError(common.HostError{Error: err})
		}
	}
	var reader *pipeline.Reader[protocol.SSEFrame]
	if sub {
		if err == nil {
			readSub(out, res)
		}
	} else if res.Len() > 0 {
		reader = r.readHTTP(out, host, common.InboundHTTPResponseKey.Get(res))
	}
	check(t, host.Cancel(call))
	if reader != nil {
		check(t, reader.Discard())
	}
	check(t, host.Close())
	host.DrainBackground()
	synctest.Wait()
	if r.next != list(r.raw, "exchanges").Len() {
		t.Errorf("used %d of %d exchanges", r.next, list(r.raw, "exchanges").Len())
	}
	out.Set("dispatches", r.dispatches)
	if r.raw.Field("trace") == true {
		out.Set("trace", r.trace)
	}
	if r.logs.Len() > 0 {
		out.Set("logs", r.logs)
	}
	if webResult != nil {
		out.Set("webSearch", webResult())
	}
	if s.Dump != nil && (ctx.Err() == nil || out.Has("frames")) {
		check(t, s.Dump.WriteCaptured(t.Context(), dump.ResponseSnapshot{Status: new(number(out, "status")), Streamed: out.Has("frames")}))
		out.Set("dump", r.saved.value())
	}
	r.metrics(out)
	r.normalize(out)
	return out
}

func readSub(out *j.Object, res pipeline.Record) {
	keys := j.NewArray()
	for k := range res.All() {
		if k == core.DialStartedAt.Name() {
			out.Set("dialStartedAt", true)
		} else {
			keys.Append(k)
		}
	}
	out.Set("keys", keys)
	result := core.Response.Get(res)
	if result.OK() {
		out.Set("head", coretest.Value(result.Value.Head))
		out.Set("value", coretest.Value(result.Value.Body))
	} else {
		out.Set("error", coretest.Value(core.OperationErrorOf(result)))
	}
}

func (r *run) readHTTP(out *j.Object, host *pipeline.Host, v common.HTTPResponseValue) *pipeline.Reader[protocol.SSEFrame] {
	out.Set("status", j.Int(int64(v.Head.Status)))
	out.Set("headers", coretest.Value(v.Head.Headers))
	if v.Stream == nil {
		body, _, err := common.SerializeBufferedHTTPResponseBody(v.Body)
		check(r.t, err)
		if body == nil {
			out.Set("body", nil)
		} else if utf8.Valid(body) {
			out.Set("body", string(body))
		} else {
			out.Set("body", body)
		}
		return nil
	}
	frames := j.NewArray()
	out.Set("frames", frames)
	limit, limited := j.ReadSafeInteger(r.raw.Field("consume"))
	if limited && limit == 0 {
		return nil
	}
	reader, err := v.Stream.Open(host)
	check(r.t, err)
	for item, err := range reader.All() {
		check(r.t, err)
		r.event("item", frames.Len())
		if item.Err != nil {
			frames.Append(fields("$err", obj(coretest.Value(pipeline.Err[any](item.Err)).(*j.Object), "error")))
			break
		}
		value, err := item.Value.Serialize()
		check(r.t, err)
		frames.Append(value)
		if frames.Len() == number(r.raw, "abortAfterItem") {
			r.abort()
		}
		if limited && frames.Len() == int(limit) {
			break
		}
	}
	return reader
}
