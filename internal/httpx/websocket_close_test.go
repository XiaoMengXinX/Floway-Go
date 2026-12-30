package httpx

import (
	"errors"
	"io"
	"testing"
	"testing/synctest"
)

func TestWebSocketBlockedCloseFrame(t *testing.T) {
	stop := errors.New("stop")
	reset := errors.New("reset")
	for _, tc := range []struct {
		name    string
		peer    bool
		event   func(*WebSocket, *fakeStream)
		info    CloseInfo
		readErr error
	}{
		{"local then abort", false, func(c *WebSocket, _ *fakeStream) { c.Abort(stop) },
			CloseInfo{1011, "stop", false}, stop},
		{"local then EOF", false, func(_ *WebSocket, s *fakeStream) { s.push(nil, io.EOF) },
			CloseInfo{1006, "unexpected EOF", false}, io.EOF},
		{"local then read error", false, func(_ *WebSocket, s *fakeStream) { s.push(nil, reset) },
			CloseInfo{1006, "reset", false}, reset},
		{"local then cancel read", false, func(c *WebSocket, _ *fakeStream) { c.CancelRead(nil) },
			CloseInfo{1000, "", true}, io.EOF},
		{"peer then abort", true, func(c *WebSocket, _ *fakeStream) { c.Abort(stop) },
			CloseInfo{1011, "stop", false}, stop},
		{"concurrent closes", false, func(c *WebSocket, s *fakeStream) {
			go c.Close(1001, "again")
			synctest.Wait()
			resumeCloseWrite(s)
		}, CloseInfo{1000, "bye", true}, io.EOF},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := newFakeStream(nil, nil)
				defer s.release()
				c := connect(t, s)
				synctest.Wait()
				s.hangWrites = true
				read := make(chan error, 1)
				go func() {
					_, err := c.Read(t.Context())
					read <- err
				}()
				frame := "8:\x03\xe8bye"
				if tc.peer {
					s.push(serverFrame(opClose, "\x03\xe9"), nil)
					frame = "8:\x03\xe8"
				} else {
					go c.Close(1000, "bye")
				}
				synctest.Wait()
				wantFrames(t, s, frame)
				if info, ok := c.CloseInfo(); ok || !c.IsOpen() {
					t.Fatalf("closed during frame write: %+v", info)
				}
				if err := c.SendText(t.Context(), "late"); err != ErrWebSocketClosed {
					t.Fatalf("send while closing = %v", err)
				}
				tc.event(c, s)
				synctest.Wait()
				select {
				case <-c.Closed():
				default:
					t.Fatal("still open after terminal event")
				}
				if info, ok := c.CloseInfo(); !ok || info != tc.info {
					t.Errorf("close = %+v, want %+v", info, tc.info)
				}
				if err := <-read; err != tc.readErr {
					t.Errorf("read = %v, want %v", err, tc.readErr)
				}
				_, state := s.snapshot()
				if tc.readErr == io.EOF {
					if state.write != "closed" {
						t.Errorf("write = %s, want closed", state.write)
					}
				} else if state.write != "aborted" || state.writeReason != tc.readErr {
					t.Errorf("write = %s, reason = %v", state.write, state.writeReason)
				}
				wantFrames(t, s, frame)
			})
		})
	}
}

func resumeCloseWrite(s *fakeStream) {
	s.mu.Lock()
	s.hangWrites = false
	s.changed.Broadcast()
	s.mu.Unlock()
}

// CloseWrite waits for the outstanding frame to drain.
type drainingCloseStream struct {
	*fakeStream
	drained chan struct{}
}

func (s *drainingCloseStream) CloseWrite() {
	<-s.drained
	s.fakeStream.CloseWrite()
}

func TestWebSocketEOFDuringCloseDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &drainingCloseStream{newFakeStream([][]byte{[]byte(acceptedHead)}, nil), make(chan struct{})}
		c, err := ConnectWebSocket(t.Context(), s, &UpgradeRequest{Host: "h", Path: "/", Rand: &sequence{}})
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		s.hangWrites = true
		go c.Close(1000, "bye")
		synctest.Wait()
		s.push(nil, io.EOF)
		synctest.Wait()
		select {
		case <-c.Closed():
		default:
			t.Error("EOF did not resolve Closed before the write drained")
		}
		resumeCloseWrite(s.fakeStream)
		close(s.drained)
		synctest.Wait()
		if info, ok := c.CloseInfo(); !ok || info != (CloseInfo{1006, "unexpected EOF", false}) {
			t.Errorf("close after drain = %+v", info)
		}
	})
}
