package httpx

import (
	"errors"
	"io"
	"sync"
	"testing"
	"testing/synctest"
)

func TestWebSocketProtocolErrorDuringClose(t *testing.T) {
	for _, tc := range []struct {
		name  string
		frame []byte
		reply string
	}{
		{"reserved opcode", []byte{0x83, 0}, "8:\x03\xeaWS frame: reserved opcode 0x3"},
		{"reserved bit", []byte{0xc1, 0}, "8:\x03\xeaWS frame: non-zero reserved bits 0x40"},
		{"invalid text", serverFrame(opText, "\xff"), "8:\x03\xefinvalid UTF-8"},
		{"invalid close", serverFrame(opClose, "x"), "8:\x03\xeaWS close frame payload MUST be 0 or ≥ 2 bytes (RFC 6455 §5.5.1)"},
		{"oversized message", []byte{0x82, 127, 0, 0, 0, 0, 4, 0, 0, 1}, "8:\x03\xf1WS message exceeded 67108864 bytes across continuation frames"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkBlockedLocalClose(t, tc.frame, tc.reply)
		})
	}
}

type drainingWriteStream struct {
	*fakeStream
	writing sync.WaitGroup
}

func (s *drainingWriteStream) Write(p []byte) (int, error) {
	s.writing.Add(1)
	defer s.writing.Done()
	return s.fakeStream.Write(p)
}

func (s *drainingWriteStream) CloseWrite() {
	s.writing.Wait()
	s.fakeStream.CloseWrite()
}

func TestWebSocketAbortDuringEOFDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &drainingWriteStream{fakeStream: newFakeStream([][]byte{[]byte(acceptedHead)}, nil)}
		defer s.release()
		c, err := ConnectWebSocket(t.Context(), s, &UpgradeRequest{Host: "h", Path: "/", Rand: &sequence{}})
		if err != nil {
			t.Fatal(err)
		}
		s.hangWrites = true
		sent := make(chan error, 1)
		go func() { sent <- c.SendBinary(t.Context(), []byte("x")) }()
		synctest.Wait()
		wantFrames(t, s.fakeStream, "2:x")
		s.push(nil, io.EOF)
		checkAbortDuringWrite(t, c, s.fakeStream, CloseInfo{1006, "unexpected EOF", false})
		if <-sent == nil {
			t.Error("interrupted send succeeded")
		}
	})
}

func TestWebSocketAbortAfterCancelRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newFakeStream(nil, nil)
		defer s.release()
		c := connect(t, s)
		s.hangWrites = true
		c.CancelRead(nil)
		checkAbortDuringWrite(t, c, s, CloseInfo{1000, "", true})
		wantFrames(t, s, "8:\x03\xe8")
	})
}

func checkAbortDuringWrite(t *testing.T, c *WebSocket, s *fakeStream, want CloseInfo) {
	t.Helper()
	synctest.Wait()
	if info, ok := c.CloseInfo(); !ok || info != want {
		t.Fatalf("before abort = %+v", info)
	}
	stop := errors.New("interrupt")
	c.Abort(stop)
	synctest.Wait()
	if _, state := s.snapshot(); state.write != "aborted" || state.writeReason != stop {
		t.Fatalf("write = %s, reason = %v", state.write, state.writeReason)
	}
	<-c.Closed()
	if info, ok := c.CloseInfo(); !ok || info != want {
		t.Errorf("after abort = %+v", info)
	}
	if _, err := c.Read(t.Context()); err != io.EOF {
		t.Errorf("read = %v, want EOF", err)
	}
}

func TestWebSocketAbortAfterCleanClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newFakeStream(nil, nil)
		c := connect(t, s)
		s.push(serverFrame(opText, "last"), nil)
		synctest.Wait()
		c.Close(1000, "done")
		c.Abort(errors.New("late"))
		if m, err := c.Read(t.Context()); err != nil || m.Text != "last" {
			t.Fatalf("queued message = %+v, %v", m, err)
		}
		if _, err := c.Read(t.Context()); err != io.EOF {
			t.Errorf("read = %v, want EOF", err)
		}
	})
}
