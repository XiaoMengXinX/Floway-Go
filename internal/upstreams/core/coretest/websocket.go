package coretest

import (
	"context"
	"errors"
	"io"
	"slices"
	"sync"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

// slot is a core.UpstreamWebSocketService with the behavior of that of the
// gateway.
type slot struct {
	run *run

	mu         sync.Mutex
	active     *connection
	key        string
	state      any
	generation int64
	cooldowns  map[string]float64
}

func (s *slot) Acquire(ctx context.Context, request core.WebSocketRequest) (core.WebSocketHandle, error) {
	s.mu.Lock()
	active, reused := s.active, s.active != nil && s.key == request.ConnectionKey && s.active.IsOpen()
	s.mu.Unlock()
	if !reused {
		s.drop(active, core.CloseReason("switching outbound websocket"))
		var err error
		if active, err = s.run.dial(ctx, request); err != nil {
			return core.WebSocketHandle{}, err
		}
		s.mu.Lock()
		s.generation++
		s.active, s.key, s.state = active, request.ConnectionKey, nil
		s.mu.Unlock()
	}
	s.run.trace("ws.acquired", request.ConnectionKey, reused)
	return core.WebSocketHandle{Connection: active, Reused: reused, Discard: func(reason error) {
		s.run.trace("ws.discard", reason)
		s.drop(active, reason)
	}}, nil
}

func (s *slot) drop(active *connection, reason error) {
	s.mu.Lock()
	if active == nil || s.active != active {
		s.mu.Unlock()
		return
	}
	s.active, s.state, s.key = nil, nil, ""
	s.mu.Unlock()
	var text core.CloseReason
	var thrown *pipeline.Thrown
	switch {
	case errors.As(reason, &text):
	case errors.As(reason, &thrown):
		plain, _ := thrown.Value.(string)
		text = core.CloseReason(plain)
	case reason != nil:
		active.Abort(reason)
		return
	}
	active.Close(httpx.CloseNormal, string(text))
}

// open reports whether the connection has the key and is open.
func (s *slot) open(key string) bool { return s.active != nil && s.key == key && s.active.IsOpen() }

func (s *slot) PeekState(key string) any {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.open(key) {
		return nil
	}
	return s.state
}

func (s *slot) ActiveGeneration(key string) (int64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.generation, s.open(key)
}

func (s *slot) SetState(generation int64, state any) {
	s.run.trace("ws.setState", generation, state)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active != nil && s.generation == generation {
		s.state = state
	}
}

func (s *slot) ClearState(key string) {
	s.run.trace("ws.clearState", key)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.key == key {
		s.state = nil
	}
}

func (s *slot) DiscardActive(key string, reason error) {
	s.run.trace("ws.discardActive", key, reason)
	s.mu.Lock()
	active, current := s.active, s.key == key
	s.mu.Unlock()
	if current {
		s.drop(active, reason)
	}
}

func (s *slot) IsHTTPFallbackCoolingDown(key string) bool {
	until, ok := s.cooldowns[key]
	return ok && s.run.nowMs < until
}

func (s *slot) MarkHTTPFallbackCooldown(key string, duration time.Duration) {
	s.run.trace("ws.cooldown", key, duration.Milliseconds())
	s.cooldowns[key] = s.run.nowMs + float64(duration.Milliseconds())
}

func (r *run) dial(ctx context.Context, request core.WebSocketRequest) (*connection, error) {
	x := r.take("ws", request.URL)
	if x == nil {
		r.t.Errorf("no exchange left for WebSocket %s", request.URL)
		return nil, errNoExchange
	}
	headers := make([]httpx.HeaderLine, len(request.Headers))
	for i, header := range request.Headers {
		headers[i] = httpx.HeaderLine{Name: header.Name, Value: header.Reveal()}
	}
	r.mu.Lock()
	r.requests = append(r.requests, object("transport", "ws", "upstreamId", request.Upstream.ID, "url", request.URL, "headers", headers))
	id := r.connections
	r.connections++
	r.mu.Unlock()
	r.trace("ws.dial", id)
	if x.raw.Field("abort") == true {
		r.abort()
		<-ctx.Done()
		return nil, httpx.AbortReason(ctx)
	}
	if description, ok := x.raw.Object("error"); ok {
		return nil, exchangeError(description)
	}
	if rejection, ok := x.raw.Object("reject"); ok {
		status, _ := jsonx.ReadSafeInteger(rejection.Field("status"))
		err := &httpx.UpgradeRejectedError{Status: int(status), Headers: r.lines(rejection.Field("headers"))}
		err.StatusText, _ = rejection.String("statusText")
		if body, ok := rejection.Get("body"); ok && body != nil {
			err.Body = r.bytes(body)
		}
		return nil, err
	}
	replies, _ := x.raw.Array("replies")
	c := &connection{run: r, id: id, headers: r.lines(x.raw.Field("headers")), replies: replies.Items(), closed: make(chan struct{})}
	c.changed.L = &c.mu
	return c, nil
}

// connection is a prepared WebSocket. It outlives the turn, whose run it gets from
// the slot.
type connection struct {
	run     *run
	id      int
	headers []httpx.HeaderLine

	mu      sync.Mutex
	changed sync.Cond
	replies []any // to the messages still to come
	queue   []any // received but not read
	info    *httpx.CloseInfo
	closed  chan struct{}
}

func (c *connection) ResponseHeaders() []httpx.HeaderLine { return slices.Clone(c.headers) }

func (c *connection) IsOpen() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.info == nil
}

func (c *connection) CloseInfo() (httpx.CloseInfo, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.info == nil {
		return httpx.CloseInfo{}, false
	}
	return *c.info, true
}

func (c *connection) Closed() <-chan struct{} { return c.closed }

// end closes the connection unless it is closed already. The mutex must be held.
func (c *connection) end(info httpx.CloseInfo) bool {
	if c.info != nil {
		return false
	}
	c.info = &info
	close(c.closed)
	c.changed.Broadcast()
	return true
}

func (c *connection) Close(code int, reason string) {
	c.mu.Lock()
	ended := c.end(httpx.CloseInfo{Code: code, Reason: reason, WasClean: true})
	c.mu.Unlock()
	if ended {
		c.run.trace("ws.close", c.id, code, reason)
	}
}

func (c *connection) Abort(reason error) {
	c.mu.Lock()
	ended := c.end(httpx.CloseInfo{Code: httpx.CloseAbnormal})
	c.mu.Unlock()
	if ended {
		c.run.trace("ws.abort", c.id, reason)
	}
}

func (c *connection) CancelRead(error) { c.Close(httpx.CloseNormal, "") }

func (c *connection) Read(ctx context.Context) (httpx.Message, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for len(c.queue) == 0 && c.info == nil {
		c.changed.Wait()
	}
	if c.info != nil {
		return httpx.Message{}, io.EOF
	}
	next := c.queue[0]
	c.queue = c.queue[1:]
	if text, ok := next.(string); ok {
		return httpx.Message{Text: text}, nil
	}
	element := next.(*jsonx.Object)
	if data, ok := element.Get("binary"); ok {
		return httpx.Message{Binary: true, Data: c.run.bytes(data)}, nil
	}
	if info, ok := element.Object("close"); ok {
		code, _ := jsonx.ReadSafeInteger(info.Field("code"))
		reason, _ := info.String("reason")
		clean, _ := info.Bool("wasClean")
		c.end(httpx.CloseInfo{Code: int(code), Reason: reason, WasClean: clean})
		return httpx.Message{}, io.EOF
	}
	if err, ok := element.Get("error"); ok {
		c.end(httpx.CloseInfo{Code: httpx.CloseAbnormal})
		return httpx.Message{}, exchangeError(err)
	}
	if element.Field("abort") == true {
		c.mu.Unlock()
		c.run.abort()
		<-c.closed
		c.mu.Lock()
		return httpx.Message{}, io.EOF
	}
	text, ok := c.run.decode(next).(string)
	if !ok {
		c.run.t.Fatalf("unknown message %s", render(next))
	}
	return httpx.Message{Text: text}, nil
}

func (c *connection) SendText(ctx context.Context, text string) error {
	return c.SendTextStream(ctx, httpx.TextBody(text).Open)
}

func (c *connection) SendTextStream(ctx context.Context, open func(context.Context) (io.ReadCloser, error)) error {
	c.mu.Lock()
	if c.info != nil {
		c.mu.Unlock()
		return httpx.ErrWebSocketClosed
	}
	var reply any = jsonx.NewArray()
	if len(c.replies) > 0 {
		reply, c.replies = c.replies[0], c.replies[1:]
	}
	c.mu.Unlock()
	if special, ok := reply.(*jsonx.Object); ok {
		if err, ok := special.Get("failSend"); ok {
			c.run.trace("ws.sendFailed", c.id)
			return exchangeError(err)
		}
		c.run.abort()
		<-ctx.Done()
		return httpx.AbortReason(ctx)
	}
	body, err := open(ctx)
	if err == nil {
		var text []byte
		text, err = io.ReadAll(body)
		body.Close()
		if err == nil {
			c.run.trace("ws.send", c.id, string(text))
			c.mu.Lock()
			defer c.mu.Unlock()
			c.queue = append(c.queue, reply.(*jsonx.Array).Items()...)
			c.changed.Broadcast()
			return nil
		}
	}
	c.run.trace("ws.sendFailed", c.id)
	return err
}

func (c *connection) SendBinary(context.Context, []byte) error {
	return errors.New("binary messages are not part of scenarios")
}
