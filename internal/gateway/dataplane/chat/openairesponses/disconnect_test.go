package openairesponses

import (
	"context"
	"slices"
	"strconv"
	"testing"
	"testing/synctest"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	c "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func TestWebSocketCloseQueuedTurns(t *testing.T) {
	for name, abort := range map[string]bool{"drain": false, "abort": true} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			host := p.NewHost(ctx, p.HostOptions{})
			defer host.Close()
			s := &wsSession{
				ws:    c.WebSocketSessionContext{Scope: &p.StageScope{Scope: host.Scope}},
				turns: c.NewAsyncMessageQueue[httpx.Message](),
			}
			s.turns.Push(c.WSTextMessage("pending"))
			if abort {
				cancel()
				<-host.Context().Done()
			}
			mustOK(t, s.close())
			step := <-s.turns.Shift()
			if step.Done != abort || (!abort && step.Value.Text != "pending") {
				t.Fatalf("queued turn after close: %+v", step)
			}
		})
	}
}

func TestRetainedWebSocketTurns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		connection := p.NewHost(ctx, p.HostOptions{})
		defer connection.Close()
		db := &scenarioDB{raw: j.NewObject(), usage: j.NewArray()}
		storage, closeDB := db.open()
		defer closeDB()
		auth := &c.GatewayAuth{APIKey: &repo.APIKey{ID: "key", ServerSecret: repo.GenerateServerSecret()}, ClientSettings: &contracts.ClientSettings{}}
		model := j.NewObject(j.M("id", "m"), j.M("options", j.NewObject(j.M("onClientDisconnect", "complete"))))
		request := c.GatewayCoreRequest.With(core.Action.Required())
		route := p.MustStep(p.StepDef{Name: "candidate", Request: p.Edge{Needs: request, Consumes: p.Keys{c.ModelID, core.Action, core.InboundHTTPHeaders}, Provides: p.Spec{core.RequestModel.Required(), core.Upstream.Required()}}, Execute: func(_ context.Context, r p.Record, s *p.StepScope) (p.Record, error) {
			return s.Next(p.NewRecord(core.Upstream.Of(&shared.UpstreamSnapshot{ID: "u"}), core.RequestModel.Of(model), core.Payload.Of(core.Payload.Get(r)))).Wait()
		}})
		gates := []chan struct{}{make(chan struct{}), make(chan struct{}), make(chan struct{})}
		close(gates[1])
		var current int
		source := p.MustTerminal(p.TerminalDef{Name: "source", Request: core.UpstreamRequest, Response: core.OperationResponseSpec, Execute: func(_ context.Context, _ p.Record, s *p.StageScope) (p.Record, error) {
			i := current
			p.ServicesOf[*c.GatewayServices](s).AttemptRetention.Arm()
			stream, err := p.NewStream(s, p.StreamOptions{}, func(ctx context.Context, _ *p.StageScope, y p.Yield[*j.Object]) error {
				y.Ok(j.NewObject(j.M("type", "response.created"), j.M("response", j.NewObject(j.M("status", "in_progress"), j.M("output", j.NewArray())))))
				if i == 0 {
					y.Ok(j.NewObject(j.M("type", "response.output_item.added"), j.M("output_index", j.Int(0)), j.M("item", j.NewObject(j.M("type", "message"), j.M("id", "msg_p")))))
				}
				<-gates[i]
				if ctx.Err() != nil {
					t.Error("upstream lost before settlement", i)
				}
				usage := j.NewObject(j.M("input_tokens", j.Int([]int64{100, 30, 55}[i])), j.M("output_tokens", j.Int([]int64{250, 12, 77}[i])))
				y.Ok(j.NewObject(j.M("type", "response.completed"), j.M("response", j.NewObject(j.M("status", "completed"), j.M("output", j.NewArray()), j.M("usage", usage)))))
				return nil
			})
			return p.NewRecord(core.Response.Of(core.OperationOK(core.ResponseHead{Status: 200}, stream))), err
		}})
		entry, err := p.Compile(p.MustCompose(p.PipelineDef{Name: "turn", Spaces: spaces, Request: request, Response: c.GatewayCoreResponse, Stages: []p.Stage{route, c.NewRetainAttemptStage(op), c.NewRecordMeteringStage(op, c.RecordMeteringOptions{Operation: "chat", Usage: usageOptions}), source}}))
		mustOK(t, err)
		var sent []string
		var hosts []*p.Host
		var statuses []int
		session := &wsSession{memory: newSessionMemory(), compiled: func() *p.Compiled { return entry }, ws: c.WebSocketSessionContext{Scope: &p.StageScope{Scope: connection.Scope}, Emit: func(m httpx.Message) bool {
			raw, err := j.Parse(m.Text)
			if err != nil {
				t.Error(err)
				return false
			}
			sent = append(sent, str(asObj(raw), "type"))
			return true
		}}, services: &c.GatewayWebSocketServices{ClientSignal: ctx, Reauthenticate: func(context.Context) (*c.GatewayAuth, *gwruntime.AuthFailure, error) { return auth, nil, nil }, BeginJSONTurn: func(o c.TurnOptions) (c.JSONTurn, error) {
			hosts = append(hosts, o.Host)
			value, err := j.Parse(o.Message.Text)
			services := c.NewGatewayServices(c.GatewayServicesOptions{Auth: auth, Bindings: &gwruntime.Bindings{Repo: storage}, StartedAt: o.StartedAt, ClientSignal: o.Host.Context()})
			return c.JSONTurn{Value: value, Services: services, HasExpiredBlobs: func(j.Value) bool { return false }, Finish: func(status *int, _ func() map[string]bool) { statuses = append(statuses, *status) }}, err
		}}}
		for i := range gates {
			current = i
			active := &activeTurn{id: CreateResponseID(), interrupts: make(chan *string, 1)}
			session.active = active
			turn := &wsTurn{wsSession: session, activeTurn: active}
			message := c.WSTextMessage(`{"type":"response.create","model":"m","input":"hello","store":false}`)
			done := make(chan error, 1)
			go func() { done <- turn.run(&message) }()
			synctest.Wait()
			if i == 0 {
				sent = nil
				mustOK(t, session.interrupt(j.NewObject(j.M("response_id", active.id), j.M("mode", "discard_partial_items"))))
			} else if i == 2 {
				cancel()
			}
			mustOK(t, <-done)
			if turn.gateway.Retained() != (i != 1) {
				t.Fatal("retention", i)
			}
			if i == 0 && !slices.Equal(sent, []string{"response.interrupt.accepted", "response.output_item.interrupted", "response.incomplete"}) {
				t.Fatal(sent)
			}
			if i == 1 {
				hosts[i].DrainBackground()
				if db.usage.Len() != 1 {
					t.Fatal("later turn blocked", db.usage.Len())
				}
			}
		}
		if !slices.Equal(statuses, []int{200, 200, 499}) {
			t.Fatal(statuses)
		}
		close(gates[0])
		close(gates[2])
		for _, host := range hosts {
			host.DrainBackground()
		}
		if db.usage.Len() != 3 {
			t.Fatal("usage", db.usage.Len())
		}
		totals := map[string]int64{}
		for _, row := range db.usage.All() {
			for _, m := range arr(asObj(row), "metrics").All() {
				metric := asObj(m)
				n, err := strconv.ParseInt(str(metric, "quantity"), 10, 64)
				mustOK(t, err)
				totals[str(metric, "metric")] += n
			}
		}
		if totals["input_tokens"] != 185 || totals["output_tokens"] != 339 {
			t.Fatal(totals)
		}
	})
}
