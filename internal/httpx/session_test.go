package httpx

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing/synctest"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

// acceptedHead answers a handshake whose key comes from sequence.
const acceptedHead = "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n" +
	"Sec-WebSocket-Accept: Bz3qJYTGdOe8gUSpLosEdiLKDrk=\r\n\r\n"

func messageValue(message Message) *jsonx.Object {
	if message.Binary {
		return jsonx.NewObject(jsonx.M("kind", "binary"), jsonx.M("bytes", append([]byte{}, message.Data...)))
	}
	return jsonx.NewObject(jsonx.M("kind", "text"), jsonx.M("text", message.Text))
}

// script performs the operations of a session vector one after another, waiting
// after each until nothing happens any more.
type script struct {
	c       *testvec.Case
	pending []func()
}

type opOutcome struct {
	value any // of "ok"
	err   error
}

// run starts op and compares its outcome with "results". An operation that does
// not finish at once is compared at the end.
func (s *script) run(index int, op func() (any, error)) {
	results, _ := s.c.Raw.Array("results")
	want, _ := results.At(index).(*jsonx.Object)
	done := make(chan opOutcome, 1)
	go func() {
		value, err := op()
		done <- opOutcome{value, err}
	}()
	synctest.Wait()
	check := func(want *jsonx.Object) {
		select {
		case outcome := <-done:
			if raw, failed := want.Get("error"); failed {
				checkErrorObject(s.c, "result", raw, outcome.err)
			} else if outcome.err != nil {
				s.c.Errorf("operation %d: unexpected error %v", index, outcome.err)
			} else {
				s.c.Diff("result", want.Field("ok"), outcome.value)
			}
		default:
			s.c.Errorf("operation %d did not finish", index)
		}
	}
	if later, ok := want.Object("later"); ok {
		if len(done) > 0 {
			s.c.Errorf("operation %d finished early", index)
		}
		s.pending = append(s.pending, func() { check(later) })
		return
	}
	check(want)
}

func (s *script) finish() {
	for _, check := range s.pending {
		check()
	}
}

func (s *script) checkState(label string, want any, conn WebSocketConn) {
	var info any
	if closed, ok := conn.CloseInfo(); ok {
		info = jsonx.NewObject(jsonx.M("code", testvec.Normalize(closed.Code)), jsonx.M("reason", closed.Reason), jsonx.M("wasClean", closed.WasClean))
	}
	s.c.Diff(label, want, jsonx.NewObject(jsonx.M("isOpen", conn.IsOpen()), jsonx.M("closeInfo", info)))
}

// textOf expands {text, count, tail}.
func textOf(value any) string {
	if repeated, ok := value.(*jsonx.Object); ok {
		text, _ := repeated.String("text")
		count, _ := jsonx.ReadSafeInteger(repeated.Field("count"))
		tail, _ := repeated.String("tail")
		return strings.Repeat(text, int(count)) + tail
	}
	return value.(string)
}

func reasonOf(value any) (reason error, text string) {
	switch value := value.(type) {
	case string:
		return nil, value
	case *jsonx.Object:
		message, _ := value.String("error")
		return errors.New(message), message
	}
	return nil, ""
}

// connOp returns an operation on a message connection, or nil for others.
func connOp(c *testvec.Case, conn WebSocketConn, name string, args []any) func() (any, error) {
	ctx := context.Background()
	arg := func(i int) any {
		if i < len(args) {
			return args[i]
		}
		return nil
	}
	switch name {
	case "read":
		return func() (any, error) {
			message, err := conn.Read(ctx)
			if err == io.EOF {
				return jsonx.NewObject(jsonx.M("done", true)), nil
			}
			return jsonx.NewObject(jsonx.M("value", messageValue(message))), err
		}
	case "sendText":
		return func() (any, error) { return nil, conn.SendText(ctx, textOf(arg(0))) }
	case "sendBinary":
		data, ok := arg(0).([]byte)
		if !ok {
			data = byteArray(arg(0))
		}
		return func() (any, error) { return nil, conn.SendBinary(ctx, data) }
	case "sendTextStream":
		var chunks [][]byte
		for _, item := range arg(0).(*jsonx.Array).Items() {
			switch item := item.(type) {
			case []byte:
				chunks = append(chunks, item)
			case string:
				chunks = append(chunks, []byte(item))
			default:
				chunks = append(chunks, byteArray(item))
			}
		}
		source := newFakeSource(0, chunks, nil)
		if message, ok := arg(1).(string); ok {
			source.err = errors.New(message)
		}
		return func() (any, error) {
			err := conn.SendTextStream(ctx, source.Open)
			if !source.isClosed() {
				c.Error("the text source was not closed")
			}
			return nil, err
		}
	case "close":
		code, reason := CloseNormal, ""
		if n, ok := jsonx.ReadSafeInteger(arg(0)); ok {
			code = int(n)
		}
		if text, ok := arg(1).(string); ok {
			reason = text
		}
		return func() (any, error) { conn.Close(code, reason); return nil, nil }
	case "abort":
		reason, text := reasonOf(arg(0))
		if reason == nil && text != "" {
			reason = errors.New(text)
		}
		return func() (any, error) { conn.Abort(reason); return nil, nil }
	case "cancelRead":
		reason, _ := reasonOf(arg(0))
		return func() (any, error) { conn.CancelRead(reason); return nil, nil }
	}
	return nil
}

func byteArray(value any) []byte {
	var data []byte
	for _, item := range value.(*jsonx.Array).Items() {
		n, _ := jsonx.ReadSafeInteger(item)
		data = append(data, byte(n))
	}
	return data
}

// tunnelOp is connOp for a byte stream.
func tunnelOp(tunnel DuplexStream, name string, args []any) func() (any, error) {
	switch name {
	case "read":
		return func() (any, error) {
			buf := make([]byte, 1<<20)
			n, err := tunnel.Read(buf)
			if err == io.EOF {
				return jsonx.NewObject(jsonx.M("done", true)), nil
			}
			return jsonx.NewObject(jsonx.M("value", buf[:n])), err
		}
	case "write":
		return func() (any, error) {
			_, err := tunnel.Write(args[0].([]byte))
			return nil, err
		}
	case "closeWrite":
		return func() (any, error) { tunnel.CloseWrite(); return nil, nil }
	case "abortWrite":
		reason, text := reasonOf(args[0])
		if reason == nil {
			reason = StringReason(text)
		}
		return func() (any, error) { tunnel.AbortWrite(reason); return nil, nil }
	case "cancelRead":
		reason, _ := reasonOf(args[0])
		return func() (any, error) { tunnel.CancelRead(reason); return nil, nil }
	}
	return nil
}

// ops calls do for every operation of the vector, then waits.
func (s *script) ops(do func(index int, name string, args []any)) {
	ops, _ := s.c.Raw.Array("ops")
	for i, raw := range ops.All() {
		op := s.c.Decode(raw).(*jsonx.Array).Items()
		do(i, op[0].(string), op[1:])
		synctest.Wait()
	}
}

func testSession(c *testvec.Case) {
	head := slices.Concat(append([][]byte{[]byte(acceptedHead)}, chunksOf(c, c.Field("inHead"))...)...)
	stream := newFakeStream([][]byte{head}, nil)
	defer synctest.Wait()
	defer stream.release()
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)

	request := &UpgradeRequest{Host: "h", Path: "/ws", Rand: &sequence{}}
	var conn *WebSocket
	var tunnel DuplexStream
	var err error
	if c.Raw.Field("symbol") == "wsConnectOnStream" {
		conn, err = ConnectWebSocket(ctx, stream, request)
	} else {
		tunnel, err = UpgradeToFrames(ctx, stream, request)
	}
	if err != nil {
		c.Fatal(err)
	}
	synctest.Wait()

	s := &script{c: c}
	s.ops(func(index int, name string, args []any) {
		switch name {
		case "server":
			stream.push(args[0].([]byte), nil)
			return
		case "serverEof":
			stream.push(nil, io.EOF)
			return
		case "serverError":
			stream.push(nil, errors.New(args[0].(string)))
			return
		case "abortSignal":
			cancel(errClientGone())
			return
		case "failWrites":
			stream.mu.Lock()
			stream.failWriteAt, stream.failWith = stream.writeStarts, errors.New("write failed")
			stream.mu.Unlock()
			return
		case "state":
			results, _ := c.Raw.Array("results")
			s.checkState("state", results.At(index), conn)
			return
		}
		op := func() (any, error) { return nil, errors.New("unknown operation " + name) }
		if conn != nil {
			op = connOp(c, conn, name, args)
		} else {
			op = tunnelOp(tunnel, name, args)
		}
		s.run(index, op)
	})
	s.finish()
	writes, transport := stream.snapshot()
	c.Diff("clientBytes", c.Raw.Field("clientBytes"), append([]byte{}, slices.Concat(writes[1:]...)...))
	want, _ := c.Raw.Object("transport")
	transport.check(c, want)
	if conn != nil {
		s.checkState("final", c.Raw.Field("final"), conn)
		select {
		case <-conn.Closed():
			if conn.IsOpen() {
				c.Error("closed while open")
			}
		default:
			if !conn.IsOpen() {
				c.Error("not closed after the end")
			}
		}
	}
}

// fakeNativeSocket is a runtime's WebSocket.
type fakeNativeSocket struct {
	accepted bool
	notOpen  bool
	events   *NativeWebSocketEvents
	calls    []any
}

func (s *fakeNativeSocket) Accept()      { s.accepted = true }
func (s *fakeNativeSocket) IsOpen() bool { return !s.notOpen }

func (s *fakeNativeSocket) Listen(events NativeWebSocketEvents) func() {
	s.events = &events
	return func() { s.events = nil }
}

func (s *fakeNativeSocket) Send(message Message) error {
	if message.Binary {
		s.calls = append(s.calls, []any{"send", message.Data})
	} else {
		s.calls = append(s.calls, []any{"send", message.Text})
	}
	return nil
}

func (s *fakeNativeSocket) Close(code int, reason string) error {
	s.calls = append(s.calls, []any{"close", code, reason})
	return errors.New("refused")
}

func testNativeSession(c *testvec.Case) {
	socket := &fakeNativeSocket{calls: []any{}}
	conn := wrapNativeWebSocket(socket, nil)
	s := &script{c: c}
	s.ops(func(index int, name string, args []any) {
		switch name {
		case "readyState":
			socket.notOpen = true
		case "state":
			results, _ := c.Raw.Array("results")
			s.checkState("state", results.At(index), conn)
		case "emit":
			event := args[1].(*jsonx.Object)
			switch args[0] {
			case "message":
				socket.events.Message(event.Field("data"))
			case "close":
				code, _ := jsonx.ReadSafeInteger(event.Field("code"))
				reason, _ := event.String("reason")
				socket.events.Close(CloseInfo{int(code), reason, event.Field("wasClean") == true})
			case "error":
				err, _ := reasonOf(event)
				if _, ok := event.Get("error"); !ok {
					err = nil
				}
				socket.events.Error(err)
			}
		default:
			s.run(index, connOp(c, conn, name, args))
		}
	})
	s.finish()
	c.Diff("nativeCalls", c.Raw.Field("nativeCalls"), socket.calls)
	s.checkState("final", c.Raw.Field("final"), conn)
	listeners := 0
	if socket.events != nil {
		listeners = 3
	}
	c.Diff("listeners", c.Raw.Field("listeners"), listeners)
}

func testConnectViaFetch(c *testvec.Case) {
	init := testvec.Arg[*jsonx.Object](c, 1)
	var subprotocols []string
	if names, ok := init.Array("subprotocols"); ok {
		for _, name := range names.Items() {
			subprotocols = append(subprotocols, name.(string))
		}
	}
	socket := &fakeNativeSocket{}
	var called any
	fetch := func(_ context.Context, url string, init FetchInit) (*UpgradeResponse, error) {
		called = jsonx.NewObject(jsonx.M("url", url), jsonx.M("method", init.Method), jsonx.M("headers", testvec.Normalize(pairsOf(init.Headers))))
		description := testvec.Field[*jsonx.Object](c, "response")
		status, _ := jsonx.ReadSafeInteger(description.Field("status"))
		response := &UpgradeResponse{Response: &Response{Status: int(status), Headers: NewHeaders(linesOf(description.Field("headers")))}}
		response.StatusText, _ = description.String("statusText")
		if body, ok := description.Field("body").([]byte); ok {
			response.Body = newFakeSource(0, [][]byte{body}, nil)
		}
		if description.Field("socket") == true {
			response.Socket = socket
		}
		return response, nil
	}
	conn, err := ConnectWebSocketViaFetch(context.Background(), fetch, testvec.Arg[string](c, 0), linesOf(init.Field("headers")), subprotocols)
	result := jsonx.NewObject()
	if err == nil {
		result.Set("responseHeaders", testvec.Normalize(pairsOf(conn.ResponseHeaders())))
	}
	c.Check(result, rejectionFields(err))
	if want, ok := c.Raw.Object("fetch"); ok && want.Field("accepted") == true {
		called.(*jsonx.Object).Set("accepted", socket.accepted)
	}
	c.Diff("fetch", c.Raw.Field("fetch"), called)
}
