package openairesponses

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chat/anthropicmessages"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chat/geminigeneratecontent"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chat/openaichatcompletions"
	c "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common/testbody"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	runtime "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	tv "github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
)

func mustOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func TestResponseScenarios(t *testing.T) {
	targets := map[core.ProtocolOp]*p.Pipeline{op: Target, core.AnthropicMessages: anthropicmessages.Target, core.GeminiGenerateContent: geminigeneratecontent.Target, core.OpenAIChatCompletions: openaichatcompletions.Target}
	turn, err := p.Compile(NewTurnPipeline(targets))
	mustOK(t, err)
	routes := map[string]*p.Pipeline{"responses": NewRoute(targets).Pipeline, "compact": NewCompactRoute(targets).Pipeline, "websocket": NewWebSocketPipeline(func() *p.Compiled { return turn })}
	entries := map[string]*p.Compiled{}
	for name, graph := range routes {
		entries[name], err = p.Compile(graph)
		mustOK(t, err)
	}
	files, err := filepath.Glob("testdata/vectors/scenario-*.json")
	mustOK(t, err)
	for _, file := range files {
		tv.RunFile(t, file, tv.Options{}, func(v *tv.Case) {
			synctest.Test(v.TB.(*testing.T), func(t *testing.T) {
				local := *v
				local.TB = t
				runScenario(t, &local, entries[str(v.Raw, "route")])
			})
		})
	}
}

type scenario struct {
	*scenarioValues
	x        *exchanges
	db       *scenarioDB
	services *c.GatewayServices
	entry    *p.Compiled
	state    *scenarioState
}

func runScenario(t *testing.T, v *tv.Case, entry *p.Compiled) {
	time.Sleep(time.Until(time.UnixMilli(1800000000000)))
	secret := strings.Repeat("ab", 32)
	values := newValues(t, v, secret)
	db := &scenarioDB{raw: v.Raw, usage: j.NewArray()}
	r, closeDB := db.open()
	defer closeDB()
	settings := obj(v.Raw, "settings")
	if settings == nil {
		settings = j.NewObject()
	}
	overrides, err := contracts.ParseClientSettingsOverrides(settings)
	mustOK(t, err)
	client := contracts.ResolveClientSettings(nil, nil, &overrides)
	auth := &c.GatewayAuth{APIKey: &repo.APIKey{ID: "key_pipeline_test", ServerSecret: secret}, User: &repo.User{ID: 1, IsAdmin: true}, ClientSettings: &client}
	base := &c.GatewayServices{Auth: auth, GatewayRepo: r, RuntimeLocation: "LOCAL"}
	base.SubRequestServices = func() *c.GatewayServices {
		return &c.GatewayServices{Auth: auth, GatewayRepo: r, RuntimeLocation: "LOCAL", StartedAt: time.Now()}
	}
	x := &exchanges{idle: make(chan struct{}, 1), trace: j.NewArray(), requests: j.NewArray()}
	restore := x.install()
	defer restore()
	h, err := c.ResponsesContentHasherFor(auth)
	mustOK(t, err)
	state := &scenarioState{memoryBacking: newSessionMemory().scoped(h), snapshots: map[string]snapshot{}, fail: obj(v.Raw, "failWrites"), trace: x.log}
	configureHostedScenario(t, v.Raw, base, x.log)
	sc := &scenario{values, x, db, base, entry, state}
	if v.Raw.Field("route") == "websocket" {
		sc.websocket()
		return
	}
	for _, raw := range arr(v.Raw, "turns").All() {
		turn := asObj(raw)
		if at, ok := j.ReadSafeInteger(turn.Field("nowMs")); ok {
			time.Sleep(time.Until(time.UnixMilli(at)))
		}
		x.cursor = 0
		x.replies = sc.input(arr(turn, "exchanges")).(*j.Array)
		result := sc.http(turn)
		sc.checkStep(obj(turn, "expect"), result, x, db)
		if t.Failed() {
			return
		}
	}
}
func (s *scenario) turn() *c.GatewayServices {
	base := *s.services
	base.StartedAt = time.Now()
	if s.db.raw.Field("dump") == false {
		return &base
	}
	accumulator, err := dump.NewDumpAccumulator(s.t.Context(), base.Auth.APIKey.ID, dump.RequestSnapshot{}, nil, base.StartedAt.UnixMilli(), dump.AccumulatorOptions{Store: s.db})
	if err != nil {
		panic(err)
	}
	accumulator.ObserveForTesting(s.observeDump)
	base.Dump = accumulator
	return &base
}
func (s *scenario) host(ctx context.Context) *p.Host {
	ctx = context.WithValue(ctx, backingFactoryKey{}, s.state.create)
	return p.NewHost(ctx, p.HostOptions{OnLog: func(p.LogEntry) {}, OnBackgroundError: func(err error, source p.BackgroundErrorSource) error {
		if source != p.SourceCancelledCall {
			s.t.Errorf("background %s: %v", source, err)
		}
		return nil
	}})
}
func (s *scenario) http(turn *j.Object) *j.Object {
	ctx, cancel := context.WithCancelCause(s.t.Context())
	defer cancel(nil)
	host := s.host(ctx)
	abort := func() { s.x.log(j.NewArray("abort")); cancel(errors.New("client gone")) }
	if n, ok := j.ReadSafeInteger(turn.Field("abortAfterMs")); ok {
		timer := time.AfterFunc(time.Duration(n)*time.Millisecond, abort)
		defer timer.Stop()
	}
	body := c.HTTPRequestBody{Kind: c.BodyJSON, Value: s.input(turn.Field("body"))}
	if raw := obj(turn, "rawBody"); raw != nil {
		body = testbody.RequestBody(raw)
	}
	req := p.NewRecord(c.InboundHTTPURL.Of("https://example.test/v1/responses"), c.InboundHTTPMethod.Of("POST"), core.InboundHTTPHeaders.Of(coretest.Headers(turn.Field("headers"))), c.InboundHTTPBody.Of(body))
	call := host.Run(s.entry, req, s.turn())
	cancelled := false
	defer func() {
		if !cancelled {
			mustOK(s.t, host.Cancel(call))
		}
		host.DrainBackground()
		mustOK(s.t, host.Close())
		s.x.settle()
	}()
	res, err := call.Wait()
	out := j.NewObject()
	if err != nil {
		out.Set("panic", s.input(obj(asObj(coretest.Value(err)), "$error")))
		res = c.RenderOpenAIHostError(c.HostError{Error: err})
	}
	response := c.InboundHTTPResponseKey.Get(res)
	out.Set("status", j.Int(int64(response.Head.Status)))
	out.Set("headers", coretest.Value(response.Head.Headers))
	if response.Stream == nil {
		if response.Body.Kind == protocol.BodyNone {
			out.Set("body", j.NewObject(j.M("kind", "none")))
		} else {
			data, _, err := c.SerializeBufferedHTTPResponseBody(response.Body)
			mustOK(s.t, err)
			out.Set("body", string(data))
		}
		return out
	}
	reader, err := response.Stream.Open(host)
	mustOK(s.t, err)
	frames := j.NewArray()
	out.Set("frames", frames)
	for item, err := range reader.All() {
		if err != nil {
			out.Set("streamPanic", obj(asObj(coretest.Value(err)), "$error"))
			break
		}
		s.x.settle()
		s.x.log(j.NewArray("frame", j.Int(int64(frames.Len()))))
		if item.Err != nil {
			e := item.Err.(*core.TransportFailure)
			frames.Append(j.NewObject(j.M("$err", j.NewObject(j.M("kind", string(e.Kind)), j.M("reason", coretest.Value(e.Cause))))))
			break
		}
		frame := item.Value
		if frame.Type == protocol.SSEComment {
			frames.Append(j.NewObject(j.M("type", "sse-comment"), j.M("comment", frame.Data)))
		} else {
			frames.Append(j.NewObject(j.M("event", frame.Event), j.M("data", frame.Data)))
		}
		if integer(turn.Field("abortAfterFrame")) == int64(frames.Len()) {
			abort()
		}
		if integer(turn.Field("read")) == int64(frames.Len()) {
			mustOK(s.t, host.Cancel(call))
			cancelled = true
			break
		}
	}
	mustOK(s.t, reader.Discard())
	return out
}
func (s *scenario) websocket() {
	t := s.t
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	host := s.host(ctx)
	inbound := make(chan httpx.Message)
	input, err := p.NewStream(&host.Scope, p.StreamOptions{}, func(ctx context.Context, _ *p.Scope, y p.Yield[httpx.Message]) error {
		for {
			select {
			case <-ctx.Done():
				return nil
			case m, ok := <-inbound:
				if !ok {
					return nil
				}
				y.Ok(m)
			}
		}
	})
	mustOK(t, err)
	s.x.replies = s.input(arr(s.vectors.Raw, "exchanges")).(*j.Array)
	var denied *runtime.AuthFailure
	ws := &c.GatewayWebSocketServices{
		Reauthenticate: func(context.Context) (*c.GatewayAuth, *runtime.AuthFailure, error) {
			return s.services.Auth, denied, nil
		},
		BeginJSONTurn: func(o c.TurnOptions) (c.JSONTurn, error) {
			text := c.WebSocketMessageText(o.Message)
			value, err := j.Parse(text)
			if err != nil {
				return c.JSONTurn{ParseError: err}, nil
			}
			s.x.log(j.NewArray("turn.create", j.Int(int64(len(text)))))
			services := s.turn()
			services.GracefulInterrupt = o.GracefulInterrupt
			return c.JSONTurn{Value: value, Services: services, HasExpiredBlobs: func(j.Value) bool { return false }, Finish: func(status *int, _ func() map[string]bool) {
				if services.Dump != nil && status != nil {
					s.x.log(j.NewArray("turn.persistDump", j.Int(int64(*status))))
				}
			}}, nil
		},
	}
	req := p.NewRecord(c.InboundHTTPURL.Of("wss://example.test/v1/responses"), core.InboundHTTPHeaders.Of(nil), c.InboundWSMessages.Of(input))
	call := host.Run(s.entry, req, ws)
	res, err := call.Wait()
	mustOK(t, err)
	response := c.InboundWSResponseKey.Get(res)
	reader, err := response.Messages.Open(host)
	mustOK(t, err)
	var sentMu sync.Mutex
	sent := j.NewArray()
	go func() {
		for item, err := range reader.All() {
			if err != nil {
				t.Error(err)
				return
			}
			sentMu.Lock()
			sent.Append(c.WebSocketMessageText(item.Value))
			sentMu.Unlock()
		}
	}()
	defer func() {
		cancel(nil)
		s.x.settle()
		mustOK(t, reader.Discard())
		mustOK(t, host.Cancel(call))
		host.DrainBackground()
		mustOK(t, host.Close())
	}()
	s.x.settle()
	for i, raw := range arr(s.vectors.Raw, "steps").All() {
		step := asObj(raw)
		if step.Has("auth") {
			denied = nil
			if o := obj(step, "auth"); o != nil {
				denied = &runtime.AuthFailure{Status: int(integer(o.Field("status"))), Reason: str(o, "reason"), Message: str(o, "message")}
			}
		}
		switch {
		case step.Has("send"):
			inbound <- c.WSTextMessage(protocol.JSONText(s.input(step.Field("send"))))
		case step.Has("sendText"):
			inbound <- c.WSTextMessage(str(step, "sendText"))
		case step.Has("abort"):
			cancel(errors.New("client gone"))
		case step.Has("close"):
			close(inbound)
		case step.Has("sleepMs"):
			time.Sleep(time.Duration(integer(step.Field("sleepMs"))) * time.Millisecond)
		}
		s.x.settle()
		sentMu.Lock()
		result := j.NewObject(j.M("sent", sent))
		sent = j.NewArray()
		sentMu.Unlock()
		if i == 0 {
			result.Set("headers", coretest.Value(response.Headers))
		}
		s.checkStep(obj(step, "expect"), result, s.x, s.db)
		if t.Failed() {
			return
		}
	}
}
