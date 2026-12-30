package common_test

import (
	"context"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dial"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func TestRetainedSocketGeneration(t *testing.T) {
	slot := common.NewOutboundWebSocketSlot(func(*shared.UpstreamSnapshot) dial.WebSocketDialer {
		return func(context.Context, string, dial.WebSocketInit) (httpx.WebSocketConn, error) {
			return &testSocket{done: make(chan struct{})}, nil
		}
	}, nil)
	req := core.WebSocketRequest{Upstream: &shared.UpstreamSnapshot{ID: "id"}, ConnectionKey: "key"}
	first, err := slot.Acquire(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	finish := slot.RetainActive()
	if finish == nil || slot.RetainActive() != nil {
		t.Fatal("socket custody")
	}
	second, err := slot.Acquire(t.Context(), req)
	if err != nil || second.Reused {
		t.Fatal(err)
	}
	first.Discard(nil)
	first.Discard(nil)
	finish()
	if first.Connection.IsOpen() || !second.Connection.IsOpen() {
		t.Fatal("wrong generation closed")
	}
	finish = slot.RetainActive()
	slot.CloseAll()
	if !second.Connection.IsOpen() {
		t.Fatal("retained socket closed before drain")
	}
	finish()
	second.Discard(nil)
	if got := second.Connection.(*testSocket).reason; got != "1000 detached outbound websocket drain finished" {
		t.Fatalf("retained socket closed with %q", got)
	}
	if second.Connection.IsOpen() {
		t.Fatal("socket still open")
	}
}
