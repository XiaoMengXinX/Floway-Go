package server

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/netip"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

type socketFixture struct {
	net.Conn
	trace  func(...any)
	keep   func()
	closed chan struct{}
}

func (f *socketFixture) SetKeepAliveConfig(k net.KeepAliveConfig) error {
	if f.trace != nil {
		f.trace("keepAlive", k.Enable, k.Idle.Milliseconds())
	}
	if f.keep != nil {
		f.keep()
	}
	return nil
}

func (f *socketFixture) Close() error {
	if f.trace != nil {
		f.trace("destroy")
	}
	err := f.Conn.Close()
	close(f.closed)
	return err
}

func (f *socketFixture) Read(p []byte) (int, error) {
	if f.trace != nil {
		return 0, errors.New("later")
	}
	return f.Conn.Read(p)
}

type streamMock struct {
	action      string
	trace       func(...any)
	quietCancel bool
}

func (f *streamMock) Write(p []byte) (int, error) {
	if f.action == "socket error" {
		return 0, errors.New("socket")
	}
	if f.action == "prefix" {
		f.trace("prefix", p)
		if string(p) == "fail" {
			return 0, errors.New("write")
		}
	} else {
		f.trace("write", p)
		f.trace("flushed")
		if f.action == "write error" {
			return 0, errors.New("write")
		}
	}
	return len(p), nil
}

func (f *streamMock) Read([]byte) (int, error) { return 0, io.EOF }
func (f *streamMock) CancelRead(e error) {
	if !f.quietCancel {
		f.trace("cancel", eventError(e))
	}
}
func (f *streamMock) AbortWrite(e error) { f.trace("destroy", eventError(e)) }
func (f *streamMock) CloseWrite()        { f.trace("end") }

func vectorTLSOptions(o *jsonx.Object) httpx.TLSOptions {
	opts := httpx.TLSOptions{Host: nodeStr(o, "host")}
	if verifyHost, ok := o.String("verifyHost"); ok {
		opts.VerifyHost = &verifyHost
	}
	opts.Insecure, _ = o.Bool("insecure")
	list, _ := o.Array("alpn")
	for _, p := range list.All() {
		opts.ALPN = append(opts.ALPN, p.(string))
	}
	switch p := o.Field("prefix").(type) {
	case []byte:
		opts.Prefix = p
	case string:
		opts.Prefix = []byte(p)
	}
	return opts
}

func TestSocketLifecycle(t *testing.T) {
	t.Setenv("NODE_EXTRA_CA_CERTS", "")
	nodeVectors(t, "socketLifecycle", func(c *testvec.Case) {
		name := c.Field("name").(string)
		trace := [][]any{}
		add := func(items ...any) { trace = append(trace, items) }
		var result any = jsonx.Undefined
		var err error
		ctx, cancel := context.WithCancel(c.Context())
		defer cancel()
		switch c.Field("symbol") {
		case "socketToWritable":
			s := &nodeSocket{DuplexStream: &streamMock{action: name, trace: add}}
			switch name {
			case "abort error":
				s.AbortWrite(errors.New("x"))
			case "abort string":
				s.AbortWrite(errors.New("reason"))
			case "abort null":
				s.AbortWrite(nil)
			default:
				if _, err = s.Write([]byte{1}); err == nil {
					add("write complete")
					s.CloseWrite()
				}
			}

		case "startNodeTls":
			o := c.Arg(0).(*jsonx.Object)
			d := socketDial{tls: func(ctx context.Context, transport httpx.DuplexStream, opts httpx.TLSOptions) (httpx.DuplexStream, error) {
				var sni, alpn any
				if _, e := netip.ParseAddr(opts.Host); e != nil {
					sni = opts.Host
				}
				if opts.ALPN != nil {
					alpn = opts.ALPN
				}
				add("connect", *opts.VerifyHost, sni, alpn, !opts.Insecure, !opts.Insecure)
				if !opts.Insecure {
					add("identity", *opts.VerifyHost)
				}
				if o.Has("failure") {
					return nil, errors.New("handshake")
				}
				return transport, nil
			}}
			options := vectorTLSOptions(o)
			mock := &streamMock{action: "prefix", trace: add, quietCancel: string(options.Prefix) == "fail"}
			stream, e := d.StartTLS(ctx, mock, options)
			err = e
			if stream != nil {
				_, readable := any(stream).(io.Reader)
				_, writable := any(stream).(io.Writer)
				result = nodeObj("readable", readable, "writable", writable)
			}
		case "nodeSocketDial.connect":
			a, b := net.Pipe()
			defer a.Close()
			defer b.Close()
			mock := &socketFixture{Conn: a, trace: add, closed: make(chan struct{})}
			if name == "abort on ready" {
				mock.keep = cancel
			}
			d := socketDial{debug: func(prefix string, e error) { add(prefix, e.Error()) }}
			d.dial = func(got context.Context, network, address string) (net.Conn, error) {
				host, port, _ := net.SplitHostPort(address)
				if port != "443" {
					c.Errorf("port %s", port)
				}
				if name != "tls" {
					add("connect", host, 443, nil, true, got == ctx)
				}
				if name == "connect error" {
					return nil, errors.New("dial")
				}
				return mock, nil
			}
			d.tls = func(got context.Context, stream httpx.DuplexStream, opts httpx.TLSOptions) (httpx.DuplexStream, error) {
				add("connect", *opts.VerifyHost, 443, opts.Host, nil, got == ctx)
				return stream, nil
			}
			socket, e := d.Connect(ctx, "peer.test", 443, name == "tls")
			err = e
			if e == nil {
				add("returned")
				if strings.HasPrefix(name, "abort") {
					cancel()
				} else {
					socket.Read(make([]byte, 1))
					socket.Close()
				}
				<-mock.closed
			}
		}
		c.Diff("trace", c.Field("trace"), trace)
		c.Check(result, err)
	})
}

type echoConn struct {
	net.Conn
	bytes.Buffer
}

func (c *echoConn) Write(p []byte) (int, error) { return c.Buffer.Write(p) }
func (c *echoConn) Read(p []byte) (int, error)  { return c.Buffer.Read(p) }
func (c *echoConn) CloseWrite() error           { c.WriteString("after-fin"); return nil }
func (c *echoConn) Close() error                { return nil }

func TestNodeSocketDial(t *testing.T) {
	t.Setenv("NODE_EXTRA_CA_CERTS", "")
	cert := localTestCertificate(t)
	nodeVectors(t, "socketDial", func(c *testvec.Case) {
		ctx, cancel := context.WithCancelCause(c.Context())
		defer cancel(nil)
		if strings.HasPrefix(nodeStr(c.Raw, "abort"), "before") {
			cancel(errors.New("stop"))
		}
		if c.Field("symbol") == "startNodeTls" {
			checkStartTLS(c, ctx, cancel, cert)
			return
		}
		name := c.Field("name").(string)
		host := "127.0.0.1"
		if name == "bracketed IPv6 host" {
			host = "[::1]"
		}
		a, b := net.Pipe()
		defer b.Close()
		defer a.Close()
		mock := &socketFixture{Conn: a, closed: make(chan struct{})}
		d := socketDial{dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			if c.Raw.Has("target") {
				addr := netip.MustParseAddrPort(address)
				return nil, &net.OpError{Op: "dial", Addr: net.TCPAddrFromAddrPort(addr), Err: syscall.ECONNREFUSED}
			}
			if c.Raw.Has("peer") {
				return new(echoConn), nil
			}
			return mock, nil
		}}
		sock, err := d.Connect(ctx, host, 8080, c.Field("tls") == true)
		if err != nil {
			if e, ok := err.(*httpx.SystemError); ok {
				e.Message = strings.ReplaceAll(e.Message, ":8080", ":<port>")
			}
			c.Check(nil, err)
			return
		}
		defer sock.Close()
		switch {
		case c.Raw.Has("peer"):
			if _, err = sock.Write([]byte("ab")); err != nil {
				c.Fatal(err)
			}
			sock.CloseWrite()
			body, e := io.ReadAll(sock)
			c.Check(string(body), e)
		case strings.HasPrefix(name, "close"):
			sock.Close()
			sock.Close()
			_, e := sock.Read(make([]byte, 1))
			c.Check(testvec.AnyOrder(nodeObj("readError", networkErrorObject(e))), nil)
		case strings.HasPrefix(name, "abort after"):
			cancel(errors.New("stop"))
			<-mock.closed
			_, re := sock.Read(make([]byte, 1))
			_, we := sock.Write([]byte("a"))
			c.Check(testvec.AnyOrder(nodeObj("read", nodeObj("error", networkErrorObject(re)), "write", nodeObj("error", networkErrorObject(we)))), nil)
		default:
			c.Fatal("expected connection failure")
		}
	})
}

func localTestCertificate(t *testing.T) tls.Certificate {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour), DNSNames: []string{"a.test"}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func checkStartTLS(c *testvec.Case, ctx context.Context, cancel context.CancelCauseFunc, cert tls.Certificate) {
	a, b := net.Pipe()
	defer a.Close()
	name := c.Field("name").(string)
	opts, _ := c.Field("opts").(*jsonx.Object)
	options := vectorTLSOptions(opts)
	if opts == nil {
		options.Host = "a.test"
	}
	result := make(chan any, 1)
	go func() {
		defer b.Close()
		if len(options.Prefix) != 0 {
			prefix := make([]byte, len(options.Prefix))
			io.ReadFull(b, prefix)
			result <- nodeObj("startsWith", string(prefix))
		}
		switch name {
		case "startTls already aborted":
			return
		case "startTls against a plaintext peer":
			buf := make([]byte, 65536)
			n, _ := b.Read(buf)
			b.Write(buf[:n])
			io.Copy(io.Discard, b)
			return
		case "startTls peer closes during the handshake":
			b.Read(make([]byte, 65536))
			return
		case "startTls aborted during the handshake":
			b.Read(make([]byte, 65536))
			cancel(errors.New("stop"))
			return
		}
		peer := tls.Server(b, &tls.Config{Certificates: []tls.Certificate{cert}, NextProtos: []string{"h2", "http/1.1"}})
		if err := peer.Handshake(); err != nil {
			return
		}
		state := peer.ConnectionState()
		if len(options.Prefix) == 0 {
			sni, alpn := state.ServerName, state.NegotiatedProtocol
			if sni == "" {
				sni = "false"
			}
			if alpn == "" {
				alpn = "false"
			}
			result <- fmt.Sprintf("sni=%s alpn=%s %s", sni, alpn, strings.ReplaceAll(tls.VersionName(state.Version), "TLS ", "TLSv"))
		}
	}()
	stream, err := NodeSocketDial.StartTLS(ctx, httpx.NewConnStream(ctx, a), options)
	if err != nil {
		if e, ok := err.(*httpx.SystemError); ok && strings.HasPrefix(e.Code, "ERR_SSL_") {
			// OpenSSL prefixes diagnostics with the producing thread's ID.
			_, want, _ := strings.Cut(c.WantError().Message, ":")
			id, got, _ := strings.Cut(e.Message, ":")
			if !regexp.MustCompile("^[A-F0-9]{16}$").MatchString(id) {
				c.Errorf("invalid thread identifier %q", id)
			}
			c.Diff("message", want, got)
			c.Diff("code", c.WantError().Raw.Field("code"), e.Code)
			c.Diff("name", c.WantError().Name, e.Name)
			return
		}
		c.Check(nil, err)
		return
	}
	defer stream.AbortWrite(errors.New("done"))
	c.Check(<-result, nil)
}

func TestSocketNaturalCloseReleasesAbort(t *testing.T) {
	stream := &streamMock{action: "prefix", trace: func(...any) {}}
	s := &nodeSocket{DuplexStream: stream}
	stopped := false
	s.stop = func() bool { stopped = true; return true }
	s.Read(make([]byte, 1))
	s.CloseWrite()
	if !stopped {
		t.Fatal("abort callback still registered after both halves ended")
	}
}

func TestSocketCancelReadAfterEOFKeepsWriteOpen(t *testing.T) {
	var writes int
	stream := &halfCloseMock{writes: &writes}
	s := &nodeSocket{DuplexStream: stream}
	if _, err := s.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("read error = %v", err)
	}
	s.CancelRead(errors.New("late"))
	if stream.aborted {
		t.Fatal("write half aborted")
	}
	if _, err := s.Write([]byte{1}); err != nil {
		t.Fatalf("write failed: %v", err)
	}
	if writes != 1 {
		t.Fatalf("writes = %d", writes)
	}
}

type halfCloseMock struct {
	writes  *int
	aborted bool
}

func (h *halfCloseMock) Read([]byte) (int, error) { return 0, io.EOF }
func (h *halfCloseMock) Write(p []byte) (int, error) {
	*h.writes++
	return len(p), nil
}
func (h *halfCloseMock) CancelRead(error) {}
func (h *halfCloseMock) CloseWrite()      {}
func (h *halfCloseMock) AbortWrite(error) { h.aborted = true }

func TestStartTLSPrefixFailureCancelsRead(t *testing.T) {
	var reason error
	stream := &cancelRecordingMock{onCancel: func(err error) { reason = err }}
	_, err := NodeSocketDial.StartTLS(context.Background(), stream, httpx.TLSOptions{Host: "proxy.test", Prefix: []byte("fail")})
	if err == nil || err.Error() != "write" {
		t.Fatalf("err = %v", err)
	}
	if reason == nil || reason.Error() != "write" {
		t.Fatalf("cancel reason = %v", reason)
	}
}

type cancelRecordingMock struct{ onCancel func(error) }

func (c *cancelRecordingMock) Read([]byte) (int, error)  { return 0, io.EOF }
func (c *cancelRecordingMock) Write([]byte) (int, error) { return 0, errors.New("write") }
func (c *cancelRecordingMock) CancelRead(err error)      { c.onCancel(err) }
func (c *cancelRecordingMock) CloseWrite()               {}
func (c *cancelRecordingMock) AbortWrite(error)          {}

func issueTestCertificate(t *testing.T, template, parent *x509.Certificate, parentKey ed25519.PrivateKey) (*x509.Certificate, ed25519.PrivateKey) {
	t.Helper()
	publicKey, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if parentKey == nil {
		parentKey = key
	}
	der, err := x509.CreateCertificate(rand.Reader, template, parent, publicKey, parentKey)
	if err != nil {
		t.Fatal(err)
	}
	certificate, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return certificate, key
}

func testCertificateTemplate(serial int64, commonName string, isCA bool, notBefore, notAfter time.Time) *x509.Certificate {
	template := &x509.Certificate{
		SerialNumber: big.NewInt(serial),
		Subject:      pkix.Name{CommonName: commonName},
		NotBefore:    notBefore,
		NotAfter:     notAfter,
	}
	if isCA {
		template.IsCA = true
		template.BasicConstraintsValid = true
		template.KeyUsage = x509.KeyUsageCertSign | x509.KeyUsageCRLSign
	} else {
		template.DNSNames = []string{commonName}
		template.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
	}
	return template
}

func startTLSTestHandshake(t *testing.T, certificate tls.Certificate, roots *x509.CertPool) error {
	t.Helper()
	local, remote := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer remote.Close()
		server := tls.Server(remote, &tls.Config{Certificates: []tls.Certificate{certificate}})
		if server.Handshake() == nil {
			io.Copy(io.Discard, server)
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	stream, err := NodeSocketDial.StartTLS(ctx, httpx.NewConnStream(ctx, local), httpx.TLSOptions{Host: "a.test", RootCAs: roots})
	if stream != nil {
		stream.AbortWrite(errors.New("done"))
	} else {
		local.Close()
	}
	<-done
	return err
}

func TestStartTLSCertificateVerificationErrors(t *testing.T) {
	t.Setenv("NODE_EXTRA_CA_CERTS", "")
	now := time.Now()
	caTemplate := testCertificateTemplate(1, "Trusted CA", true, now.Add(-time.Hour), now.Add(time.Hour))
	ca, caKey := issueTestCertificate(t, caTemplate, caTemplate, nil)
	roots := x509.NewCertPool()
	roots.AddCert(ca)

	expiredTemplate := testCertificateTemplate(2, "a.test", false, now.Add(-2*time.Hour), now.Add(-time.Hour))
	expired, expiredKey := issueTestCertificate(t, expiredTemplate, ca, caKey)

	futureTemplate := testCertificateTemplate(6, "a.test", false, now.Add(time.Hour), now.Add(2*time.Hour))
	future, futureKey := issueTestCertificate(t, futureTemplate, ca, caKey)

	validTemplate := testCertificateTemplate(3, "a.test", false, now.Add(-time.Hour), now.Add(time.Hour))
	valid, validKey := issueTestCertificate(t, validTemplate, ca, caKey)

	otherCATemplate := testCertificateTemplate(4, "Unknown CA", true, now.Add(-time.Hour), now.Add(time.Hour))
	otherCA, otherCAKey := issueTestCertificate(t, otherCATemplate, otherCATemplate, nil)
	unknownTemplate := testCertificateTemplate(5, "a.test", false, now.Add(-time.Hour), now.Add(time.Hour))
	unknown, unknownKey := issueTestCertificate(t, unknownTemplate, otherCA, otherCAKey)
	otherIntermediateTemplate := testCertificateTemplate(7, "Unknown Intermediate", true, now.Add(-time.Hour), now.Add(time.Hour))
	otherIntermediate, otherIntermediateKey := issueTestCertificate(t, otherIntermediateTemplate, otherCA, otherCAKey)
	chainedTemplate := testCertificateTemplate(8, "a.test", false, now.Add(-time.Hour), now.Add(time.Hour))
	chained, chainedKey := issueTestCertificate(t, chainedTemplate, otherIntermediate, otherIntermediateKey)
	selfSignedTemplate := testCertificateTemplate(9, "a.test", false, now.Add(-time.Hour), now.Add(time.Hour))
	selfSigned, selfSignedKey := issueTestCertificate(t, selfSignedTemplate, selfSignedTemplate, nil)
	selfSignedKeyAgreementTemplate := testCertificateTemplate(11, "a.test", false, now.Add(-time.Hour), now.Add(time.Hour))
	selfSignedKeyAgreementTemplate.KeyUsage = x509.KeyUsageKeyAgreement
	selfSignedKeyAgreement, selfSignedKeyAgreementKey := issueTestCertificate(t, selfSignedKeyAgreementTemplate, selfSignedKeyAgreementTemplate, nil)
	selfSignedCAKeyAgreementTemplate := testCertificateTemplate(12, "Self-signed CA", true, now.Add(-time.Hour), now.Add(time.Hour))
	selfSignedCAKeyAgreementTemplate.KeyUsage = x509.KeyUsageKeyAgreement | x509.KeyUsageCRLSign
	selfSignedCAKeyAgreement, selfSignedCAKeyAgreementKey := issueTestCertificate(t, selfSignedCAKeyAgreementTemplate, selfSignedCAKeyAgreementTemplate, nil)
	selfSignedAnyEKUTemplate := testCertificateTemplate(13, "a.test", false, now.Add(-time.Hour), now.Add(time.Hour))
	selfSignedAnyEKUTemplate.KeyUsage = x509.KeyUsageDigitalSignature
	selfSignedAnyEKUTemplate.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageAny}
	selfSignedAnyEKU, selfSignedAnyEKUKey := issueTestCertificate(t, selfSignedAnyEKUTemplate, selfSignedAnyEKUTemplate, nil)
	trustedAnyEKUTemplate := testCertificateTemplate(14, "a.test", false, now.Add(-time.Hour), now.Add(time.Hour))
	trustedAnyEKUTemplate.KeyUsage = x509.KeyUsageDigitalSignature
	trustedAnyEKUTemplate.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageAny}
	trustedAnyEKU, trustedAnyEKUKey := issueTestCertificate(t, trustedAnyEKUTemplate, ca, caKey)
	trustedBadKeyUsageTemplate := testCertificateTemplate(15, "a.test", false, now.Add(-time.Hour), now.Add(time.Hour))
	trustedBadKeyUsageTemplate.KeyUsage = x509.KeyUsageCertSign | x509.KeyUsageCRLSign
	trustedBadKeyUsage, trustedBadKeyUsageKey := issueTestCertificate(t, trustedBadKeyUsageTemplate, ca, caKey)
	trustedKeyAgreementTemplate := testCertificateTemplate(16, "a.test", false, now.Add(-time.Hour), now.Add(time.Hour))
	trustedKeyAgreementTemplate.KeyUsage = x509.KeyUsageKeyAgreement
	trustedKeyAgreement, trustedKeyAgreementKey := issueTestCertificate(t, trustedKeyAgreementTemplate, ca, caKey)

	for _, tc := range []struct {
		name, code, message string
		certificate         tls.Certificate
	}{
		{"expired", "CERT_HAS_EXPIRED", "certificate has expired", tls.Certificate{Certificate: [][]byte{expired.Raw}, PrivateKey: expiredKey}},
		{"not yet valid", "CERT_NOT_YET_VALID", "certificate is not yet valid or the system clock is incorrect", tls.Certificate{Certificate: [][]byte{future.Raw}, PrivateKey: futureKey}},
		{"unknown issuer leaf only", "UNABLE_TO_VERIFY_LEAF_SIGNATURE", "unable to verify the first certificate; if the root CA is installed locally, try running Node.js with --use-system-ca", tls.Certificate{Certificate: [][]byte{unknown.Raw}, PrivateKey: unknownKey}},
		{"unknown issuer with intermediate", "UNABLE_TO_GET_ISSUER_CERT_LOCALLY", "unable to get local issuer certificate", tls.Certificate{Certificate: [][]byte{chained.Raw, otherIntermediate.Raw}, PrivateKey: chainedKey}},
		{"self-signed in chain", "SELF_SIGNED_CERT_IN_CHAIN", "self-signed certificate in certificate chain", tls.Certificate{Certificate: [][]byte{unknown.Raw, otherCA.Raw}, PrivateKey: unknownKey}},
		{"self-signed CA", "INVALID_PURPOSE", "unsuitable certificate purpose", tls.Certificate{Certificate: [][]byte{otherCA.Raw}, PrivateKey: otherCAKey}},
		{"self-signed leaf", "DEPTH_ZERO_SELF_SIGNED_CERT", "self-signed certificate; if the root CA is installed locally, try running Node.js with --use-system-ca", tls.Certificate{Certificate: [][]byte{selfSigned.Raw}, PrivateKey: selfSignedKey}},
		{"self-signed leaf key agreement", "DEPTH_ZERO_SELF_SIGNED_CERT", "self-signed certificate; if the root CA is installed locally, try running Node.js with --use-system-ca", tls.Certificate{Certificate: [][]byte{selfSignedKeyAgreement.Raw}, PrivateKey: selfSignedKeyAgreementKey}},
		{"self-signed CA key agreement", "DEPTH_ZERO_SELF_SIGNED_CERT", "self-signed certificate; if the root CA is installed locally, try running Node.js with --use-system-ca", tls.Certificate{Certificate: [][]byte{selfSignedCAKeyAgreement.Raw}, PrivateKey: selfSignedCAKeyAgreementKey}},
		{"self-signed leaf any extended key usage", "INVALID_PURPOSE", "unsuitable certificate purpose", tls.Certificate{Certificate: [][]byte{selfSignedAnyEKU.Raw}, PrivateKey: selfSignedAnyEKUKey}},
		{"trusted leaf any extended key usage", "INVALID_PURPOSE", "unsuitable certificate purpose", tls.Certificate{Certificate: [][]byte{trustedAnyEKU.Raw}, PrivateKey: trustedAnyEKUKey}},
		{"trusted leaf signing key usage", "INVALID_PURPOSE", "unsuitable certificate purpose", tls.Certificate{Certificate: [][]byte{trustedBadKeyUsage.Raw}, PrivateKey: trustedBadKeyUsageKey}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := startTLSTestHandshake(t, tc.certificate, roots)
			got, ok := err.(*httpx.SystemError)
			if !ok || got.Name != "Error" || got.Code != tc.code || got.Message != tc.message {
				t.Fatalf("error = %#v", err)
			}
		})
	}

	if err := startTLSTestHandshake(t, tls.Certificate{Certificate: [][]byte{valid.Raw}, PrivateKey: validKey}, roots); err != nil {
		t.Fatalf("valid certificate rejected: %v", err)
	}
	if err := startTLSTestHandshake(t, tls.Certificate{Certificate: [][]byte{trustedKeyAgreement.Raw}, PrivateKey: trustedKeyAgreementKey}, roots); err != nil {
		t.Fatalf("trusted key agreement certificate rejected: %v", err)
	}
}
