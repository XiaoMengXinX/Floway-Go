package httpx

import (
	"errors"
	"io"
	"testing"
	"testing/synctest"
)

func TestWebSocketPingDuringBlockedClose(t *testing.T) {
	for _, tc := range []struct {
		name string
		tail []byte
	}{
		{"protocol error", []byte{0x83, 0}},
		{"EOF", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkBlockedLocalClose(t, append(serverFrame(opPing, "p"), tc.tail...), "a:p")
		})
	}
}

func checkBlockedLocalClose(t *testing.T, inbound []byte, reply string) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		s := newFakeStream(nil, nil)
		defer s.release()
		c := connect(t, s)
		s.hangWrites = true
		read, done := make(chan error, 1), make(chan struct{})
		go func() { _, err := c.Read(t.Context()); read <- err }()
		go func() { c.Close(1000, "bye"); close(done) }()
		synctest.Wait()
		wantFrames(t, s, "8:\x03\xe8bye")
		s.push(inbound, io.EOF)
		synctest.Wait()
		checkClosePending(t, c, read, done)
		resumeCloseWrite(s)
		<-done
		<-c.Closed()
		synctest.Wait()
		if info, ok := c.CloseInfo(); !ok || info != (CloseInfo{1000, "bye", true}) {
			t.Errorf("close = %+v", info)
		}
		if err := <-read; err != io.EOF {
			t.Errorf("read = %v", err)
		}
		if _, state := s.snapshot(); state.write != "closed" {
			t.Errorf("write = %s", state.write)
		}
		wantFrames(t, s, "8:\x03\xe8bye", reply)
	})
}

func checkClosePending(t *testing.T, c *WebSocket, read <-chan error, done <-chan struct{}) {
	t.Helper()
	if info, ok := c.CloseInfo(); ok || !c.IsOpen() {
		t.Fatalf("closed during blocked write: %+v", info)
	}
	select {
	case <-read:
		t.Fatal("read completed during blocked write")
	case <-done:
		t.Fatal("close completed during blocked write")
	case <-c.Closed():
		t.Fatal("Closed resolved during blocked write")
	default:
	}
}

func TestWebSocketQueuedCloseFrames(t *testing.T) {
	const local = "8:\x03\xe8bye"
	const opcode = "WS frame: reserved opcode 0x3"
	const rsv = "WS frame: non-zero reserved bits 0x40"
	for _, tc := range []struct {
		name        string
		inbound     []byte
		localFirst  bool
		frames      []string
		protocolErr string
	}{
		{"local first", []byte{0x83, 0}, true, []string{"2:x", local, "8:\x03\xea" + opcode}, ""},
		{"protocol first", []byte{0x83, 0}, false, []string{"2:x", "8:\x03\xea" + opcode, local}, opcode},
		{"RSV", []byte{0xc1, 0}, false, []string{"2:x", "8:\x03\xea" + rsv, local}, rsv},
		{"ping then RSV", append(serverFrame(opPing, "p"), 0xc1, 0), false, []string{"2:x", "a:p", local, "8:\x03\xea" + rsv}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := newFakeStream(nil, nil)
				defer s.release()
				c := connect(t, s)
				s.hangWrites = true
				sent, read, done := make(chan error, 1), make(chan error, 1), make(chan struct{})
				go func() { _, err := c.Read(t.Context()); read <- err }()
				go func() { sent <- c.SendBinary(t.Context(), []byte("x")) }()
				synctest.Wait()
				if !tc.localFirst {
					s.push(tc.inbound, nil)
					synctest.Wait()
				}
				go func() { c.Close(1000, "bye"); close(done) }()
				synctest.Wait()
				if tc.localFirst {
					s.push(tc.inbound, nil)
					synctest.Wait()
				}
				wantFrames(t, s, "2:x")
				checkClosePending(t, c, read, done)
				if len(sent) != 0 {
					t.Fatal("send completed during blocked write")
				}
				resumeCloseWrite(s)
				<-done
				<-c.Closed()
				if err := <-sent; err != nil {
					t.Errorf("send = %v", err)
				}
				synctest.Wait()
				wantFrames(t, s, tc.frames...)
				_, state := s.snapshot()
				want := CloseInfo{1000, "bye", true}
				err := <-read
				if tc.protocolErr != "" {
					want = CloseInfo{1002, tc.protocolErr, false}
					if e, ok := err.(*ProtocolError); !ok || e.Code != CodeBadHeaders || e.Error() != tc.protocolErr || state.write != "aborted" || state.writeReason != err {
						t.Errorf("read = %#v, transport = %+v", err, state)
					}
				} else if err != io.EOF || state.write != "closed" {
					t.Errorf("read = %v, transport = %+v", err, state)
				}
				c.Abort(errors.New("late"))
				if info, ok := c.CloseInfo(); !ok || info != want {
					t.Errorf("close = %+v, want %+v", info, want)
				}
			})
		})
	}
}

// Record the abort signal while the in-flight write waits for its own release.
type delayedAbortStream struct {
	*fakeStream
	abort error
}

func (s *delayedAbortStream) AbortWrite(err error) {
	s.mu.Lock()
	s.abort = err
	s.mu.Unlock()
}

func (s *delayedAbortStream) Write(p []byte) (int, error) {
	n, err := s.fakeStream.Write(p)
	s.mu.Lock()
	reason := s.abort
	s.mu.Unlock()
	if reason != nil {
		s.fakeStream.AbortWrite(reason)
	}
	return n, err
}

func TestWebSocketAbortWithQueuedControls(t *testing.T) {
	for _, tc := range []struct {
		name    string
		inbound []byte
	}{
		{"close", nil},
		{"protocol close", []byte{0xc1, 0}},
		{"pong", append(serverFrame(opPing, "p"), 0xc1, 0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &delayedAbortStream{fakeStream: newFakeStream([][]byte{[]byte(acceptedHead)}, nil)}
				defer s.release()
				c, err := ConnectWebSocket(t.Context(), s, &UpgradeRequest{Host: "h", Path: "/", Rand: &sequence{}})
				if err != nil {
					t.Fatal(err)
				}
				s.hangWrites = true
				sent, done, read := make(chan error, 1), make(chan struct{}), make(chan error, 1)
				go func() { sent <- c.SendBinary(t.Context(), []byte("x")) }()
				go func() { _, err := c.Read(t.Context()); read <- err }()
				synctest.Wait()
				s.push(tc.inbound, nil)
				synctest.Wait()
				go func() { c.Close(1000, "bye"); close(done) }()
				synctest.Wait()
				checkClosePending(t, c, read, done)
				stop := errors.New("stop")
				c.Abort(stop)
				select {
				case <-c.Closed():
				default:
					t.Fatal("Closed still pending after abort")
				}
				if info, ok := c.CloseInfo(); !ok || info != (CloseInfo{1011, "stop", false}) || c.IsOpen() {
					t.Fatalf("close = %+v", info)
				}
				if err := <-read; err != stop || s.abort != stop {
					t.Errorf("read = %v, abort = %v", err, s.abort)
				}
				synctest.Wait()
				select {
				case <-sent:
					t.Error("send completed before release")
				case <-done:
					t.Error("close completed before release")
				default:
				}
				resumeCloseWrite(s.fakeStream)
				<-done
				if err := <-sent; err != nil {
					t.Errorf("send = %v", err)
				}
				synctest.Wait()
				wantFrames(t, s.fakeStream, "2:x")
				if _, state := s.snapshot(); state.writeReason != stop || s.writeStarts != 2 {
					t.Errorf("transport = %+v, writes including handshake = %d", state, s.writeStarts)
				}
				if info, _ := c.CloseInfo(); info != (CloseInfo{1011, "stop", false}) {
					t.Errorf("after release = %+v", info)
				}
			})
		})
	}
}
