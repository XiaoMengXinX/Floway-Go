package httpx

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
)

func fragmentedWebSocketStream(wire []byte) *fakeStream {
	rng := rand.New(rand.NewPCG(1, 7))
	var chunks [][]byte
	for len(wire) > 0 {
		n := min(1+rng.IntN(7), len(wire))
		chunks = append(chunks, wire[:n])
		wire = wire[n:]
	}
	return newFakeStream(chunks, io.EOF)
}

func TestWebSocketFragmentedTransport(t *testing.T) {
	const text = "é界🦊"
	// Split the four-byte rune across WebSocket frames as well as transport reads.
	first := serverFrame(opText, text[:7])
	first[0] = opText
	wire := append([]byte(acceptedHead), first...)
	wire = append(wire, serverFrame(opContinuation, text[7:]+strings.Repeat(text, 10))...)

	payload := make([]byte, 65536)
	for i := range payload {
		payload[i] = byte(i)
	}
	sizes := []int{0, 125, 126, 65535, 65536}
	for _, size := range sizes {
		if size == 126 || size == 65535 {
			wire = binary.BigEndian.AppendUint16(append(wire, 0x82, 126), uint16(size))
			wire = append(wire, payload[:size]...)
		} else {
			wire = append(wire, serverFrame(opBinary, string(payload[:size]))...)
		}
	}
	wire = append(wire, serverFrame(opClose, "\x03\xe8")...)
	stream := fragmentedWebSocketStream(wire)
	defer stream.release()
	conn, err := ConnectWebSocket(t.Context(), stream, &UpgradeRequest{Host: "h", Path: "/ws", Rand: &sequence{}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Abort(nil)

	body := BytesBody(text)
	for range 2 {
		if err := conn.SendTextStream(t.Context(), body.Open); err != nil {
			t.Fatal(err)
		}
	}
	wantFrames(t, stream, "1:"+text, "1:"+text)

	msg, err := conn.Read(t.Context())
	if err != nil || msg.Binary || msg.Text != strings.Repeat(text, 11) {
		t.Fatalf("text = %+v, err = %v", msg, err)
	}
	for _, size := range sizes {
		msg, err := conn.Read(t.Context())
		if err != nil || !msg.Binary || !bytes.Equal(msg.Data, payload[:size]) {
			t.Fatalf("want %d bytes, got binary=%t length=%d, err = %v", size, msg.Binary, len(msg.Data), err)
		}
	}
	if _, err := conn.Read(t.Context()); err != io.EOF {
		t.Fatalf("after close: %v", err)
	}
}

func TestWebSocketFragmentedRejection(t *testing.T) {
	const body = `{"error":"请求过多"}`
	length := fmt.Sprint(len(body))
	wire := "HTTP/1.1 429 Too Many Requests\r\nContent-Type: application/json\r\nRetry-After: 3\r\nContent-Length: " + length + "\r\n\r\n" + body
	stream := fragmentedWebSocketStream([]byte(wire))
	defer stream.release()
	_, err := ConnectWebSocket(t.Context(), stream, &UpgradeRequest{Host: "h", Path: "/ws", Rand: &sequence{}})
	var rejected *UpgradeRejectedError
	if !errors.As(err, &rejected) {
		t.Fatalf("err = %v", err)
	}
	want := []HeaderLine{{"Content-Type", "application/json"}, {"Retry-After", "3"}, {"Content-Length", length}}
	if rejected.Status != 429 || rejected.StatusText != "Too Many Requests" || !slices.Equal(rejected.Headers, want) || string(rejected.Body) != body {
		t.Errorf("got %d %q, headers %v, body %q", rejected.Status, rejected.StatusText, rejected.Headers, rejected.Body)
	}
}

func TestWebSocketLargeReplayAndPingOrder(t *testing.T) {
	text := strings.Repeat("界", 22000)
	wire := append([]byte(acceptedHead), serverFrame(opText, text)...)
	wire = append(wire, serverFrame(opPing, "one")...)
	wire = append(wire, serverFrame(opPing, "two")...)
	wire = append(wire, serverFrame(opClose, "\x03\xe8done")...)
	stream := fragmentedWebSocketStream(wire)
	defer stream.release()
	conn, err := ConnectWebSocket(t.Context(), stream, &UpgradeRequest{Host: "h", Path: "/ws", Rand: &sequence{}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Abort(nil)

	// Queue the second send while the first stream owns the send turn.
	body := BytesBody(strings.Repeat("x", outboundFragmentBytes) + "end")
	opened, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 2)
	go func() {
		done <- conn.SendTextStream(t.Context(), func(ctx context.Context) (io.ReadCloser, error) {
			close(opened)
			<-release
			return body.Open(ctx)
		})
	}()
	<-opened
	go func() { done <- conn.SendText(t.Context(), "next") }()
	close(release)
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if err := conn.SendTextStream(t.Context(), body.Open); err != nil {
		t.Fatal(err)
	}
	msg, err := conn.Read(t.Context())
	if err != nil || msg.Binary || msg.Text != text {
		t.Fatalf("received %d text bytes, error %v", len(msg.Text), err)
	}
	if _, err = conn.Read(t.Context()); err != io.EOF {
		t.Fatalf("after close: %v", err)
	}
	if info, ok := conn.CloseInfo(); !ok || info != (CloseInfo{CloseNormal, "done", true}) {
		t.Fatalf("close: %+v", info)
	}
	first := fmt.Sprintf("1:x*%d+", outboundFragmentBytes)
	wantFrames(t, stream, first, "0:end", "1:next", first, "0:end", "a:one", "a:two", "8:\x03\xe8")
}

func TestWebSocketQueuedTextEcho(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stream := newFakeStream(nil, nil)
		defer stream.release()
		conn := connect(t, stream)
		ctx := t.Context()

		const boundary = 256 << 10
		prefix := "abc" + strings.Repeat("界", boundary/3-1)
		text := prefix + "🦊尾"
		body := BytesBody(text)
		// Stop after the one-byte lookahead, halfway through the emoji.
		source := newFakeStream([][]byte{body[:1], body[1:701], body[701 : boundary-2], body[boundary-2 : boundary+1]}, nil)
		defer source.release()
		done := make(chan error, 3)
		go func() {
			done <- conn.SendTextStream(ctx, func(context.Context) (io.ReadCloser, error) {
				return io.NopCloser(source), nil
			})
		}()
		synctest.Wait()
		go func() { done <- conn.SendText(ctx, prefix+"🦊中") }()
		synctest.Wait()
		go func() { done <- conn.SendTextStream(ctx, body.Open) }()
		synctest.Wait()

		stream.push(serverFrame(opPing, "one"), nil)
		stream.push(serverFrame(opPing, "two"), nil)
		synctest.Wait()
		first := fmt.Sprintf("1:a*%d+", boundary)
		wantFrames(t, stream, first, "a:one", "a:two")
		source.push(body[boundary+1:], io.EOF)
		for range 3 {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}

		// Echo the actual unmasked fragments, preserving their FIN bits.
		writes, _ := stream.snapshot()
		wire := bytes.Join(writes[1:], nil)
		for len(wire) > 0 {
			h, ok, err := parseFrameHeader(wire)
			if !ok || err != nil || !h.masked || h.length > int64(len(wire)-h.size-4) {
				t.Fatalf("invalid client frame %+v: %v", h, err)
			}
			mask := wire[h.size : h.size+4]
			payload := wire[h.size+4:][:h.length]
			for i := range payload {
				payload[i] ^= mask[i%4]
			}
			if h.opcode != opPong {
				frame := serverFrame(h.opcode, string(payload))
				frame[0] = wire[0]
				stream.push(frame, nil)
			}
			wire = wire[int64(h.size)+4+h.length:]
		}
		for i, want := range []string{text, prefix + "🦊中", text} {
			msg, err := conn.Read(ctx)
			if err != nil || msg.Binary || msg.Text != want {
				t.Fatalf("echo %d: binary=%t length=%d err=%v", i, msg.Binary, len(msg.Text), err)
			}
		}

		conn.Close(CloseNormal, "done")
		<-conn.Closed()
		if info, ok := conn.CloseInfo(); !ok || info != (CloseInfo{CloseNormal, "done", true}) {
			t.Fatalf("close: %+v", info)
		}
		wantFrames(t, stream, first, "a:one", "a:two", "0:"+text[boundary:],
			fmt.Sprintf("1:a*%d+", len(prefix)), "0:🦊中", first, "0:"+text[boundary:], "8:\x03\xe8done")
	})
}
