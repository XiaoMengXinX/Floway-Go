package server

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

const keepAliveInitialDelay = time.Minute

type socketDial struct {
	dial  httpx.DialFunc
	tls   func(context.Context, httpx.DuplexStream, httpx.TLSOptions) (httpx.DuplexStream, error)
	debug func(string, error)
}

var NodeSocketDial platform.SocketDial = socketDial{tls: httpx.StartNodeTLS, debug: socketDebug}

func socketDebug(msg string, err error) {
	if os.Getenv("FLOWAY_DEBUG_SOCKET") != "" {
		fmt.Fprintln(os.Stdout, msg, err)
	}
}

func socketAbort() error {
	return &httpx.SystemError{Name: "AbortError", Code: "ABORT_ERR", Message: "The operation was aborted"}
}

type nodeSocket struct {
	httpx.DuplexStream
	debug  func(string, error)
	prefix string
	once   sync.Once
	stop   func() bool

	mu        sync.Mutex
	readDone  bool
	writeDone bool
}

func (s *nodeSocket) report(err error) {
	if err != nil && err != io.EOF && s.debug != nil {
		s.once.Do(func() { s.debug(s.prefix, err) })
	}
}

func (s *nodeSocket) Read(buf []byte) (int, error) {
	n, err := s.DuplexStream.Read(buf)
	if errors.Is(err, io.EOF) {
		s.mu.Lock()
		s.readDone = true
		s.releaseIfDoneLocked()
		s.mu.Unlock()
	}
	s.report(err)
	return n, err
}

func (s *nodeSocket) Write(buf []byte) (int, error) {
	n, err := s.DuplexStream.Write(buf)
	s.report(err)
	return n, err
}

func (s *nodeSocket) releaseIfDoneLocked() {
	if !s.readDone || !s.writeDone || s.stop == nil {
		return
	}
	stop := s.stop
	s.stop = nil
	stop()
}

func (s *nodeSocket) CloseWrite() {
	s.mu.Lock()
	s.writeDone = true
	s.releaseIfDoneLocked()
	s.mu.Unlock()
	s.DuplexStream.CloseWrite()
}

func (s *nodeSocket) CancelRead(err error) {
	s.mu.Lock()
	if s.readDone {
		s.mu.Unlock()
		return
	}
	s.readDone = true
	s.mu.Unlock()
	s.DuplexStream.CancelRead(err)
	s.AbortWrite(err)
}
func (s *nodeSocket) stopContext() {
	s.mu.Lock()
	stop := s.stop
	s.stop = nil
	s.mu.Unlock()
	if stop != nil {
		stop()
	}
}

func (s *nodeSocket) AbortWrite(err error) {
	s.stopContext()
	if err == nil {
		err = errors.New("aborted")
	}
	s.DuplexStream.AbortWrite(err)
}

func (s *nodeSocket) Close() error {
	s.AbortWrite(socketAbort())
	return nil
}

func (d socketDial) Connect(ctx context.Context, host string, port int, useTLS bool) (platform.DialedSocket, error) {
	if ctx.Err() != nil {
		return nil, httpx.AbortReason(ctx)
	}
	host = platform.NormalizeDialHost(host)
	if _, err := netip.ParseAddr(host); useTLS && err == nil {
		return nil, &httpx.SystemError{Name: "TypeError", Code: "ERR_INVALID_ARG_VALUE", Message: "The property 'options.servername' Setting the TLS ServerName to an IP address is not permitted.. Received '" + host + "'"}
	}
	conn, err := httpx.DialTCP(ctx, d.dial, host, port)
	if err != nil {
		return nil, err
	}
	var transport httpx.DuplexStream = httpx.NewConnStream(context.WithoutCancel(ctx), conn)
	if useTLS {
		transport, err = d.handshake(ctx, transport, httpx.TLSOptions{Host: host})
		if err != nil {
			conn.Close()
			return nil, err
		}
	}
	if tcp, ok := conn.(interface {
		SetKeepAliveConfig(net.KeepAliveConfig) error
	}); ok {
		_ = tcp.SetKeepAliveConfig(net.KeepAliveConfig{Enable: true, Idle: keepAliveInitialDelay})
	}
	s := &nodeSocket{DuplexStream: transport, debug: d.debug, prefix: "[socket-dial] post-connect error:"}
	abort := func() { transport.AbortWrite(socketAbort()) }
	s.stop = context.AfterFunc(ctx, abort)
	if ctx.Err() != nil {
		abort()
	}
	return s, nil
}

func (d socketDial) StartTLS(ctx context.Context, transport httpx.DuplexStream, opts httpx.TLSOptions) (httpx.DuplexStream, error) {
	if ctx.Err() != nil {
		return nil, httpx.AbortReason(ctx)
	}
	if len(opts.Prefix) > 0 {
		if _, err := transport.Write(opts.Prefix); err != nil {
			transport.CancelRead(err)
			return nil, err
		}
		opts.Prefix = nil
	}
	stream, err := d.handshake(ctx, transport, opts)
	if err != nil {
		return nil, err
	}
	return &nodeSocket{DuplexStream: stream, debug: d.debug, prefix: "[tls-upgrade] post-handshake error:"}, nil
}

func (d socketDial) handshake(ctx context.Context, transport httpx.DuplexStream, opts httpx.TLSOptions) (httpx.DuplexStream, error) {
	opts.Host = platform.NormalizeDialHost(opts.Host)
	if opts.VerifyHost != nil {
		verifyHost := platform.NormalizeDialHost(*opts.VerifyHost)
		opts.VerifyHost = &verifyHost
	} else {
		host := opts.Host
		opts.VerifyHost = &host
	}
	if opts.RootCAs == nil && !opts.Insecure {
		opts.RootCAs = nodeRoots()
	}
	stream, err := d.tls(ctx, transport, opts)
	if err != nil {
		if ctx.Err() != nil {
			return nil, socketAbort()
		}
		return nil, tlsHandshakeError(err)
	}
	return stream, nil
}

// OpenSSL renders the native bytes of the reporting thread ID in hex.
func sslDiagnostic(message string) string {
	tid := currentThreadID()
	if tid == 0 {
		return message
	}
	var id [8]byte
	binary.NativeEndian.PutUint64(id[:], tid)
	return fmt.Sprintf("%X:%s", id, message)
}

func tlsHandshakeError(err error) error {
	e := &httpx.SystemError{Name: "Error", Cause: err}
	if verify, ok := errors.AsType[*httpx.CertificateVerifyError](err); ok {
		e.Code = verify.Code
		e.Message = verify.Message
		return e
	}
	switch {
	case errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF):
		e.Code = "ECONNRESET"
		e.Message = "Client network socket disconnected before secure TLS connection was established"
	case strings.Contains(err.Error(), "no application protocol"):
		e.Code = "ERR_SSL_TLSV1_ALERT_NO_APPLICATION_PROTOCOL"
		e.Message = sslDiagnostic("error:0A000460:SSL routines:ssl3_read_bytes:tlsv1 alert no application protocol:ssl/record/rec_layer_s3.c:921:SSL alert number 120\n")
	case strings.Contains(err.Error(), "unexpected handshake message") || strings.Contains(err.Error(), "unexpected message"):
		e.Code = "ERR_SSL_UNEXPECTED_MESSAGE"
		e.Message = sslDiagnostic("error:0A0000F4:SSL routines:ossl_statem_client_read_transition:unexpected message:ssl/statem/statem_clnt.c:408:\n")
	default:
		return err
	}
	return e
}
