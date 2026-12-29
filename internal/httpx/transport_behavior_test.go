package httpx

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"testing/synctest"

	"github.com/XiaoMengXinX/Floway-Go/internal/bodysource"
)

func TestTransportCauseCycle(t *testing.T) {
	e := &TransportError{}
	e.Cause = e
	if !IsFailoverTransportError(e) {
		t.Fatal("self-cause")
	}
	source := &bodysource.Error{}
	e.Cause = errors.Join(e, source)
	if FindBodySourceError(e) != source {
		t.Fatal("source after cycle")
	}
}

func TestDirectFetchDataURLValidation(t *testing.T) {
	c := NewClient(ClientOptions{})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := c.Fetch(ctx, "data:,x", FetchInit{})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	src := newFakeSource(1, nil, nil)
	_, err = c.Fetch(t.Context(), "data:,x", FetchInit{Body: src})
	if err == nil || err.Error() != "Request with GET/HEAD method cannot have body." || src.opened != 1 {
		t.Fatal(err, src.opened)
	}
}

func TestNativeCancelAndCloseReason(t *testing.T) {
	s := &fakeNativeSocket{}
	c := wrapNativeWebSocket(s, nil)
	c.receive("queued")
	c.CancelRead(nil)
	if _, err := c.Read(t.Context()); err != io.EOF {
		t.Fatal(err)
	}
	s = &fakeNativeSocket{}
	wrapNativeWebSocket(s, nil).Close(1000, "\uFEFFx")
	if s.calls[0].([]any)[2] != "x" {
		t.Fatal(s.calls)
	}
}

func TestCancelQueuedWebSocketRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newFakeStream(nil, nil)
		c := connect(t, s)
		s.push(serverFrame(opText, "queued"), nil)
		synctest.Wait()
		s.hangWrites = true
		c.CancelRead(nil)
		<-c.Closed()
		if _, err := c.Read(t.Context()); err != io.EOF {
			t.Fatal(err)
		}
		synctest.Wait()
		s.mu.Lock()
		s.hangWrites = false
		s.changed.Broadcast()
		s.mu.Unlock()
		synctest.Wait()
		wantFrames(t, s, "8:\x03\xe8")
	})
}

type helloCapture struct {
	DuplexStream
	data              []byte
	canceled, aborted bool
}

func (c *helloCapture) Write(p []byte) (int, error) {
	c.data = bytes.Clone(p)
	return 0, io.ErrClosedPipe
}
func (c *helloCapture) CancelRead(error) { c.canceled = true }
func (c *helloCapture) AbortWrite(error) { c.aborted = true }

func TestUserspaceClientHelloWriteFailure(t *testing.T) {
	s := &helloCapture{}
	_, err := StartTLS(t.Context(), s, TLSOptions{Host: "example.com", Insecure: true, Prefix: []byte{1, 2}})
	if !errors.Is(err, io.ErrClosedPipe) || !s.canceled || s.aborted || len(s.data) != 1597 || !bytes.HasPrefix(s.data, []byte{1, 2, 22, 3, 3}) || !bytes.Equal(s.data[78:84], []byte{0, 4, 19, 2, 19, 1}) {
		t.Fatalf("err=%v canceled=%t aborted=%t len=%d hello=%x", err, s.canceled, s.aborted, len(s.data), s.data[:min(90, len(s.data))])
	}
}
