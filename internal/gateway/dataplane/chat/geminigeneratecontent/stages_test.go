package geminigeneratecontent

import (
	"bytes"
	"fmt"
	chat "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
	"io"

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
	t                        *testing.T
	raw                      *j.Object
	cancel                   context.CancelCauseFunc
	mu                       sync.Mutex
	trace, search, resources *j.Array
	page                     int
}

func newFixture(t *testing.T, raw *j.Object) (context.Context, *fixture) {
	ctx, cancel := context.WithCancelCause(t.Context())
	t.Cleanup(func() { cancel(nil) })
	return ctx, &fixture{t: t, raw: raw, cancel: cancel, resources: j.NewArray(), trace: j.NewArray(), search: j.NewArray()}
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
	r := field(field(f.raw, "search"), "resolve")
	if r.Has("throw") {
		return nil, errors.New(str(r, "throw"))
	}
	b := str(r, "backend")
	if b == "" {
		b = "tavily"
	}
	return &websearch.ConfiguredBackend{Type: str(r, "type"), Backend: contracts.WebSearchBackendName(b)}, nil
}

func (f *fixture) execute(ctx context.Context, b *backend, id, kind string, q object, started chan<- struct{}) (object, error) {
	method, key := "search", "results"
	switch kind {
	case imageType:
		method, key = "searchImages", "images"
	case urlType:
		method, key = "fetchPage", "pages"
	}
	f.mu.Lock()
	f.search.Append(j.NewArray(method, string(b.Backend), id, q))
	config := field(f.raw, "search")
	var r object
	if key == "pages" {
		r = as(arr(config, key).At(f.page))
		f.page++
	} else {
		r = field(field(config, key), str(q, "query"))
	}
	f.mu.Unlock()
	close(started)
	delay := time.Duration(number(r, "sleep")) * time.Millisecond
	// Let synchronous stage items run before an asynchronous backend completes.
	if f.raw.Has("stage") {
		delay += time.Nanosecond
	}
	select {
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	case <-time.After(delay):
	}
	if r.Has("throw") {
		return nil, errors.New(str(r, "throw"))
	}
	if r.Has("abort") {
		f.abort()
		<-ctx.Done()
		return nil, context.Cause(ctx)
	}
	if r == nil {
		return nil, errors.New("unexpected query")
	}
	return r, nil
}
func (f *fixture) CompressToWebP(_ context.Context, b []byte, size *platform.ImageSize) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var target any
	if size != nil {
		target = fields("width", size.Width, "height", size.Height)
	}
	f.trace.Append(j.NewArray("image.compress", j.Int(int64(len(b))), target))
	if f.raw.Has("compressError") {
		return nil, errors.New(str(f.raw, "compressError"))
	}
	return []byte(fmt.Sprintf("webp%d", len(b))), nil
}
func (f *fixture) fetch(_ context.Context, url *weburl.URL) (*httpx.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resources.Append(url.String())
	o := field(field(f.raw, "resources"), url.String())
	if o == nil {
		return &httpx.Response{Status: 404, Headers: httpx.NewHeaders(nil)}, nil
	}
	if msg, ok := o.String("throw"); ok {
		return nil, errors.New(msg)
	}
	var lines []httpx.HeaderLine
	for _, h := range coretest.Headers(o.Field("headers")) {
		lines = append(lines, httpx.HeaderLine{Name: h.Name, Value: h.Reveal()})
	}
	status := number(o, "status")
	if status == 0 {
		status = 200
	}
	data, _ := o.Field("body").([]byte)
	return &httpx.Response{Status: status, Headers: httpx.NewHeaders(lines), Body: io.NopCloser(bytes.NewReader(data))}, nil
}
func array(v any) *j.Array { a, _ := v.(*j.Array); return a }
func (f *fixture) finish(out *j.Object) {
	if f.raw.Has("resources") {
		out.Set("resources", f.resources)
	}
	if f.raw.Has("search") {
		out.Set("search", f.search)
	}
	if f.raw.Field("trace") == true {
		out.Set("trace", f.trace)
	}
}
func (f *fixture) services() *common.GatewayServices {
	settings := field(f.raw, "settings")
	opts, err := contracts.ParseClientSettingsOverrides(with(settings, "earlyStreamResponse", j.Undefined))
	check(f.t, err)
	opts.EarlyStreamResponse = &contracts.EarlyStreamOverride{All: settings.Field("earlyStreamResponse") == true}
	client := contracts.ResolveClientSettings(&opts, nil, nil)
	return &common.GatewayServices{ExternalResourceFetcher: f.fetch, ImageProcessor: f, Auth: &common.GatewayAuth{APIKey: &repo.APIKey{ID: keyID, ServerSecret: serverSecret}, User: &repo.User{IsAdmin: true}, ClientSettings: &client}, StartedAt: time.Now(), RuntimeLocation: "LOCAL"}
}

func TestStages(t *testing.T) {
	for _, name := range []string{"shape-request", "filter-candidates", "collect-stream", "suppress-thoughts", "stamp-affinity-egress", "hosted-tools-config", "hosted-tools-loop", "hosted-tools-history"} {
		testvec.RunFile(t, "testdata/vectors/stage-"+name+".json", testvec.Options{Markers: vectorOptions.Markers, Parallel: true}, stageVector)
	}
}
func stageRequest(o *j.Object) (p.Record, p.Spec) {
	var req p.Record
	var spec p.Spec
	for k, v := range o.All() {
		spec = append(spec, p.NewKey[any](k).Required())
		switch k {
		case "upstream":
			v = &up.UpstreamSnapshot{ID: str(as(v), "id"), Kind: "custom", Version: 1}
		case "candidate":
			v = catalog.ModelCandidate{Rules: field(as(v), "rules")}
		case "model":
			v = model(as(v))
		case "inbound.http.headers":
			v = coretest.Headers(v)
		case "candidates":
			var cs []catalog.ModelCandidate
			for _, c := range array(v).All() {
				o := as(c)
				cs = append(cs, catalog.ModelCandidate{Upstream: &up.UpstreamSnapshot{ID: str(field(o, "upstream"), "id")}, Model: model(field(o, "model")), Rules: field(o, "rules")})
			}
			v = cs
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
	if e := field(r, "err"); e != nil {
		return p.NewRecord(core.Response.Of(p.Err[core.OperationResponse](operationFailure(e)))), nil
	}
	if e := field(r, "throw"); e != nil {
		return p.Record{}, exchangeError(e)
	}
	closeStream := sync.OnceFunc(func() { f.record("closed", i) })
	stream, err := p.NewStream(scope, p.StreamOptions{OnDisposeUnopened: func() func() error { closeStream(); return nil }}, func(ctx context.Context, _ *p.StageScope, y p.Yield[*j.Object]) error {
		defer closeStream()
		for _, v := range array(r.Field("items")).Items() {
			o := as(v)
			switch {
			case o.Has("sleep"):
				time.Sleep(time.Duration(number(o, "sleep")) * time.Millisecond)
			case o.Has("throw"):
				return exchangeError(field(o, "throw"))
			case o.Has("abort") || o.Has("abortSilently"):
				f.abort()
				<-ctx.Done()
				closeStream()
				if o.Has("abort") {
					y.Err(protocol.AbortedStreamError(ctx))
				}
				return nil
			case o.Has("$err"):
				e := field(o, "$err")
				failure := &protocol.StreamError{Kind: protocol.StreamErrorKind(str(e, "kind")), Message: str(e, "message")}
				if failure.Kind == protocol.StreamTransport {
					failure.Cause = &core.TransportFailure{Kind: core.FailureTransport, Cause: exchangeError(field(e, "error"))}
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
	raw := as(c.Decode(without(c.Raw, "expect")))
	codec, e := chat.NewAffinityCodec(serverSecret)
	check(c, e)
	inputs := replaceInputs(c, codec, raw)
	synctest.Test(c.TB.(*testing.T), func(t *testing.T) {
		time.Sleep(time.Until(time.UnixMilli(1800000000000)))
		ctx, f := newFixture(t, raw)
		stages := map[string]*p.Step{
			"shapeGeminiGenerateContentRequestStage":        shapeStage,
			"filterGeminiGenerateContentCandidatesStage":    filterCandidatesStage,
			"collectGeminiGenerateContentStreamStage":       collectStage,
			"suppressGeminiGenerateContentThoughtsStage":    suppressStage,
			"stampGeminiGenerateContentAffinityEgressStage": stampStage,
			"runGeminiGenerateContentHostedToolsStage":      hostedStage(f.provider),
		}
		stage := stages[str(raw, "stage")]
		req, spec := stageRequest(field(raw, "request"))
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
			return f.reply(s, as(replies.At(i)), i)
		}})
		entry, err := p.Compile(p.MustCompose(p.PipelineDef{Name: "stage", Spaces: []*p.Space{common.GatewaySpace, core.UpstreamSpace, op.Space()}, Request: spec, Response: p.Spec{key.Required()}, Stages: []p.Stage{stage, tail}}))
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
		compareGolden(&local, out, inputs)
	})
}
