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

type blobBacking struct {
	*writeRecorder
	files platform.FileStore
}

func (b *blobBacking) insertItems(ctx context.Context, rows []storedItem) error {
	for i, row := range rows {
		payload, err := j.UnspillAll(ctx, row.Payload, b.files, nil)
		if err != nil {
			return err
		}
		rows[i].Payload = payload.(*j.Object)
	}
	return b.writeRecorder.insertItems(ctx, rows)
}

func TestWebSocketExpiredContinuation(t *testing.T) {
	const missing = `[{"type":"item_reference","id":"missing"}]`
	for _, tc := range []struct {
		name, store, input string
		pack               bool
		status             int
	}{
		{"local", "false", `"next"`, false, 400},
		{"durable", "true", `"next"`, true, 400},
		{"missing item takes precedence", "true", missing, true, 404},
		{"missing pack", "true", `"next"`, false, 500},
		{"missing pack before missing item", "true", missing, false, 500},
	} {
		t.Run(tc.name, func(t *testing.T) { checkExpiredContinuation(t, tc.store, tc.input, tc.pack, tc.status) })
	}
}

func checkExpiredContinuation(t *testing.T, store, input string, pack bool, wantStatus int) {
	files := &hostedMock{files: j.NewObject(), trace: func(*j.Array) {}}
	if pack {
		files.files.Set("virtual", "eA==")
	}
	auth := &c.GatewayAuth{APIKey: &repo.APIKey{ID: "key", ServerSecret: repo.GenerateServerSecret()}, ClientSettings: &contracts.ClientSettings{}}
	memory := newSessionMemory()
	h, err := c.ResponsesContentHasherFor(auth)
	mustOK(t, err)
	durable := &writeRecorder{memoryBacking: newSessionMemory().scoped(h)}
	ctx := context.WithValue(t.Context(), backingFactoryKey{}, func(_ *repo.Repo, _, _ int64, source platform.FileStore) (backing, error) {
		return &blobBacking{durable, source}, nil
	})
	host := p.NewHost(ctx, p.HostOptions{})
	defer host.Close()
	digest := h.NewBlobTextHasher()
	mustOK(t, digest.UpdateUTF8("x"))
	lazy := j.NewText(j.BlobChunk(j.BlobRef{FileKey: "virtual", TextHash: digest.Digest(), Encoding: j.BlobUTF8, TextByteLength: 1, RawByteLength: 1}))
	seed := newStateStore("key", h, memory, nil, false)
	yesterday := time.Now().UTC().Truncate(24 * time.Hour).Add(-24 * time.Hour)
	seed.now = func() time.Time { return yesterday }
	item := hostedSchema(`{"id":"msg","type":"message","role":"user"}`)
	item.Set("content", lazy)
	mustOK(t, seed.stageInputItems(j.NewArray(item)))
	mustOK(t, seed.commitSnapshot(ctx, "prev", false, nil))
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
			return c.JSONTurn{Value: v, Services: &c.GatewayServices{Auth: auth, StartedAt: o.StartedAt, FileStore: files}, HasExpiredBlobs: func(input j.Value) bool {
				keys := map[string]bool{}
				c.CollectBlobFileKeys(input, keys)
				if !keys["virtual"] || len(keys) != 1 {
					t.Fatal(keys)
				}
				return true
			}, Finish: func(status *int, keys func() map[string]bool) {
				finished++
				if status == nil {
					t.Fatal("missing archive status")
				}
				if *status != wantStatus || len(keys()) != 0 {
					t.Fatalf("archive status %d, want %d, retained keys %v", *status, wantStatus, keys())
				}
			}}, nil
		},
	}}
	message := c.WSTextMessage(`{"type":"response.create","event_id":"e","model":"m","input":` + input + `,"previous_response_id":"prev","generate":false,"store":` + store + `}`)
	mustOK(t, (&wsTurn{wsSession: s, activeTurn: &activeTurn{id: "next"}}).run(&message))
	if store == "true" && pack {
		if len(durable.inserts) != 1 || len(durable.refreshes) != 0 || len(durable.snapshotsWritten) != 1 {
			t.Fatalf("backfill writes: %+v", durable)
		}
		snap := durable.snapshotsWritten[0]
		if snap.RefreshedAt <= float64(yesterday.UnixMilli()) || durable.items[repo.ScopedOpenAIResponsesKey("key", "msg")].RefreshedAt != snap.RefreshedAt {
			t.Fatal("retention not renewed", snap, durable.items)
		}
		files.files.Delete("virtual")
		reconnect := newStateStore("key", h, newSessionMemory(), durable, false)
		loaded, err := reconnect.loadSnapshot(ctx, "prev")
		mustOK(t, err)
		if loaded == nil || !j.Equal(loaded.ItemIDs, j.NewArray("msg")) || reconnect.getItemByID("msg").Field("content") != "x" {
			t.Fatal("reconnect lost history", loaded)
		}
	} else if len(durable.inserts)+len(durable.refreshes)+len(durable.snapshotsWritten) != 0 {
		t.Fatalf("expired continuation reached durable storage: %+v", durable)
	}
	if finished != 1 || len(memory.snapshots) != 0 {
		t.Fatal(finished, memory.snapshots)
	}
	if wantStatus == 500 {
		frame := hostedSchema(sent)
		details := obj(frame, "error")
		if closed != 0 || hType(frame) != "error" || integer(frame.Field("status")) != 500 || frame.Field("event_id") != "e" || details.Field("code") != "internal_error" || details.Field("message") != "External lazy-text blob missing: virtual" {
			t.Fatal(closed, sent)
		}
		return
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
