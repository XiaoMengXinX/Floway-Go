package openairesponses

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	c "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	gwruntime "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	api "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
)

func TestTurnDumpRetention(t *testing.T) {
	host := p.NewHost(t.Context(), p.HostOptions{})
	defer host.Close()
	auth := &c.GatewayAuth{APIKey: &repo.APIKey{ID: "key"}}
	var sent string
	finished := 0
	s := &wsSession{memory: newSessionMemory(), ws: c.WebSocketSessionContext{Scope: &p.StageScope{Scope: host.Scope}, Emit: func(m httpx.Message) bool { sent = m.Text; return true }}, services: &c.GatewayWebSocketServices{
		Reauthenticate: func(context.Context) (*c.GatewayAuth, *gwruntime.AuthFailure, error) { return auth, nil, nil },
		BeginJSONTurn: func(o c.TurnOptions) (c.JSONTurn, error) {
			if o.Auth != auth || o.Schema != api.PayloadSpillSchema {
				t.Fatal("turn options")
			}
			v, err := j.Parse(o.Message.Text)
			mustOK(t, err)
			return c.JSONTurn{Value: v, Finish: func(status *int, keys func() map[string]bool) {
				finished++
				if status != nil || len(keys()) != 0 {
					t.Fatal("unexpected archive")
				}
			}}, nil
		},
	}}
	m := c.WSTextMessage(`{"type":"response.create","event_id":"","response":{"model":"m","input":"x"}}`)
	mustOK(t, (&wsTurn{wsSession: s}).run(&m))
	if finished != 1 || m.Text != "" || sent != `{"type":"error","status":400,"error":{"type":"invalid_request_error","code":"missing_required_parameter","message":"Missing required parameter: 'model'.","param":"model"},"event_id":""}` {
		t.Fatal(finished, sent)
	}
}

func TestWebSocketInterruptDetection(t *testing.T) {
	raw := `{"event_id":"","type":"response.interrupt","padding":""}`
	exact := strings.Replace(raw, `"padding":""`, `"padding":"`+strings.Repeat("界", 65536-len(raw))+`"`, 1)
	binary := "\ufeff" + raw + strings.Repeat(" ", 65536-len(raw)-3)
	for _, tc := range []struct {
		message httpx.Message
		ok      bool
	}{
		{c.WSTextMessage(exact), true},
		{c.WSTextMessage(exact + " "), false},
		{httpx.Message{Binary: true, Data: []byte(binary)}, true},
		{httpx.Message{Binary: true, Data: []byte(binary + " ")}, false},
		{c.WSTextMessage(` { "type" : "response.create", "type":"response.interrupt"}`), false},
		{c.WSTextMessage(`{"type":"response.\u0063reate","type":"response.interrupt"}`), true},
		{c.WSTextMessage(`{"type":"response.interrupt","type":"response.create"}`), false},
		{c.WSTextMessage(`{"ty\u0070e":"response.interrupt"}`), true},
	} {
		if (interruptMessage(tc.message) != nil) != tc.ok {
			t.Errorf("binary=%v text length=%d want %v", tc.message.Binary, len(tc.message.Text), tc.ok)
		}
	}
}

func TestWebSocketExpiredContinuation(t *testing.T) {
	t.Run("local", func(t *testing.T) { checkExpiredContinuation(t, "false", `"next"`, 400) })
	t.Run("durable", func(t *testing.T) { checkExpiredContinuation(t, "true", `"next"`, 400) })
	t.Run("missing item takes precedence", func(t *testing.T) {
		checkExpiredContinuation(t, "true", `[{"type":"item_reference","id":"missing"}]`, 404)
	})
}

func checkExpiredContinuation(t *testing.T, store, input string, wantStatus int) {
	durable := &writeRecorder{memoryBacking: newSessionMemory().scoped(nil)}
	ctx := context.WithValue(t.Context(), backingFactoryKey{}, func(*repo.Repo, int64, int64, platform.FileStore) (backing, error) {
		return durable, nil
	})
	host := p.NewHost(ctx, p.HostOptions{})
	defer host.Close()
	auth := &c.GatewayAuth{APIKey: &repo.APIKey{ID: "key", ServerSecret: repo.GenerateServerSecret()}, ClientSettings: &contracts.ClientSettings{}}
	memory := newSessionMemory()
	lazy := j.NewText(j.BlobChunk(j.BlobRef{FileKey: "virtual", Encoding: j.BlobUTF8, TextByteLength: 1, RawByteLength: 1}))
	row := storedItem{APIKeyID: "key", ID: "msg", Payload: j.NewObject(j.M("item", j.NewObject(j.M("type", "message"), j.M("role", "user"), j.M("content", lazy)))), RefreshedAt: float64(time.Now().UnixMilli())}
	memory.items[itemKey(row)] = row
	memory.snapshots[repo.ScopedOpenAIResponsesKey("key", "prev")] = snapshot{APIKeyID: "key", ID: "prev", ItemIDs: j.NewArray("msg"), RefreshedAt: row.RefreshedAt}
	var sent string
	closed, finished := 0, 0
	s := &wsSession{memory: memory, ws: c.WebSocketSessionContext{
		Scope: &p.StageScope{Scope: host.Scope},
		Emit:  func(m httpx.Message) bool { sent = m.Text; return true },
		Close: func() { closed++ },
	}, services: &c.GatewayWebSocketServices{
		Reauthenticate: func(context.Context) (*c.GatewayAuth, *gwruntime.AuthFailure, error) { return auth, nil, nil },
		BeginJSONTurn: func(o c.TurnOptions) (c.JSONTurn, error) {
			v, err := j.Parse(o.Message.Text)
			mustOK(t, err)
			return c.JSONTurn{Value: v, Services: &c.GatewayServices{Auth: auth, StartedAt: o.StartedAt}, HasExpiredBlobs: func(input j.Value) bool {
				keys := map[string]bool{}
				c.CollectBlobFileKeys(input, keys)
				if !keys["virtual"] || len(keys) != 1 {
					t.Fatal(keys)
				}
				return true
			}, Finish: func(status *int, keys func() map[string]bool) {
				finished++
				if status == nil || *status != wantStatus || len(keys()) != 0 {
					t.Fatal(status, keys())
				}
			}}, nil
		},
	}}
	message := c.WSTextMessage(`{"type":"response.create","event_id":"e","model":"m","input":` + input + `,"previous_response_id":"prev","generate":false,"store":` + store + `}`)
	mustOK(t, (&wsTurn{wsSession: s, activeTurn: &activeTurn{id: "next"}}).run(&message))
	if len(durable.inserts)+len(durable.refreshes)+len(durable.snapshotsWritten) != 0 {
		t.Fatalf("expired continuation reached durable storage: %+v", durable)
	}
	if finished != 1 || len(memory.snapshots) != 0 {
		t.Fatal(finished, memory.snapshots)
	}
	if wantStatus == 404 {
		if closed != 0 || sent != `{"type":"error","status":404,"error":{"message":"Item with id 'missing' not found.","type":"invalid_request_error","param":"input","code":"invalid_request_error"},"event_id":"e"}` {
			t.Fatal(closed, sent)
		}
		return
	}
	if closed != 1 || sent != `{"type":"error","status":400,"error":{"type":"invalid_request_error","code":"websocket_connection_limit_reached","message":"Responses websocket connection limit reached. Create a new websocket connection to continue."},"event_id":"e"}` {
		t.Fatal(finished, closed, sent)
	}
}
