package proxy

import (
	"errors"
	"fmt"
	"io"
	"testing"
	"testing/synctest"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
)

type blockedTLSWrite struct {
	httpx.DuplexStream
	started chan struct{}
	stopped chan struct{}
}

func (s blockedTLSWrite) Write([]byte) (int, error) {
	close(s.started)
	<-s.stopped
	return 0, io.ErrClosedPipe
}

func (s blockedTLSWrite) CloseWrite()             { close(s.stopped) }
func (s blockedTLSWrite) AbortWrite(reason error) { close(s.stopped) }

func TestTLSStreamStopsPendingWrite(t *testing.T) {
	readFailure := errors.New("read failed")
	for _, test := range []struct {
		name string
		stop func(*tlsStream)
		want error
	}{
		{"close", (*tlsStream).CloseWrite, errTLSConnectionClosed},
		{"read failure", func(s *tlsStream) { s.fail(readFailure) }, readFailure},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				transport := blockedTLSWrite{started: make(chan struct{}), stopped: make(chan struct{})}
				s := &tlsStream{relay: newRelay(), client: &tlsClient{transport: transport, out: plainRecords{}}}
				result := make(chan error, 1)
				go func() {
					n, err := s.Write([]byte("test"))
					if n != 0 {
						err = fmt.Errorf("wrote %d bytes: %w", n, err)
					}
					result <- err
				}()
				<-transport.started
				test.stop(s)
				if err := <-result; err != test.want {
					t.Errorf("pending write = %v; want %v", err, test.want)
				}
				if n, err := s.Write([]byte("next")); n != 0 || err != test.want {
					t.Errorf("subsequent write = (%d, %v); want (0, %v)", n, err, test.want)
				}
			})
		})
	}
}

type pendingTLSRead struct {
	httpx.DuplexStream
	err error
}

func (s pendingTLSRead) Read(p []byte) (int, error) {
	return copy(p, plainRecords{}.seal(recordApplicationData, []byte("pending"))), s.err
}

func TestTLSReceiveFailureDiscardsReadBuffer(t *testing.T) {
	first := errors.New("transport receive failed")
	c := &tlsClient{transport: pendingTLSRead{err: first}, in: plainRecords{}}
	err := c.receiveData(func(p []byte) bool {
		t.Errorf("released %q from failed read", p)
		return false
	})
	if err != first {
		t.Errorf("receiveData = %v; want first transport failure", err)
	}
}

type pausedSeal struct {
	recordCipher
	started chan struct{}
	resume  chan struct{}
}

func (s pausedSeal) seal(contentType byte, content []byte) []byte {
	close(s.started)
	<-s.resume
	return plainRecords{}.seal(contentType, content)
}

func TestTLSStreamDoesNotWriteAfterCloseWhileSealing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		transport := blockedTLSWrite{started: make(chan struct{}), stopped: make(chan struct{})}
		sealer := pausedSeal{started: make(chan struct{}), resume: make(chan struct{})}
		s := &tlsStream{relay: newRelay(), client: &tlsClient{transport: transport, out: sealer}}
		result := make(chan error, 1)
		go func() {
			_, err := s.Write([]byte("test"))
			result <- err
		}()
		<-sealer.started
		s.CloseWrite()
		close(sealer.resume)
		if err := <-result; err != errTLSConnectionClosed {
			t.Errorf("pending write = %v; want %v", err, errTLSConnectionClosed)
		}
		select {
		case <-transport.started:
			t.Error("wrote to the transport after close")
		default:
		}
	})
}

type trackedTLSWrite struct {
	httpx.DuplexStream
	closes int
	aborts []error
}

func (s *trackedTLSWrite) CloseWrite()             { s.closes++ }
func (s *trackedTLSWrite) AbortWrite(reason error) { s.aborts = append(s.aborts, reason) }

func TestTLSStreamReceiveFailureAfterGracefulWriteClose(t *testing.T) {
	transport := &trackedTLSWrite{}
	s := &tlsStream{relay: newRelay(), client: &tlsClient{transport: transport, out: plainRecords{}}}
	s.CloseWrite()
	s.CloseWrite()
	if n, err := s.Write([]byte("closed")); n != 0 || err != errTLSConnectionClosed {
		t.Fatalf("write after graceful close = (%d, %v)", n, err)
	}
	first := errors.New("receive failed")
	s.fail(first)
	s.fail(errors.New("later receive failure"))
	s.AbortWrite(errors.New("later abort"))
	s.CloseWrite()
	if transport.closes != 1 || len(transport.aborts) != 1 || transport.aborts[0] != first {
		t.Fatalf("transport closed %d times and aborted with %v", transport.closes, transport.aborts)
	}
	if s.writeErr != errTLSConnectionClosed {
		t.Fatalf("write error latch = %v", s.writeErr)
	}
	if _, err := s.Read(make([]byte, 1)); err != first {
		t.Fatalf("read error = %v; want %v", err, first)
	}
	if n, err := s.Write([]byte("closed")); n != 0 || err != first {
		t.Fatalf("write after receive failure = (%d, %v)", n, err)
	}
}
