package httpx

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// connect opens a WebSocket over stream, which must hold nothing yet.
func connect(t *testing.T, stream *fakeStream) *WebSocket {
	t.Helper()
	stream.push([]byte(acceptedHead), nil)
	conn, err := ConnectWebSocket(context.Background(), stream, &UpgradeRequest{Host: "h", Path: "/", Rand: &sequence{}})
	if err != nil {
		t.Fatal(err)
	}
	return conn
}

func openTunnel(t *testing.T, ctx context.Context, stream *fakeStream) DuplexStream {
	t.Helper()
	stream.push([]byte(acceptedHead), nil)
	tunnel, err := UpgradeToFrames(ctx, stream, &UpgradeRequest{Host: "h", Path: "/", Rand: &sequence{}})
	if err != nil {
		t.Fatal(err)
	}
	return tunnel
}

func serverFrame(opcode byte, payload string) []byte {
	frame := []byte{0x80 | opcode}
	if len(payload) <= maxShortLength {
		frame = append(frame, byte(len(payload)))
	} else {
		frame = binary.BigEndian.AppendUint64(append(frame, 127), uint64(len(payload)))
	}
	return append(frame, payload...)
}

// clientFrames decodes everything written after the handshake as
// "opcode:payload", with a "+" after a fragment that others follow.
func clientFrames(t *testing.T, stream *fakeStream) []string {
	t.Helper()
	writes, _ := stream.snapshot()
	var frames []string
	data := bytes.Join(writes[1:], nil)
	for len(data) > 0 {
		header, ok, err := parseFrameHeader(data)
		if !ok || err != nil || !header.masked {
			t.Fatalf("bad client frame %x: %v", data[:min(len(data), 16)], err)
		}
		mask := data[header.size : header.size+4]
		payload := bytes.Clone(data[header.size+4:][:header.length])
		data = data[int64(header.size)+4+header.length:]
		for i := range payload {
			payload[i] ^= mask[i%4]
		}
		text := string(payload)
		if len(text) > 20 {
			text = fmt.Sprintf("%s*%d", text[:1], len(text))
		}
		if !header.fin {
			text += "+"
		}
		frames = append(frames, fmt.Sprintf("%x:%s", header.opcode, text))
	}
	return frames
}

func wantFrames(t *testing.T, stream *fakeStream, want ...string) {
	t.Helper()
	if got := clientFrames(t, stream); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got frames %q, want %q", got, want)
	}
}

func TestWebSocketSendCancellation(t *testing.T) {
	stop := errors.New("stop")
	const large = outboundFragmentBytes
	t.Run("before the message", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			stream := newFakeStream(nil, nil)
			conn := connect(t, stream)
			ctx, cancel := context.WithCancelCause(context.Background())
			cancel(stop)
			if err := conn.SendText(ctx, "x"); err != stop {
				t.Errorf("got %v", err)
			}
			if err := conn.SendText(context.Background(), "y"); err != nil || !conn.IsOpen() {
				t.Errorf("the connection was not kept: %v", err)
			}
			wantFrames(t, stream, "1:y")
			conn.Close(CloseNormal, "")
		})
	})
	t.Run("while queued", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			stream := newFakeStream(nil, nil)
			conn := connect(t, stream)
			source := newFakeSource(0, nil, nil)
			source.block = true
			first := make(chan error, 1)
			firstCtx, cancelFirst := context.WithCancelCause(context.Background())
			go func() { first <- conn.SendTextStream(firstCtx, source.Open) }()
			synctest.Wait()
			ctx, cancel := context.WithCancelCause(context.Background())
			second := make(chan error, 1)
			go func() { second <- conn.SendText(ctx, "second") }()
			third := make(chan error, 1)
			synctest.Wait()
			go func() { third <- conn.SendText(context.Background(), "third") }()
			synctest.Wait()
			cancel(stop)
			if err := <-second; err != stop {
				t.Errorf("second: %v", err)
			}
			cancelFirst(stop)
			if err := <-first; err != stop || !source.isClosed() {
				t.Errorf("first: %v", err)
			}
			if err := <-third; err != nil {
				t.Errorf("third: %v", err)
			}
			wantFrames(t, stream, "1:third")
			conn.Close(CloseNormal, "")
		})
	})
	t.Run("inside of a message", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			stream := newFakeStream(nil, nil)
			conn := connect(t, stream)
			source := newFakeSource(0, [][]byte{bytes.Repeat([]byte("a"), large+1)}, nil)
			source.block = true
			ctx, cancel := context.WithCancelCause(context.Background())
			time.AfterFunc(time.Second, func() { cancel(stop) })
			if err := conn.SendTextStream(ctx, source.Open); err != stop {
				t.Errorf("got %v", err)
			}
			info, _ := conn.CloseInfo()
			if info != (CloseInfo{CloseInternalError, "stop", false}) {
				t.Errorf("got %+v", info)
			}
			wantFrames(t, stream, fmt.Sprintf("1:a*%d+", large))
		})
	})
	t.Run("connection closed under a stream", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			conn := connect(t, newFakeStream(nil, nil))
			source := newFakeSource(0, nil, nil)
			source.block = true
			time.AfterFunc(time.Second, func() { conn.Close(CloseNormal, "") })
			if err := conn.SendTextStream(context.Background(), source.Open); err != ErrWebSocketClosed {
				t.Errorf("got %v", err)
			}
		})
	})
}

func TestWebSocketControlFramesInsideOfAMessage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stream := newFakeStream(nil, nil)
		conn := connect(t, stream)
		source := newFakeSource(0, [][]byte{bytes.Repeat([]byte("a"), outboundFragmentBytes+1)}, nil)
		source.block = true
		sent := make(chan error, 1)
		go func() { sent <- conn.SendTextStream(context.Background(), source.Open) }()
		synctest.Wait()
		stream.push(serverFrame(opPing, "p"), nil)
		synctest.Wait()
		conn.Close(4000, "bye")
		if err := <-sent; err != ErrWebSocketClosed {
			t.Errorf("got %v", err)
		}
		wantFrames(t, stream, fmt.Sprintf("1:a*%d+", outboundFragmentBytes), "a:p", "8:\x0f\xa0bye")
	})
}

// TestWebSocketAbortInterruptsWrites runs in real time: the close frame waits
// for a mutex, which synctest does not take for idleness.
func TestWebSocketAbortInterruptsWrites(t *testing.T) {
	t.Parallel()
	stream := newFakeStream(nil, nil)
	conn := connect(t, stream)
	stream.mu.Lock()
	stream.hangWrites = true
	stream.mu.Unlock()
	sent, closed := make(chan error, 1), make(chan struct{})
	go func() { sent <- conn.SendBinary(context.Background(), []byte("x")) }()
	for {
		if writes, _ := stream.snapshot(); len(writes) == 2 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	go func() { conn.Close(CloseNormal, ""); close(closed) }()
	<-conn.closing.Done()
	if !conn.IsOpen() {
		t.Error("closed before the close frame was written")
	}
	conn.Abort(errors.New("stop"))
	<-closed
	if err := <-sent; err == nil {
		t.Error("the interrupted send succeeded")
	}
	if info, _ := conn.CloseInfo(); !info.WasClean || info.Code != CloseNormal {
		t.Errorf("the first event does not count: %+v", info)
	}
}

func TestWebSocketReadCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stream := newFakeStream(nil, nil)
		conn := connect(t, stream)
		stop := errors.New("stop")
		ctx, cancel := context.WithCancelCause(context.Background())
		time.AfterFunc(time.Second, func() { cancel(stop) })
		if _, err := conn.Read(ctx); err != stop {
			t.Errorf("got %v", err)
		}
		stream.push(serverFrame(opText, "late"), nil)
		if message, err := conn.Read(context.Background()); message.Text != "late" || err != nil {
			t.Errorf("got %+v, %v", message, err)
		}
		conn.Close(CloseNormal, "")
	})
}

func TestWebSocketConcurrentUse(t *testing.T) {
	t.Parallel()
	// The server echoes messages, each after a ping.
	port := rawServer(t, func(remote net.Conn) {
		readRequest(remote)
		io.WriteString(remote, acceptedHead)
		src := &buffered{r: remote}
		for {
			header, ok, _ := parseFrameHeader(src.buf)
			total := header.size + 4 + int(header.length)
			if !ok || len(src.buf) < total {
				if src.more() != nil {
					return
				}
				continue
			}
			payload := bytes.Clone(src.buf[header.size+4 : total])
			for i := range payload {
				payload[i] ^= src.buf[header.size+i%4]
			}
			src.discard(total)
			switch header.opcode {
			case opClose:
				return
			case opPong:
				continue
			}
			remote.Write(serverFrame(opPing, "p"))
			remote.Write(serverFrame(header.opcode, string(payload)))
		}
	})
	local, err := DialTCP(context.Background(), nil, "127.0.0.1", port)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := ConnectWebSocket(context.Background(), NewConnStream(context.Background(), local), &UpgradeRequest{Host: "h", Path: "/", Rand: &sequence{}})
	if err != nil {
		t.Fatal(err)
	}
	const senders, each = 8, 25
	var group sync.WaitGroup
	for i := range senders {
		group.Go(func() {
			for j := range each {
				text := strings.Repeat(fmt.Sprint(i), 10+j)
				var err error
				if i%2 == 0 {
					err = conn.SendText(context.Background(), text)
				} else {
					err = conn.SendBinary(context.Background(), []byte(text))
				}
				if err != nil {
					t.Error(err)
				}
			}
		})
	}
	for range senders * each {
		message, err := conn.Read(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		text := message.Text + string(message.Data)
		if text != strings.Repeat(text[:1], len(text)) || message.Binary != ((text[0]-'0')%2 == 1) {
			t.Errorf("got %+v", message)
		}
	}
	group.Wait()
	for range 4 {
		group.Go(func() { conn.Close(CloseNormal, "") })
	}
	group.Wait()
	<-conn.Closed()
	if _, err := local.Write(nil); err == nil {
		t.Error("the connection is still open")
	}
}

func TestTunnelReceivesWithoutAReader(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stream := newFakeStream(nil, nil)
		tunnel := openTunnel(t, context.Background(), stream)
		const messages, size = 6, 1 << 20
		for i := range messages {
			stream.push(serverFrame(opBinary, strings.Repeat(fmt.Sprint(i), size)), nil)
		}
		stream.push(serverFrame(opPing, "p"), nil)
		synctest.Wait()
		wantFrames(t, stream, "a:p")
		stream.push(serverFrame(opClose, ""), nil)
		got, err := io.ReadAll(tunnel)
		if err != nil || len(got) != messages*size {
			t.Errorf("got %d bytes, %v", len(got), err)
		}
		synctest.Wait()
		wantFrames(t, stream, "a:p", "8:\x03\xe8")
	})
}

func TestTunnelCancelReadDoesNotBlock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stream := newFakeStream(nil, nil)
		tunnel := openTunnel(t, context.Background(), stream)
		stream.mu.Lock()
		stream.hangWrites = true
		stream.mu.Unlock()
		written := make(chan error, 1)
		go func() { _, err := tunnel.Write([]byte("x")); written <- err }()
		synctest.Wait()
		tunnel.CancelRead(errors.New("stop"))
		stream.mu.Lock()
		stream.hangWrites = false
		stream.changed.Broadcast()
		stream.mu.Unlock()
		if err := <-written; err != nil {
			t.Errorf("the interrupted write failed: %v", err)
		}
		synctest.Wait()
		wantFrames(t, stream, "2:x", "8:\x03\xe8")
		_, transport := stream.snapshot()
		if !transport.cancelled || transport.write != "aborted" {
			t.Errorf("transport = %+v", transport)
		}
	})
}

func TestTunnelReadsIntoSmallBuffers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stream := newFakeStream(nil, nil)
		tunnel := openTunnel(t, context.Background(), stream)
		stream.push(serverFrame(opBinary, "hello"), nil)
		stream.push(serverFrame(opText, ""), nil)
		stream.push(serverFrame(opText, "world"), io.EOF)
		var got []byte
		buf := make([]byte, 2)
		for {
			n, err := tunnel.Read(buf)
			got = append(got, buf[:n]...)
			if err != nil {
				break
			}
		}
		if string(got) != "helloworld" {
			t.Errorf("got %q", got)
		}
	})
}

func TestConnStream(t *testing.T) {
	t.Parallel()
	pair := func(t *testing.T) (*ConnStream, net.Conn, context.CancelCauseFunc) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		local, err := DialTCP(context.Background(), nil, "127.0.0.1", listener.Addr().(*net.TCPAddr).Port)
		if err != nil {
			t.Fatal(err)
		}
		remote, err := listener.Accept()
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancelCause(context.Background())
		t.Cleanup(func() { cancel(nil); remote.Close() })
		return NewConnStream(ctx, local), remote, cancel
	}
	t.Run("half close", func(t *testing.T) {
		stream, remote, _ := pair(t)
		io.WriteString(stream, "request")
		stream.CloseWrite()
		if got, err := io.ReadAll(remote); string(got) != "request" || err != nil {
			t.Errorf("got %q, %v", got, err)
		}
		io.WriteString(remote, "response")
		remote.Close()
		if got, err := io.ReadAll(stream); string(got) != "response" || err != nil {
			t.Errorf("got %q, %v", got, err)
		}
		if _, err := stream.conn.Write([]byte("x")); !errors.Is(err, net.ErrClosed) {
			t.Errorf("the connection is still open: %v", err)
		}
	})
	t.Run("giving up reading", func(t *testing.T) {
		stream, remote, _ := pair(t)
		time.AfterFunc(10*time.Millisecond, func() { stream.CancelRead(nil) })
		if _, err := stream.Read(make([]byte, 1)); err != io.EOF {
			t.Errorf("got %v", err)
		}
		io.WriteString(stream, "still writing")
		stream.CloseWrite()
		if got, _ := io.ReadAll(remote); string(got) != "still writing" {
			t.Errorf("got %q", got)
		}
	})
	t.Run("cancellation", func(t *testing.T) {
		stream, _, cancel := pair(t)
		stop := errors.New("stop")
		time.AfterFunc(10*time.Millisecond, func() { cancel(stop) })
		if _, err := stream.Read(make([]byte, 1)); err != stop {
			t.Errorf("got %v", err)
		}
		if _, err := stream.Write([]byte("x")); err != stop {
			t.Errorf("got %v", err)
		}
	})
}

func TestDialTCPCancellation(t *testing.T) {
	stop := errors.New("stop")
	ctx, cancel := context.WithCancelCause(context.Background())
	_, err := DialTCP(ctx, func(ctx context.Context, _, address string) (net.Conn, error) {
		if address != "[::1]:80" {
			t.Errorf("got address %s", address)
		}
		cancel(stop)
		<-ctx.Done()
		return nil, ctx.Err()
	}, "::1", 80)
	if err != stop {
		t.Errorf("got %v", err)
	}
	if _, err := DialTCP(ctx, nil, "127.0.0.1", 1); err != stop {
		t.Errorf("got %v", err)
	}
}

func TestResponseBodyCloseUnblocksRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stream := newFakeStream([][]byte{[]byte("HTTP/1.1 200 OK\r\n\r\npart")}, nil)
		response, err := FetchOnStream(context.Background(), stream, &Request{Method: "GET", Path: "/"}, StreamOptions{})
		if err != nil {
			t.Fatal(err)
		}
		time.AfterFunc(time.Second, func() { response.Body.Close() })
		if got, err := io.ReadAll(response.Body); string(got) != "part" || err != errBodyClosed {
			t.Errorf("got %q, %v", got, err)
		}
		if _, transport := stream.snapshot(); !transport.cancelled {
			t.Error("the transport is still being read")
		}
	})
}

func TestFetchOnStreamCancelsTheBodySource(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stream := newFakeStream(nil, nil)
		source := newFakeSource(10, [][]byte{[]byte("a")}, nil)
		source.block = true
		stop := errors.New("stop")
		ctx, cancel := context.WithCancelCause(context.Background())
		time.AfterFunc(time.Second, func() { cancel(stop) })
		_, err := FetchOnStream(ctx, stream, &Request{Method: "POST", Path: "/", Body: source}, StreamOptions{})
		if err != stop {
			t.Errorf("got %v", err)
		}
		synctest.Wait()
		if !source.isClosed() {
			t.Error("the source was not closed")
		}
	})
}

func TestCloseReasonDecodesLikeTextDecoder(t *testing.T) {
	code, reason, err := parseClosePayload([]byte{0x03, 0xE8, 0xEF, 0xBB, 0xBF, 'b', 'y', 'e'})
	if err != nil || code != CloseNormal || reason != "bye" {
		t.Errorf("got %d %q %v", code, reason, err)
	}
}

func TestCloseReasonInvalidUTF8HasCause(t *testing.T) {
	_, _, err := parseClosePayload([]byte{0x03, 0xE8, 0xFF})
	violation, ok := err.(*ProtocolError)
	if !ok || violation.Code != CodeBadHeaders || violation.RFC != "RFC 6455 §5.5.1" {
		t.Fatalf("err = %#v", err)
	}
	var cause *jsonx.TypeError
	if !errors.As(err, &cause) || cause.Message != "The encoded data was not valid for encoding utf-8" ||
		cause.Code != "ERR_ENCODING_INVALID_ENCODED_DATA" {
		t.Errorf("cause = %#v", errors.Unwrap(err))
	}
}

func rejectionBody(t *testing.T, response string) []byte {
	t.Helper()
	stream := newFakeStream([][]byte{[]byte(response)}, io.EOF)
	defer stream.release()
	_, err := ConnectWebSocket(context.Background(), stream, &UpgradeRequest{Host: "h", Path: "/ws", Rand: &sequence{}})
	var rejected *UpgradeRejectedError
	if !errors.As(err, &rejected) {
		t.Fatalf("err = %v", err)
	}
	return rejected.Body
}

func TestRejectionTransferEncodingEmptyToken(t *testing.T) {
	const chunked = "5\r\nhello\r\n0\r\n\r\n"
	for _, test := range []struct {
		name, headers, payload, want string
	}{
		{"trailing comma", "Transfer-Encoding: chunked,\r\n", chunked, chunked},
		{"space after comma", "Transfer-Encoding: chunked , \r\n", chunked, chunked},
		{"trailing empty line", "Transfer-Encoding: chunked\r\nTransfer-Encoding: \r\n", chunked, chunked},
		{"falls to content length", "Transfer-Encoding: chunked,\r\nContent-Length: 5\r\n", "hello", "hello"},
	} {
		t.Run(test.name, func(t *testing.T) {
			body := rejectionBody(t, "HTTP/1.1 400 Bad Request\r\n"+test.headers+"\r\n"+test.payload)
			if string(body) != test.want {
				t.Errorf("body = %q, want %q", body, test.want)
			}
		})
	}
}

func TestWebSocketBetweenFramesEOF(t *testing.T) {
	stream := &cancelCountingStream{fakeStream: newFakeStream([][]byte{[]byte(acceptedHead), serverFrame(opText, "hi")}, io.EOF)}
	ws, err := ConnectWebSocket(t.Context(), stream, &UpgradeRequest{Host: "h", Path: "/", Rand: &sequence{}})
	if err != nil {
		t.Fatal(err)
	}
	if msg, err := ws.Read(t.Context()); err != nil || msg.Text != "hi" {
		t.Fatalf("message = %v, err = %v", msg, err)
	}
	if _, err := ws.Read(t.Context()); err != io.EOF {
		t.Fatalf("read = %v, want EOF", err)
	}
	<-ws.Closed()
	if info, ok := ws.CloseInfo(); !ok || info != (CloseInfo{CloseAbnormal, "unexpected EOF", false}) {
		t.Errorf("close = %+v, ok = %v", info, ok)
	}
	if _, state := stream.snapshot(); state.write != "closed" || stream.cancels != 0 {
		t.Errorf("write = %s, CancelRead calls = %d", state.write, stream.cancels)
	}
}

type closeFrameStream struct {
	*cancelCountingStream
	reads int
}

func (s *closeFrameStream) Read(p []byte) (int, error) {
	s.reads++
	n, err := s.fakeStream.Read(p)
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.chunks) == 0 && s.readErr != nil {
		return n, s.readErr
	}
	return n, err
}

func TestTunnelInboundCloseAfterTransportEOFDoesNotCancelRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stream := &closeFrameStream{cancelCountingStream: &cancelCountingStream{fakeStream: newFakeStream(nil, nil)}}
		stream.push([]byte(acceptedHead), nil)
		tunnel, err := UpgradeToFrames(context.Background(), stream, &UpgradeRequest{Host: "h", Path: "/", Rand: &sequence{}})
		if err != nil {
			t.Fatal(err)
		}
		frames := append(serverFrame(opText, "hi"), serverFrame(opClose, "\x03\xe8")...)
		stream.push(frames, io.EOF)
		got, err := io.ReadAll(tunnel)
		if err != nil || string(got) != "hi" {
			t.Errorf("got %q, %v", got, err)
		}
		synctest.Wait()
		if stream.reads != 2 {
			t.Errorf("transport reads = %d, want 2", stream.reads)
		}
		wantFrames(t, stream.fakeStream, "8:\x03\xe8")
		if stream.cancels != 0 {
			t.Errorf("CancelRead called %d times after the transport ended", stream.cancels)
		}
		if _, transport := stream.snapshot(); transport.write != "closed" {
			t.Errorf("transport write = %q, want closed", transport.write)
		}
	})
}

func TestTunnelInboundCloseOnOpenTransportCancelsRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stream := &closeFrameStream{cancelCountingStream: &cancelCountingStream{fakeStream: newFakeStream(nil, nil)}}
		stream.push([]byte(acceptedHead), nil)
		_, err := UpgradeToFrames(context.Background(), stream, &UpgradeRequest{Host: "h", Path: "/", Rand: &sequence{}})
		if err != nil {
			t.Fatal(err)
		}
		stream.push(serverFrame(opClose, "\x03\xe8"), nil)
		synctest.Wait()
		if stream.reads != 2 {
			t.Errorf("transport reads = %d, want 2", stream.reads)
		}
		wantFrames(t, stream.fakeStream, "8:\x03\xe8")
		if stream.cancels != 1 {
			t.Errorf("CancelRead called %d times, want 1", stream.cancels)
		}
		if _, transport := stream.snapshot(); transport.write != "closed" {
			t.Errorf("transport write = %q, want closed", transport.write)
		}
	})
}

func TestTunnelAbortWriteQueuesCloseFrame(t *testing.T) {
	t.Parallel()
	stream := newFakeStream(nil, nil)
	tunnel := openTunnel(t, context.Background(), stream)
	stream.mu.Lock()
	stream.hangWrites = true
	stream.mu.Unlock()
	written := make(chan error, 1)
	go func() {
		_, err := tunnel.Write([]byte("data"))
		written <- err
	}()
	for {
		if writes, _ := stream.snapshot(); len(writes) == 2 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	aborted := make(chan struct{})
	go func() {
		tunnel.AbortWrite(errors.New("x"))
		close(aborted)
	}()
	<-aborted
	stream.mu.Lock()
	stream.hangWrites = false
	stream.changed.Broadcast()
	stream.mu.Unlock()
	if err := <-written; err != nil {
		t.Errorf("write: %v", err)
	}
	var transport transportState
	deadline := time.Now().Add(time.Second)
	for {
		_, transport = stream.snapshot()
		if transport.write == "aborted" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the stream was not aborted")
		}
		time.Sleep(time.Millisecond)
	}
	if transport.writeReason == nil || transport.writeReason.Error() != "x" {
		t.Errorf("write reason = %v", transport.writeReason)
	}
	wantFrames(t, stream, "2:data", "8:\x03\xf3Error: x")
}

func TestHandshakeAbortWhileReadingHead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stream := &cancelCountingStream{fakeStream: newFakeStream(nil, nil)}
		ctx, cancel := context.WithCancelCause(t.Context())
		stop := errors.New("stop")
		time.AfterFunc(time.Second, func() { cancel(stop) })
		_, err := ConnectWebSocket(ctx, stream, &UpgradeRequest{Host: "h", Path: "/", Rand: &sequence{}})
		if err == nil || err.Error() != "WS upgrade: unexpected EOF before response head; got 0 bytes" {
			t.Fatalf("handshake error = %v", err)
		}
		synctest.Wait()
		if stream.cancels != 1 || stream.cancelReason != stop {
			t.Errorf("CancelRead called %d times, reason = %v", stream.cancels, stream.cancelReason)
		}
	})
}
