//go:build integration

package httpx

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// Bound reads too, since TCP can coalesce any number of peer writes.
type fragmentedTCPConn struct {
	net.Conn
	rng *rand.Rand
}

func (c *fragmentedTCPConn) Read(p []byte) (int, error) {
	return c.Conn.Read(p[:min(len(p), 1+c.rng.IntN(7))])
}

func tcpWebSocket(t *testing.T, ctx context.Context, handle http.HandlerFunc) (*WebSocket, error) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.RequestURI != "/ws" || r.Proto != "HTTP/1.1" ||
			r.Host != r.Context().Value(http.LocalAddrContextKey).(net.Addr).String() ||
			r.Header.Get("Connection") != "Upgrade" || r.Header.Get("Upgrade") != "websocket" ||
			r.Header.Get("Sec-WebSocket-Version") != "13" || r.Header.Get("Sec-WebSocket-Key") != "AAECAwQFBgcICQoLDA0ODw==" {
			t.Errorf("unexpected upgrade request: %s %s %s %s %v", r.Method, r.RequestURI, r.Proto, r.Host, r.Header)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		handle(w, r)
	}))
	t.Cleanup(server.Close)
	addr := server.Listener.Addr().String()
	local, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	stream := NewConnStream(ctx, &fragmentedTCPConn{local, rand.New(rand.NewPCG(1, 7))})
	t.Cleanup(func() { stream.Close() })
	return ConnectWebSocket(ctx, stream, &UpgradeRequest{Host: addr, Path: "/ws", Rand: &sequence{}})
}

type tcpWSPeer struct {
	net.Conn
	rng *rand.Rand
}

func (p *tcpWSPeer) send(wire []byte) error {
	for len(wire) > 0 {
		n := min(len(wire), 1+p.rng.IntN(7))
		if _, err := p.Write(wire[:n]); err != nil {
			return err
		}
		wire = wire[n:]
	}
	return nil
}

// Check the shortest masked encoding, then return the actual unmasked wire for echo.
func (p *tcpWSPeer) expect(t *testing.T, first byte, want []byte) []byte {
	t.Helper()
	header := []byte{first}
	switch n := len(want); {
	case n <= 125:
		header = append(header, 0x80|byte(n))
	case n <= 65535:
		header = binary.BigEndian.AppendUint16(append(header, 0xfe), uint16(n))
	default:
		header = binary.BigEndian.AppendUint64(append(header, 0xff), uint64(n))
	}
	wire := make([]byte, len(header)+len(want))
	if _, err := io.ReadFull(p, wire[:len(header)]); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(wire[:len(header)], header) {
		t.Fatalf("frame header %x, want %x", wire[:len(header)], header)
	}
	var mask [4]byte
	if _, err := io.ReadFull(p, mask[:]); err != nil {
		t.Fatal(err)
	}
	payload := wire[len(header):]
	if _, err := io.ReadFull(p, payload); err != nil {
		t.Fatal(err)
	}
	for i := range payload {
		payload[i] ^= mask[i%4]
	}
	if !bytes.Equal(payload, want) {
		t.Fatalf("frame %x: wrong payload (%d bytes)", first, len(payload))
	}
	wire[1] &= 0x7f
	return wire
}

// Signal when send evaluates its wait for the message turn.
type tcpSendContext struct {
	context.Context
	once    sync.Once
	waiting chan struct{}
}

func (c *tcpSendContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}

func TestWebSocketTCPFragmentedEcho(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	peers := make(chan *tcpWSPeer, 1)
	conn, err := tcpWebSocket(t, ctx, func(w http.ResponseWriter, _ *http.Request) {
		remote, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		t.Cleanup(func() { remote.Close() })
		deadline, _ := ctx.Deadline()
		if err := remote.SetDeadline(deadline); err != nil {
			remote.Close()
			t.Error(err)
			return
		}
		peer := &tcpWSPeer{remote, rand.New(rand.NewPCG(7, 1))}
		if err := peer.send([]byte(acceptedHead)); err != nil {
			remote.Close()
			t.Error(err)
			return
		}
		peers <- peer
	})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Abort(nil)
	var peer *tcpWSPeer
	select {
	case peer = <-peers:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	const boundary = 256 << 10
	prefix := strings.Repeat("界", (boundary-1)/3)
	body := BytesBody(prefix + "🦊尾")
	middle := prefix + "🦊中"
	source, feed := io.Pipe()
	defer context.AfterFunc(ctx, func() { feed.CloseWithError(ctx.Err()) })()
	defer feed.Close()
	done := make(chan error, 3)
	go func() {
		done <- conn.SendTextStream(ctx, func(context.Context) (io.ReadCloser, error) { return source, nil })
	}()
	for _, chunk := range [][]byte{body[:1], body[1:701], body[701 : boundary-2], body[boundary-2 : boundary+1]} {
		if _, err := feed.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	echo := func(first byte, want []byte) {
		t.Helper()
		if err := peer.send(peer.expect(t, first, want)); err != nil {
			t.Fatal(err)
		}
	}
	echo(opText, body[:boundary])
	queue := func(send func(context.Context) error) {
		t.Helper()
		wait := &tcpSendContext{Context: ctx, waiting: make(chan struct{})}
		go func() { done <- send(wait) }()
		select {
		case <-wait.waiting:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	queue(func(ctx context.Context) error { return conn.SendText(ctx, middle) })
	queue(func(ctx context.Context) error { return conn.SendTextStream(ctx, body.Open) })

	if err := conn.writeFrame(opPing, []byte("client"), true); err != nil {
		t.Fatal(err)
	}
	pong := peer.expect(t, 0x80|opPing, []byte("client"))
	pong[0] = 0x80 | opPong
	if err := peer.send(bytes.Join([][]byte{pong, serverFrame(opPing, "one"), serverFrame(opPing, "two")}, nil)); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"one", "two"} {
		peer.expect(t, 0x80|opPong, []byte(value))
	}
	if _, err := feed.Write(body[boundary+1:]); err != nil {
		t.Fatal(err)
	}
	feed.Close()
	for i, want := range []string{string(body), middle, string(body)} {
		split := boundary
		if i == 1 {
			split = len(prefix)
		}
		if i > 0 {
			echo(opText, []byte(want[:split]))
		}
		echo(0x80|opContinuation, []byte(want[split:]))
		msg, err := conn.Read(ctx)
		if err != nil || msg.Binary || msg.Text != want {
			t.Fatalf("echo %d: binary=%t length=%d err=%v", i, msg.Binary, len(msg.Text), err)
		}
	}
	for range 3 {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	data := make([]byte, 65536)
	for i := range data {
		data[i] = byte(i)
	}
	for _, n := range []int{0, 125, 126, 65535, 65536} {
		if err := conn.SendBinary(ctx, data[:n]); err != nil {
			t.Fatal(err)
		}
		echo(0x80|opBinary, data[:n])
		msg, err := conn.Read(ctx)
		if err != nil || !msg.Binary || !bytes.Equal(msg.Data, data[:n]) {
			t.Fatalf("binary echo %d: binary=%t length=%d err=%v", n, msg.Binary, len(msg.Data), err)
		}
	}
	conn.Close(CloseNormal, "done")
	peer.expect(t, 0x80|opClose, []byte("\x03\xe8done"))
	select {
	case <-conn.Closed():
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if info, ok := conn.CloseInfo(); !ok || info != (CloseInfo{CloseNormal, "done", true}) {
		t.Fatalf("close: %+v", info)
	}
	if _, err := conn.Read(ctx); err != io.EOF {
		t.Fatalf("after close: %v", err)
	}
}

func TestWebSocketTCPFragmentedRejection(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	const body = `{"error":"请求过多"}`
	_, err := tcpWebSocket(t, ctx, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", "3")
		w.WriteHeader(http.StatusTooManyRequests)
		w.(http.Flusher).Flush()
		io.WriteString(w, body)
	})
	var rejected *UpgradeRejectedError
	if !errors.As(err, &rejected) {
		t.Fatalf("upgrade: %v", err)
	}
	headers := make(http.Header)
	for _, h := range rejected.Headers {
		headers.Add(h.Name, h.Value)
	}
	if rejected.Status != 429 || rejected.StatusText != "Too Many Requests" || headers.Get("Retry-After") != "3" ||
		headers.Get("Content-Type") != "application/json" || headers.Get("Transfer-Encoding") != "chunked" || string(rejected.Body) != body {
		t.Fatalf("got %d %q, headers %v, body %q", rejected.Status, rejected.StatusText, headers, rejected.Body)
	}
}
