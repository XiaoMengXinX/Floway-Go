package openairesponses

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
)

func TestTurnDumpRetention(t *testing.T) {
	var statuses []int
	services := &common.GatewayWebSocketServices{PersistTurnDump: func(acc *dump.DumpAccumulator, status int, _ pipeline.Headers) {
		if acc == nil {
			t.Fatal("unexpected archive without retention")
		}
		statuses = append(statuses, status)
	}}
	turn := wsTurn{wsSession: &wsSession{services: services}}
	turn.persist(200)
	turn.persist(502)
	turn.dump = new(dump.DumpAccumulator)
	turn.persist(502)
	if len(statuses) != 1 || statuses[0] != 502 {
		t.Fatalf("archived statuses %v", statuses)
	}
}
