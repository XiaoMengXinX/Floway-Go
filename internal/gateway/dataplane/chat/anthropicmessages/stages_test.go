package anthropicmessages

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/websearch"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
	up "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

const keyID = "key_pipeline_test"

type fixture struct {
	t             *testing.T
	raw           *j.Object
	cancel        context.CancelCauseFunc
	mu            sync.Mutex
	trace, search *j.Array
}

func newFixture(t *testing.T, raw *j.Object) (context.Context, *fixture) {
	ctx, cancel := context.WithCancelCause(t.Context())
	t.Cleanup(func() { cancel(nil) })
	return ctx, &fixture{t: t, raw: raw, cancel: cancel, trace: j.NewArray(), search: j.NewArray()}
}

func (f *fixture) record(name string, index ...int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	row := j.NewArray(name)
	for _, i := range index {
		row.Append(j.Int(int64(i)))
	}
	f.trace.Append(row)
}

func (f *fixture) abort()                                         { f.record("abort"); f.cancel(errors.New("client gone")) }
func (f *fixture) provider(*common.GatewayServices) searchService { return f }
func (f *fixture) ResolveBackend(context.Context) (*websearch.ConfiguredBackend, error) {
	f.record("search.resolve")
	r := child(child(f.raw, "search"), "resolve")
	if r.Has("throw") {
		return nil, errors.New(str(r, "throw"))
	}
	b := str(r, "backend")
	if b == "" {
		b = "tavily"
	}
	return &websearch.ConfiguredBackend{Type: str(r, "type"), Backend: contracts.WebSearchBackendName(b)}, nil
}

func (f *fixture) Search(ctx context.Context, b *websearch.ConfiguredBackend, id string, q *j.Object) (*j.Object, error) {
	if ctx.Done() == nil {
		f.t.Error("search lost request cancellation")
	}
	f.search.Append(j.NewArray("search", string(b.Backend), id, q))
	r := child(child(child(f.raw, "search"), "results"), str(q, "query"))
	time.Sleep(time.Duration(number(r, "sleep")) * time.Millisecond)
	if r.Has("throw") {
		return nil, errors.New(str(r, "throw"))
	}
	if r.Has("abort") {
		f.abort()
		return nil, context.Canceled
	}
	if r == nil {
		return nil, errors.New("unexpected query")
	}
	return r, nil
}

func (f *fixture) finish(out *j.Object) {
	if f.raw.Has("search") {
		out.Set("search", f.search)
	}
	if f.raw.Field("trace") == true {
		out.Set("trace", f.trace)
	}
}

func (f *fixture) services() *common.GatewayServices {
	settings := child(f.raw, "settings")
	opts, err := contracts.ParseClientSettingsOverrides(with(settings, "earlyStreamResponse", j.Undefined))
	check(f.t, err)
	opts.EarlyStreamResponse = &contracts.EarlyStreamOverride{All: settings.Field("earlyStreamResponse") == true}
	client := contracts.ResolveClientSettings(&opts, nil, nil)
	return &common.GatewayServices{Auth: &common.GatewayAuth{APIKey: &repo.APIKey{ID: keyID, ServerSecret: serverSecret}, User: &repo.User{IsAdmin: true}, ClientSettings: &client}, StartedAt: time.Now(), RuntimeLocation: "LOCAL"}
}

func TestStages(t *testing.T) {
	for _, name := range []string{"answer-claude-code-probe", "collect-stream", "request", "shim-web-search", "stamp-affinity-egress"} {
		testvec.RunFile(t, "testdata/vectors/stage-"+name+".json", vectorOptions, stageVector)
	}
}

func stageRequest(o *j.Object) (p.Record, p.Spec) {
	var req p.Record
	var spec p.Spec
	for k, v := range o.All() {
		spec = append(spec, p.NewKey[any](k).Required())
		switch k {
		case "upstream":
			v = &up.UpstreamSnapshot{ID: str(object(v), "id"), Kind: "custom", Version: 1}
		case "candidate":
			v = catalog.ModelCandidate{Rules: child(object(v), "rules")}
		case "model":
			v = model(object(v))
		case "inbound.http.headers":
			v = coretest.Headers(v)
		case "anthropicBeta":
			v = stringsOf(array(v))
		}
		req = req.With(p.F(k, v))
	}
	return req, spec
}

func exchangeError(o *j.Object) error {
	err := errors.New(str(o, "message"))
	if o.Field("type") == "transport" {
		return httpx.NewTransportError(err)
	}
	return err
}

func (f *fixture) reply(scope *p.StageScope, r *j.Object, i int) (p.Record, error) {
	if e := child(r, "err"); e != nil {
		return p.NewRecord(core.Response.Of(p.Err[core.OperationResponse](operationFailure(e)))), nil
	}
	if e := child(r, "throw"); e != nil {
		return p.Record{}, exchangeError(e)
	}
	closeStream := func() { f.record("closed", i) }
	stream, err := p.NewStream(scope, p.StreamOptions{OnDisposeUnopened: func() func() error { closeStream(); return nil }}, func(ctx context.Context, _ *p.StageScope, y p.Yield[*j.Object]) error {
		defer closeStream()
		for _, v := range array(r.Field("items")).Items() {
			o := object(v)
			switch {
			case o.Has("sleep"):
				time.Sleep(time.Duration(number(o, "sleep")) * time.Millisecond)
			case o.Has("throw"):
				return exchangeError(child(o, "throw"))
			case o.Has("abort") || o.Has("abortSilently"):
				f.abort()
				<-ctx.Done()
				if o.Has("abort") {
					y.Err(protocol.AbortedStreamError(ctx))
				}
				return nil
			case o.Has("$err"):
				e := child(o, "$err")
				failure := &protocol.StreamError{Kind: protocol.StreamErrorKind(str(e, "kind")), Message: str(e, "message")}
				if failure.Kind == protocol.StreamTransport {
					failure.Cause = &core.TransportFailure{Kind: core.FailureTransport, Cause: exchangeError(child(e, "error"))}
				}
				y.Err(failure)
				return nil
			default:
				y.Ok(o)
			}
		}
		return nil
	})
	if err != nil {
		return p.Record{}, err
	}
	head := core.ResponseHead{Status: 200, Headers: p.Headers{p.Plain("x-up", "1")}}
	if r.Has("status") {
		head.Status = number(r, "status")
	}
	if r.Has("headers") {
		head.Headers = coretest.Headers(r.Field("headers"))
	}
	return p.NewRecord(core.Response.Of(core.OperationOK(head, stream))), nil
}

func (f *fixture) readStage(host *p.Host, r core.OperationResult, out *j.Object) error {
	if r.Err != nil {
		out.Set("error", coretest.Value(r.Err))
		return nil
	}
	out.Set("head", coretest.Value(r.Value.Head))
	stream, ok := p.AsStream[*j.Object](r.Value.Body)
	if !ok {
		out.Set("scalar", r.Value.Body)
		return nil
	}
	items := j.NewArray()
	out.Set("items", items)
	limit := number(f.raw, "consume")
	if f.raw.Has("consume") && limit == 0 {
		return nil
	}
	reader, err := stream.Open(host)
	if err != nil {
		return err
	}
	defer reader.Discard()
	for item, err := range reader.All() {
		if err != nil {
			return err
		}
		f.record("item", items.Len())
		if item.Err == nil {
			items.Append(item.Value)
		} else {
			failure := item.Err.(*protocol.StreamError)
			detail := fields("kind", string(failure.Kind))
			if failure.Message != "" {
				detail.Set("message", failure.Message)
			}
			if failure.Kind == protocol.StreamTransport {
				detail.Set("error", coretest.Value(failure.Cause))
			} else if failure.Cause != nil {
				detail.Set("reason", coretest.Value(failure.Cause))
			}
			items.Append(fields("$err", detail))
		}
		if items.Len() == limit {
			break
		}
	}
	return nil
}

func stageVector(c *testvec.Case) {
	raw := object(c.Decode(with(c.Raw, "expect", j.Undefined)))
	synctest.Test(c.TB.(*testing.T), func(t *testing.T) {
		ctx, f := newFixture(t, raw)
		stages := map[string]*p.Step{
			"answerClaudeCodeProbeStage":                    probeStage,
			"collectAnthropicMessagesStreamStage":           collectStage,
			"overrideAnthropicMessagesCacheTtlStage":        cacheStage,
			"shapeAnthropicMessagesRequestStage":            shapeStage,
			"stripAnthropicMessagesBillingAttributionStage": billingStage,
			"shimAnthropicMessagesWebSearchStage":           searchStage(generate, generatePicker, f.provider),
			"stampAnthropicMessagesAffinityEgressStage":     affinityStage,
		}
		stage := stages[str(raw, "stage")]
		req, spec := stageRequest(child(raw, "request"))
		key := core.Response
		if stage == collectStage {
			key = common.InboundResponse
		}
		replies := array(raw.Field("downstream"))
		calls := j.NewArray()
		out := fields("downstream", calls)
		tail := p.MustTerminal(p.TerminalDef{Name: "stub", Response: common.GatewayCoreResponse, Execute: func(_ context.Context, req p.Record, s *p.StageScope) (p.Record, error) {
			if _, ok := common.Stream.Lookup(req); ok {
				return p.Record{}, errors.New("stream key not consumed")
			}
			v, ok := core.Payload.Lookup(req)
			if !ok {
				v = j.Undefined
			}
			i := calls.Len()
			calls.Append(v)
			f.record("next", i)
			if i >= replies.Len() {
				return p.Record{}, errors.New("unexpected next")
			}
			return f.reply(s, object(replies.At(i)), i)
		}})
		entry, err := p.Compile(p.MustCompose(p.PipelineDef{Name: "stage", Spaces: []*p.Space{common.GatewaySpace, core.UpstreamSpace, generate.Space()}, Request: spec, Response: p.Spec{key.Required()}, Stages: []p.Stage{stage, tail}}))
		check(t, err)
		host := p.NewHost(ctx, p.HostOptions{OnBackgroundError: func(err error, _ p.BackgroundErrorSource) error { t.Error(err); return err }})
		call := host.Run(entry, req, f.services())
		res, err := call.Wait()
		if err == nil {
			err = f.readStage(host, key.Get(res), out)
		}
		if err != nil {
			out.Set("thrown", errorValue(err))
		}
		check(t, host.Cancel(call))
		check(t, host.Close())
		host.DrainBackground()
		if calls.Len() != replies.Len() && raw.Field("allowUnused") != true {
			t.Error("unused downstream replies")
		}
		f.finish(out)
		local := *c
		local.TB = t
		compareGolden(&local, out, nil)
	})
}
