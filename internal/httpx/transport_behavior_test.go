package httpx

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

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

func TestNativeAbortAfterClose(t *testing.T) {
	s := &fakeNativeSocket{}
	c := wrapNativeWebSocket(s, nil)
	c.receive("last")
	c.Close(1000, "done")
	c.Abort(errors.New("late"))
	if m, err := c.Read(t.Context()); err != nil || m.Text != "last" {
		t.Fatalf("queued message %q, %v", m.Text, err)
	}
	if _, err := c.Read(t.Context()); err != io.EOF {
		t.Fatal(err)
	}
}

func TestReplayableUploadOverrun(t *testing.T) {
	for _, length := range []int{0, 7, bodyWriteChunkBytes, bodyWriteChunkBytes * 2} {
		for _, extra := range []int{0, 1} {
			src := newFakeSource(int64(length), [][]byte{bytes.Repeat([]byte{'x'}, length+extra)}, nil)
			var out bytes.Buffer
			err := (&Request{Body: src}).write(t.Context(), &out, []byte("head"))
			if extra == 0 {
				if err != nil || out.Len() != length+4 {
					t.Errorf("valid %d: wrote %d, err %v", length, out.Len()-4, err)
				}
				continue
			}
			if err == nil || err.Error() != "HTTP request body stream exceeded its declared content length" {
				t.Errorf("overrun %d: %v", length, err)
			}
			if sent := out.Len() - 4; sent > 0 && (length <= bodyWriteChunkBytes || sent >= length) {
				t.Errorf("overrun %d: wrote %d body bytes", length, out.Len()-4)
			}
		}
	}
}

func TestNativeCancelReadAfterClose(t *testing.T) {
	for _, reason := range []error{nil, errors.New("cancel")} {
		c := wrapNativeWebSocket(&fakeNativeSocket{}, nil)
		c.receive("last")
		c.Close(1000, "done")
		c.CancelRead(reason)
		if _, err := c.Read(t.Context()); err != io.EOF {
			t.Fatalf("cancel %v: %v", reason, err)
		}
	}
}

func TestReplayableUploadOverrunNextRead(t *testing.T) {
	src := newFakeSource(bodyWriteChunkBytes, [][]byte{make([]byte, bodyWriteChunkBytes), {1}}, nil)
	var out bytes.Buffer
	err := (&Request{Body: src}).write(t.Context(), &out, nil)
	if err == nil || err.Error() != "HTTP request body stream exceeded its declared content length" || out.Len() != bodyWriteChunkBytes {
		t.Fatalf("wrote %d: %v", out.Len(), err)
	}
}

type shortUpload struct{ *fakeSource }

func (shortUpload) Open(context.Context) (io.ReadCloser, error) {
	return io.NopCloser(iotest.DataErrReader(bytes.NewBufferString("ab"))), nil
}

type refusingConn struct {
	net.Conn
	err error
}

func (c refusingConn) Write(data []byte) (int, error) {
	if string(data) == "ab" {
		return 0, c.err
	}
	return len(data), nil
}

func TestShortUploadWriteFailure(t *testing.T) {
	request, err := newFetchRequest("http://h/", FetchInit{Method: "POST", Body: shortUpload{newFakeSource(3, nil, nil)}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	writeErr := &net.OpError{Op: "write", Err: errors.New("write failed")}
	x := &exchange{ctx: t.Context()}
	x.gotHead.Store(true)
	w := http1Writer{x: x, conn: refusingConn{err: writeErr}}
	if err := w.send(request); err != writeErr {
		t.Fatalf("write error replaced by %v", err)
	}
}

func TestResponseWhileUploadAwaitingEOF(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := newFakeSource(bodyWriteChunkBytes, [][]byte{make([]byte, bodyWriteChunkBytes)}, nil)
		src.block = true
		client := pipeClient(t, func(conn net.Conn) {
			if _, err := readRequest(conn); err != nil {
				t.Error(err)
				return
			}
			io.WriteString(conn, "HTTP/1.1 204 No Content\r\n\r\n")
			io.Copy(io.Discard, conn)
		})
		ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
		defer cancel()
		r, err := client.Fetch(ctx, "http://h/", FetchInit{Method: "POST", Body: src})
		synctest.Wait()
		if ctx.Err() != nil || err != nil || r.Status != 204 || !src.isClosed() {
			t.Fatalf("ctx=%v fetch=%v response=%v closed=%v", ctx.Err(), err, r, src.isClosed())
		}
	})
}

type delayedUploadConn struct{ net.Conn }

func (c delayedUploadConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if string(p) == "ab" {
		time.Sleep(time.Millisecond)
	}
	return n, err
}

func TestFetchReusesConnectionsAfterUploadEOF(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var dials atomic.Int32
		client := NewClient(ClientOptions{Dial: func(context.Context, string, string) (net.Conn, error) {
			dials.Add(1)
			a, b := net.Pipe()
			go func() { defer b.Close(); reply("HTTP/1.1 204 No Content\r\n\r\n")(b) }()
			return delayedUploadConn{a}, nil
		}})
		defer client.CloseIdleConnections()
		body := NewPreparedBody(2, io.NopCloser(iotest.DataErrReader(bytes.NewBufferString("ab"))))
		for _, init := range []FetchInit{{Method: "POST", Body: body}, {}} {
			r, err := client.Fetch(t.Context(), "http://h/", init)
			if err != nil || r.Status != 204 {
				t.Fatalf("response=%v err=%v", r, err)
			}
		}
		if n := dials.Load(); n != 1 {
			t.Fatalf("used %d connections after final read with EOF", n)
		}
	})
}
