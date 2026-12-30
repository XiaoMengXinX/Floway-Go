package common

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dial"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type OutboundWebSocketDispatchTarget struct {
	UpstreamID      string
	UpstreamVersion int64
	Op              core.ProtocolOp
}

type socketEntry struct {
	target     OutboundWebSocketDispatchTarget
	key        string
	generation int64
	connection httpx.WebSocketConn
	state      any
	detached   chan struct{}
	retained   bool
	closeOnce  sync.Once
}

type OutboundWebSocketSlot struct {
	dialer         func(*shared.UpstreamSnapshot) dial.WebSocketDialer
	now            func() time.Time
	mu             sync.Mutex
	cooldown       map[string]time.Time
	active         *socketEntry
	nextGeneration int64
	closed         bool
}

func NewOutboundWebSocketSlot(dialer func(*shared.UpstreamSnapshot) dial.WebSocketDialer, now func() time.Time) *OutboundWebSocketSlot {
	if now == nil {
		now = time.Now
	}
	return &OutboundWebSocketSlot{dialer: dialer, now: now, cooldown: make(map[string]time.Time), nextGeneration: 1}
}

func headersToWireLines(headers pipeline.Headers) []httpx.HeaderLine {
	lines := make([]httpx.HeaderLine, len(headers))
	for i, h := range headers {
		lines[i] = httpx.HeaderLine{Name: h.Name, Value: h.Reveal()}
	}
	return lines
}

func closeConnection(entry *socketEntry, reason error) {
	if entry == nil {
		return
	}
	entry.closeOnce.Do(func() {
		text, regular := reason.(core.CloseReason)
		if reason != nil && !regular {
			entry.connection.Abort(reason)
		} else {
			entry.connection.Close(1000, string(text))
		}
	})
}

// Detach under the lock and perform all socket I/O after releasing it.
func (s *OutboundWebSocketSlot) detach() *socketEntry {
	e := s.active
	if e != nil {
		close(e.detached)
		s.active = nil
	}
	return e
}

func (s *OutboundWebSocketSlot) handle(e *socketEntry, reused bool) core.WebSocketHandle {
	return core.WebSocketHandle{Connection: e.connection, Reused: reused, Discard: func(reason error) {
		s.mu.Lock()
		if s.active == e {
			s.detach()
		} else if !e.retained {
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()
		closeConnection(e, reason)
	}}
}

var errInboundClosed = errors.New("Inbound WebSocket connection is closed")

func (s *OutboundWebSocketSlot) Acquire(ctx context.Context, r core.WebSocketRequest) (core.WebSocketHandle, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return core.WebSocketHandle{}, errInboundClosed
	}
	if e := s.active; e != nil && e.key == r.ConnectionKey && e.connection.IsOpen() {
		s.mu.Unlock()
		return s.handle(e, true), nil
	}
	old := s.detach()
	s.mu.Unlock()
	closeConnection(old, core.CloseReason("switching outbound websocket"))
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return core.WebSocketHandle{}, errInboundClosed
	}
	conn, err := s.dialer(r.Upstream)(ctx, r.URL, dial.WebSocketInit{Headers: headersToWireLines(r.Headers)})
	if err != nil {
		return core.WebSocketHandle{}, err
	}
	e := &socketEntry{target: OutboundWebSocketDispatchTarget{r.Upstream.ID, r.Upstream.Version, r.Op}, key: r.ConnectionKey, connection: conn, detached: make(chan struct{})}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		conn.Close(1000, "inbound websocket closed during dial")
		return core.WebSocketHandle{}, errInboundClosed
	}
	old = s.detach()
	e.generation = s.nextGeneration
	s.nextGeneration++
	s.active = e
	s.mu.Unlock()
	closeConnection(old, core.CloseReason("superseded outbound websocket"))
	go func() {
		select {
		case <-conn.Closed():
			s.mu.Lock()
			if s.active == e {
				s.detach()
			}
			s.mu.Unlock()
		case <-e.detached:
		}
	}()
	return s.handle(e, false), nil
}

func (s *OutboundWebSocketSlot) PeekState(key string) any {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.active; e != nil && e.key == key && e.connection.IsOpen() {
		return e.state
	}
	return nil
}

func (s *OutboundWebSocketSlot) ActiveGeneration(key string) (int64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.active; e != nil && e.key == key && e.connection.IsOpen() {
		return e.generation, true
	}
	return 0, false
}

func (s *OutboundWebSocketSlot) SetState(generation int64, state any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.active; e != nil && e.generation == generation {
		e.state = state
	}
}

func (s *OutboundWebSocketSlot) ClearState(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.active; e != nil && e.key == key {
		e.state = nil
	}
}

func (s *OutboundWebSocketSlot) DiscardActive(key string, reason error) {
	s.mu.Lock()
	var old *socketEntry
	if s.active != nil && s.active.key == key {
		old = s.detach()
	}
	s.mu.Unlock()
	closeConnection(old, reason)
}

func (s *OutboundWebSocketSlot) IsHTTPFallbackCoolingDown(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	until, ok := s.cooldown[key]
	if ok && !s.now().Before(until) {
		delete(s.cooldown, key)
		return false
	}
	return ok
}

func (s *OutboundWebSocketSlot) MarkHTTPFallbackCooldown(key string, duration time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.cooldown[key] = s.now().Add(duration)
	}
}

func (s *OutboundWebSocketSlot) EvictMismatched(target OutboundWebSocketDispatchTarget) error {
	s.mu.Lock()
	var old *socketEntry
	if s.active != nil && s.active.target != target {
		old = s.detach()
	}
	s.mu.Unlock()
	closeConnection(old, core.CloseReason("switching upstream"))
	return nil
}

func (s *OutboundWebSocketSlot) CloseAll() {
	s.mu.Lock()
	s.closed = true
	clear(s.cooldown)
	old := s.detach()
	s.mu.Unlock()
	closeConnection(old, core.CloseReason("inbound websocket closed"))
}

// RetainActive transfers the current generation to its in-flight turn.
func (s *OutboundWebSocketSlot) RetainActive() func() {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.detach()
	if e == nil {
		return nil
	}
	e.retained = true
	return func() { closeConnection(e, core.CloseReason("detached outbound websocket drain finished")) }
}
