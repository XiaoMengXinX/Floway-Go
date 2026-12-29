package httpx

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"syscall"
	"time"
)

// ConnStream is a [DuplexStream] over a network connection. The connection is
// closed once both halves have ended.
type ConnStream struct {
	conn net.Conn
	stop func() bool

	mu            sync.Mutex
	readCancelled bool
	readDone      bool
	writeDone     bool
	closed        bool
	failure       error // what Read and Write report once closed
}

// NewConnStream takes ownership of conn. When ctx is done, the connection is
// closed and pending operations fail with the abort reason.
func NewConnStream(ctx context.Context, conn net.Conn) *ConnStream {
	s := &ConnStream{conn: conn}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stop = context.AfterFunc(ctx, func() { s.close(AbortReason(ctx)) })
	return s
}

func (s *ConnStream) Read(p []byte) (int, error) {
	n, err := s.conn.Read(p)
	if n > 0 || err == nil {
		return n, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.readCancelled:
		return 0, io.EOF
	case s.closed:
		return 0, s.failure
	case err == io.EOF:
		s.readDone = true
		s.closeIfDoneLocked()
		return 0, io.EOF
	}
	return 0, ioError("read", err)
}

func (s *ConnStream) Write(p []byte) (int, error) {
	n, err := s.conn.Write(p)
	if err == nil {
		return n, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return n, s.failure
	}
	return n, ioError("write", err)
}

func (s *ConnStream) CancelRead(error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readDone {
		return
	}
	s.readCancelled, s.readDone = true, true
	s.closeIfDoneLocked()
	if !s.closed {
		_ = s.conn.SetReadDeadline(time.Unix(1, 0))
	}
}

func (s *ConnStream) CloseWrite() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.writeDone {
		return
	}
	s.writeDone = true
	s.closeIfDoneLocked()
	if conn, ok := s.conn.(interface{ CloseWrite() error }); ok && !s.closed {
		_ = conn.CloseWrite()
	}
}

// AbortWrite closes the connection as a whole.
func (s *ConnStream) AbortWrite(reason error) { s.close(reason) }

// Close closes the connection. It may be called at any time and repeatedly.
func (s *ConnStream) Close() error {
	s.close(net.ErrClosed)
	return nil
}

func (s *ConnStream) close(reason error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closeLocked(reason)
}

func (s *ConnStream) closeIfDoneLocked() {
	if s.readDone && s.writeDone {
		s.closeLocked(net.ErrClosed)
	}
}

func (s *ConnStream) closeLocked(reason error) {
	if s.closed {
		return
	}
	s.closed, s.failure = true, reason
	s.stop()
	_ = s.conn.Close()
}

// DialFunc opens a network connection, like [net.Dialer.DialContext].
type DialFunc func(ctx context.Context, network, address string) (net.Conn, error)

// DialTCP connects to host, a name or an IP address without brackets. Failures
// are worded as by Node.js, and a cancelled ctx yields its abort reason. A nil
// dial means a plain [net.Dialer].
func DialTCP(ctx context.Context, dial DialFunc, host string, port int) (net.Conn, error) {
	if ctx.Err() != nil {
		return nil, AbortReason(ctx)
	}
	if dial == nil {
		dial = new(net.Dialer).DialContext
	}
	conn, err := dial(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err == nil {
		return conn, nil
	}
	if ctx.Err() != nil {
		return nil, AbortReason(ctx)
	}
	if err, ok := errors.AsType[*net.DNSError](err); ok {
		code := "EAI_AGAIN"
		if err.IsNotFound {
			code = "ENOTFOUND"
		}
		return nil, &SystemError{"Error", code, "getaddrinfo " + code + " " + host, err}
	}
	if code := errnoCode(err); code != "" {
		message := "connect " + code
		if operation, ok := errors.AsType[*net.OpError](err); ok && operation.Addr != nil {
			message += " " + nodeAddress(operation.Addr.String())
		}
		return nil, &SystemError{"Error", code, message, err}
	}
	return nil, err
}

// nodeAddress rewrites [::1]:80 to ::1:80.
func nodeAddress(address string) string {
	if parsed, err := netip.ParseAddrPort(address); err == nil {
		return parsed.Addr().String() + ":" + strconv.Itoa(int(parsed.Port()))
	}
	return address
}

func ioError(operation string, err error) error {
	if code := errnoCode(err); code != "" {
		return &SystemError{"Error", code, operation + " " + code, err}
	}
	return err
}

func errnoCode(err error) string {
	errno, _ := errors.AsType[syscall.Errno](err)
	switch errno {
	case syscall.ECONNREFUSED:
		return "ECONNREFUSED"
	case syscall.ECONNRESET:
		return "ECONNRESET"
	case syscall.ECONNABORTED:
		return "ECONNABORTED"
	case syscall.EPIPE:
		return "EPIPE"
	case syscall.ETIMEDOUT:
		return "ETIMEDOUT"
	case syscall.EHOSTUNREACH:
		return "EHOSTUNREACH"
	case syscall.ENETUNREACH:
		return "ENETUNREACH"
	case syscall.EADDRNOTAVAIL:
		return "EADDRNOTAVAIL"
	}
	return ""
}
