package httpx

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"sync"
	"time"
)

// TLSOptions configures [StartTLS].
type TLSOptions struct {
	// Host is sent as SNI unless it is an IP address, and by default is the
	// identity that the certificate must match.
	Host string
	// VerifyHost, if non-nil, replaces Host as that identity. A pointer to an
	// empty string is an explicit identity that is not replaced by Host.
	VerifyHost *string
	// ALPN lists the offered protocols by preference.
	ALPN []string
	// Insecure disables all certificate checks.
	Insecure bool
	// Prefix is written before the handshake.
	Prefix []byte
	// RootCAs are the trusted roots; nil means the embedded ones. See
	// [NewTrustStore].
	RootCAs *x509.CertPool
	// CheckServerIdentity, if set, replaces the check that the leaf
	// certificate covers VerifyHost (or Host). The callback receives that
	// identity, which is not otherwise validated, and the leaf certificate;
	// a non-nil error rejects the handshake. It runs before chain validation,
	// which still runs when the callback accepts. Insecure skips the callback
	// along with all other checks.
	CheckServerIdentity func(identity string, certificate *x509.Certificate) error
	// CipherSuites lists the offered suites in preference order.
	CipherSuites []uint16
}

func (o *TLSOptions) config() (*tls.Config, error) {
	config := &tls.Config{
		ServerName:   o.Host,
		NextProtos:   o.ALPN,
		CipherSuites: o.CipherSuites,
		// The checks of crypto/tls differ from those of Node.js in which names
		// they accept, so that VerifyConnection takes their place.
		InsecureSkipVerify: true,
	}
	if _, err := parseHostIdentity(o.Host); err != nil {
		return nil, err
	}
	if o.Insecure {
		return config, nil
	}
	verifyHost := o.Host
	if o.VerifyHost != nil {
		verifyHost = *o.VerifyHost
	}
	var identity hostIdentity
	if o.CheckServerIdentity == nil {
		var err error
		if identity, err = parseHostIdentity(verifyHost); err != nil {
			return nil, err
		}
	}
	roots := o.RootCAs
	if roots == nil {
		var err error
		if roots, err = mozillaRoots(); err != nil {
			return nil, err
		}
	}
	check := o.CheckServerIdentity
	config.VerifyConnection = func(state tls.ConnectionState) error {
		intermediates := x509.NewCertPool()
		for _, certificate := range state.PeerCertificates[1:] {
			intermediates.AddCert(certificate)
		}
		leaf := state.PeerCertificates[0]
		if check != nil {
			if err := check(verifyHost, leaf); err != nil {
				return err
			}
		}
		if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, Intermediates: intermediates}); err != nil {
			return certificateVerifyError(err, state.PeerCertificates)
		}
		if !allowsSSLServerPurpose(leaf) {
			return &CertificateVerifyError{Code: "INVALID_PURPOSE", Message: "unsuitable certificate purpose"}
		}
		if check == nil {
			return identity.check(leaf)
		}
		return nil
	}
	return config, nil
}

// CertificateVerifyError reports a rejected peer certificate chain with the
// OpenSSL-style code and message that Node.js reports for it.
type CertificateVerifyError struct {
	Code    string
	Message string
	Cause   error
}

func (e *CertificateVerifyError) Error() string { return e.Message }
func (e *CertificateVerifyError) Unwrap() error { return e.Cause }

func certificateVerifyError(err error, peers []*x509.Certificate) error {
	if invalid, ok := errors.AsType[x509.CertificateInvalidError](err); ok {
		switch invalid.Reason {
		case x509.Expired:
			code, message := "CERT_HAS_EXPIRED", "certificate has expired"
			if invalid.Cert != nil && time.Now().Before(invalid.Cert.NotBefore) {
				code, message = "CERT_NOT_YET_VALID", "certificate is not yet valid or the system clock is incorrect"
			}
			return &CertificateVerifyError{Code: code, Message: message, Cause: err}
		case x509.IncompatibleUsage, x509.CANotAuthorizedForExtKeyUsage:
			return &CertificateVerifyError{Code: "INVALID_PURPOSE", Message: "unsuitable certificate purpose", Cause: err}
		}
	}
	if unknown, ok := errors.AsType[x509.UnknownAuthorityError](err); ok {
		code, message := "UNABLE_TO_GET_ISSUER_CERT_LOCALLY", "unable to get local issuer certificate"
		leaf := unknown.Cert
		if len(peers) > 0 {
			leaf = peers[0]
		}
		if leaf != nil && !allowsSSLServerPurpose(leaf) {
			return &CertificateVerifyError{Code: "INVALID_PURPOSE", Message: "unsuitable certificate purpose", Cause: err}
		}
		switch {
		case leaf != nil && isSelfSignedCertificate(leaf):
			code = "DEPTH_ZERO_SELF_SIGNED_CERT"
			message = "self-signed certificate; if the root CA is installed locally, try running Node.js with --use-system-ca"
		case chainEndsWithSelfSignedCertificate(peers):
			code = "SELF_SIGNED_CERT_IN_CHAIN"
			message = "self-signed certificate in certificate chain"
		case !hasPeerIssuer(peers):
			code = "UNABLE_TO_VERIFY_LEAF_SIGNATURE"
			message = "unable to verify the first certificate; if the root CA is installed locally, try running Node.js with --use-system-ca"
		}
		return &CertificateVerifyError{Code: code, Message: message, Cause: err}
	}
	return err
}

func allowsSSLServerPurpose(certificate *x509.Certificate) bool {
	if len(certificate.ExtKeyUsage) > 0 || len(certificate.UnknownExtKeyUsage) > 0 {
		allowed := false
		for _, usage := range certificate.ExtKeyUsage {
			if usage == x509.ExtKeyUsageServerAuth {
				allowed = true
				break
			}
		}
		if !allowed {
			return false
		}
	}
	if certificate.KeyUsage != 0 {
		if certificate.IsCA {
			return certificate.KeyUsage&(x509.KeyUsageDigitalSignature|x509.KeyUsageKeyAgreement) != 0
		}
		return certificate.KeyUsage&(x509.KeyUsageDigitalSignature|x509.KeyUsageKeyEncipherment|x509.KeyUsageKeyAgreement) != 0
	}
	return true
}

func isSelfSignedCertificate(certificate *x509.Certificate) bool {
	return bytes.Equal(certificate.RawIssuer, certificate.RawSubject) &&
		certificate.CheckSignature(certificate.SignatureAlgorithm, certificate.RawTBSCertificate, certificate.Signature) == nil
}

func chainEndsWithSelfSignedCertificate(peers []*x509.Certificate) bool {
	for i := 1; i < len(peers); i++ {
		if bytes.Equal(peers[i-1].RawIssuer, peers[i].RawSubject) && isSelfSignedCertificate(peers[i]) {
			return true
		}
	}
	return false
}

func hasPeerIssuer(peers []*x509.Certificate) bool {
	return len(peers) > 1 && bytes.Equal(peers[0].RawIssuer, peers[1].RawSubject)
}

// StartTLS performs a TLS client handshake over transport and returns the
// plaintext stream. ctx covers the handshake and the life of that stream. The
// end of the received data and giving up its read half both end transport as a
// whole. If the handshake fails, so does transport.
func StartTLS(ctx context.Context, transport DuplexStream, options TLSOptions) (DuplexStream, error) {
	return startTLS(ctx, transport, options, true)
}

// StartNodeTLS negotiates the platform TLS profile after the socket prefix.
func StartNodeTLS(ctx context.Context, transport DuplexStream, options TLSOptions) (DuplexStream, error) {
	return startTLS(ctx, transport, options, false)
}
func startTLS(ctx context.Context, transport DuplexStream, options TLSOptions, userspace bool) (DuplexStream, error) {
	if ctx.Err() != nil {
		return nil, AbortReason(ctx)
	}
	config, err := options.config()
	if err != nil {
		return nil, err
	}
	s := &tlsStream{transport: transport}
	var hello *helloConn
	if userspace {
		hello = &helloConn{transportConn: transportConn{transport}, prefix: options.Prefix}
		s.conn, err = userspaceClient(hello, config)
		if err != nil {
			return nil, err
		}
	} else {
		s.conn = tls.Client(transportConn{transport}, config)
	}
	s.mu.Lock()
	s.stop = context.AfterFunc(ctx, func() { s.fail(AbortReason(ctx)) })
	s.mu.Unlock()
	if err = s.conn.Handshake(); err != nil {
		if hello != nil && hello.writeFailed && s.stop() {
			transport.CancelRead(err)
			return nil, err
		}
		return nil, s.fail(err)
	}
	return s, nil
}

type tlsStream struct {
	transport DuplexStream
	conn      interface {
		io.ReadWriter
		Handshake() error
		CloseWrite() error
	}
	stop func() bool

	mu            sync.Mutex
	readCancelled bool
	failure       error
}

// fail tears down transport and returns the first error it was called with.
func (s *tlsStream) fail(reason error) error {
	s.mu.Lock()
	if s.failure == nil {
		s.failure = reason
	}
	reason = s.failure
	s.mu.Unlock()
	s.stop()
	s.transport.CancelRead(reason)
	s.transport.AbortWrite(reason)
	return reason
}

func (s *tlsStream) Read(p []byte) (int, error) {
	n, err := s.conn.Read(p)
	if n > 0 || err == nil {
		return n, nil
	}
	s.mu.Lock()
	failure, cancelled := s.failure, s.readCancelled
	s.mu.Unlock()
	switch {
	case cancelled:
		return 0, io.EOF
	case failure != nil:
		return 0, failure
	case err == io.EOF || err == io.ErrUnexpectedEOF:
		// Like Node.js, take the end of the connection for the end of the data
		// even without a close_notify alert.
		s.stop()
		s.transport.CloseWrite()
		return 0, io.EOF
	}
	return 0, s.fail(err)
}

func (s *tlsStream) Write(p []byte) (int, error) {
	n, err := s.conn.Write(p)
	if err != nil {
		err = s.fail(err)
	}
	return n, err
}

func (s *tlsStream) CancelRead(reason error) {
	s.mu.Lock()
	s.readCancelled = true
	s.mu.Unlock()
	s.stop()
	s.transport.CancelRead(reason)
	if reason == nil {
		s.transport.CloseWrite()
	} else {
		s.transport.AbortWrite(reason)
	}
}

func (s *tlsStream) CloseWrite() {
	_ = s.conn.CloseWrite()
	s.transport.CloseWrite()
}

func (s *tlsStream) AbortWrite(reason error) { s.transport.AbortWrite(reason) }

// transportConn lets crypto/tls use a DuplexStream. Deadlines are not needed:
// tearing down the stream interrupts every operation.
type transportConn struct{ DuplexStream }

func (c transportConn) Close() error {
	c.CancelRead(net.ErrClosed)
	c.AbortWrite(net.ErrClosed)
	return nil
}

func (transportConn) LocalAddr() net.Addr              { return transportAddr{} }
func (transportConn) RemoteAddr() net.Addr             { return transportAddr{} }
func (transportConn) SetDeadline(time.Time) error      { return nil }
func (transportConn) SetReadDeadline(time.Time) error  { return nil }
func (transportConn) SetWriteDeadline(time.Time) error { return nil }

type transportAddr struct{}

func (transportAddr) Network() string { return "stream" }
func (transportAddr) String() string  { return "stream" }
