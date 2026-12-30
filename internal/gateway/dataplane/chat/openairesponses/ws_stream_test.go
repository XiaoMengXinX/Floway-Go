package openairesponses

import (
	"context"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	c "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

// An asynchronous ACK can arrive while a terminal is waiting on upstream metering.
func TestInterruptAckBetweenTerminalAndEOF(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		host := p.NewHost(t.Context(), p.HostOptions{})
		defer func() { mustOK(t, host.Close()) }()
		terminal, eof := make(chan struct{}), make(chan struct{})
		stream, err := p.NewStream(&host.Scope, p.StreamOptions{}, func(ctx context.Context, _ *p.Scope, yield p.Yield[*j.Object]) error {
			select {
			case <-ctx.Done():
				return nil
			case <-terminal:
			}
			yield.Ok(j.NewObject(j.M("type", "response.completed"), j.M("response", j.NewObject(j.M("output", j.NewArray())))))
			select {
			case <-ctx.Done():
			case <-eof:
			}
			return nil
		})
		mustOK(t, err)
		reader, err := stream.Open(host)
		mustOK(t, err)
		defer func() { mustOK(t, reader.Discard()) }()
		var sent []string
		ws := c.WebSocketSessionContext{Scope: &p.StageScope{Scope: host.Scope}, Emit: func(m httpx.Message) bool {
			value, err := j.Parse(c.WebSocketMessageText(m))
			if err != nil {
				t.Error(err)
				return false
			}
			sent = append(sent, str(asObj(value), "type"))
			return true
		}}
		active := &activeTurn{id: "resp_test", created: true, interrupts: make(chan *string)}
		turn := &wsTurn{wsSession: &wsSession{ws: ws}, activeTurn: active, host: host, reader: reader, committer: newCommitter(&stateStore{}, active.id)}
		callbacks := make(chan core.InterruptCallbacks, 1)
		defer turn.controller.Register(func(cb core.InterruptCallbacks) { callbacks <- cb })()
		d := &delivery{wsTurn: turn}
		d.control.init(d)
		done := make(chan error, 1)
		go func() { done <- d.consume() }()
		active.interrupts <- nil
		cb := <-callbacks
		close(terminal)
		synctest.Wait()
		go cb.OnAccepted()
		synctest.Wait()
		if len(sent) != 0 {
			t.Errorf("sent before EOF: %v", sent)
		}
		close(eof)
		mustOK(t, <-done)
		if !slices.Equal(sent, []string{"response.interrupt.accepted", "response.completed"}) {
			t.Errorf("unexpected frames: %v", sent)
		}
	})
}

func TestWSObserveOutputIndexHandling(t *testing.T) {
	host := p.NewHost(t.Context(), p.HostOptions{})
	defer func() { mustOK(t, host.Close()) }()
	ws := c.WebSocketSessionContext{Scope: &p.StageScope{Scope: host.Scope}, Emit: func(httpx.Message) bool { return true }}
	turn := &wsTurn{wsSession: &wsSession{ws: ws}, activeTurn: &activeTurn{id: "resp_test", interrupts: make(chan *string)}, committer: newCommitter(&stateStore{}, "resp_test")}
	d := &delivery{wsTurn: turn, pending: map[int64]string{}, done: map[int64]*j.Object{}}
	if err := d.observe(hostedSchema(`{"type":"response.output_item.added","item":{"type":"reasoning","id":"item_0"}}`)); err != nil {
		t.Fatal(err)
	}
	if len(d.pending) != 0 {
		t.Fatalf("pending without index = %#v", d.pending)
	}
	if err := d.observe(hostedSchema(`{"type":"response.output_item.added","output_index":2,"item":{"type":"reasoning","id":"item_2"}}`)); err != nil {
		t.Fatal(err)
	}
	if d.pending[2] != "item_2" || len(d.pending) != 1 {
		t.Fatalf("pending after valid added = %#v", d.pending)
	}
	if err := d.observe(hostedSchema(`{"type":"response.output_item.interrupted"}`)); err != nil {
		t.Fatal(err)
	}
	if d.pending[2] != "item_2" || len(d.pending) != 1 {
		t.Fatalf("interrupted without index changed pending = %#v", d.pending)
	}
	if err := d.observe(hostedSchema(`{"type":"response.output_item.interrupted","output_index":2}`)); err != nil {
		t.Fatal(err)
	}
	if len(d.pending) != 0 {
		t.Fatalf("pending after interrupted = %#v", d.pending)
	}
	for _, event := range []string{
		`{"type":"response.output_item.done","item":{"type":"reasoning","id":"item_2"}}`,
		`{"type":"response.output_item.done","output_index":-1,"item":{"type":"reasoning","id":"item_2"}}`,
		`{"type":"response.output_item.done","output_index":1.5,"item":{"type":"reasoning","id":"item_2"}}`,
	} {
		err := d.observe(hostedSchema(event))
		if err == nil || !strings.Contains(err.Error(), "OpenAI Responses output_index must be a non-negative safe integer") {
			t.Errorf("%s: error = %v", event, err)
		}
	}
}
