package proxy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/cryptobyte"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy/shared"
)

// testCertificate is valid for localhost and 127.0.0.1.
var testCertificate = sync.OnceValue(func() tls.Certificate {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	return issueCertificate(key.Public(), key)
})

func issueCertificate(public, private any) tls.Certificate {
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		DNSNames: []string{"localhost", "up.test"}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
		IsCA: true, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, public, private)
	if err != nil {
		panic(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		panic(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: private, Leaf: leaf}
}

// loopbackDial connects like the server does. TLS to an IP address fails, as
// Node.js does not take one for a server name.
type loopbackDial struct{}

func (d loopbackDial) roots() *x509.CertPool {
	roots := x509.NewCertPool()
	roots.AddCert(testCertificate().Leaf)
	return roots
}

func (d loopbackDial) Connect(ctx context.Context, host string, port int, useTLS bool) (platform.DialedSocket, error) {
	host = platform.NormalizeDialHost(host)
	if _, isIP := parseIPLiteral(host); isIP && useTLS {
		return nil, &httpx.SystemError{Name: "TypeError", Code: "ERR_INVALID_ARG_VALUE", Message: "invalid servername"}
	}
	conn, err := httpx.DialTCP(ctx, nil, host, port)
	if err != nil {
		return nil, err
	}
	socket := httpx.NewConnStream(ctx, conn)
	if !useTLS {
		return socket, nil
	}
	stream, err := httpx.StartTLS(ctx, socket, httpx.TLSOptions{Host: host, RootCAs: d.roots()})
	if err != nil {
		return nil, err
	}
	return tlsSocket{stream, socket}, nil
}

type tlsSocket struct {
	httpx.DuplexStream
	socket *httpx.ConnStream
}

func (s tlsSocket) Close() error { return s.socket.Close() }

func (d loopbackDial) StartTLS(ctx context.Context, transport httpx.DuplexStream, options httpx.TLSOptions) (httpx.DuplexStream, error) {
	options.Host = platform.NormalizeDialHost(options.Host)
	options.RootCAs = d.roots()
	return httpx.StartTLS(ctx, transport, options)
}

// pacedConn is how a proxy server sends: byte by byte if slow is set, and
// nothing after budget bytes if that is not negative.
type pacedConn struct {
	net.Conn
	slow   bool
	budget int
	stall  func() // called when the budget is exhausted
}

func (c *pacedConn) Write(p []byte) (int, error) {
	for i := range p {
		if c.budget == 0 {
			c.stall()
			io.Copy(io.Discard, c.Conn) // until the client closes the connection
			return i, net.ErrClosed
		}
		if c.budget < 0 && (!c.slow || i > 2048) {
			n, err := c.Conn.Write(p[i:])
			return i + n, err
		}
		if _, err := c.Conn.Write(p[i : i+1]); err != nil {
			return i, err
		}
		if c.budget > 0 {
			c.budget--
		}
	}
	return len(p), nil
}

// proxyServer forwards a single connection to the mock upstream.
type proxyServer struct {
	listener net.Listener
	upstream string
	accept   func(conn net.Conn) (io.ReadWriter, error) // performs the handshake
	slow     bool
	budget   int
	// hold leaves connections open when the upstream has closed.
	hold bool

	stalled  chan struct{}
	stall    func()
	accepted chan struct{} // conn is ready, or Accept failed
	conn     net.Conn
	done     chan struct{} // the client handler has returned
}

func startProxyServer(t *testing.T, upstream string, accept func(net.Conn) (io.ReadWriter, error), configure func(*proxyServer)) *proxyServer {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &proxyServer{
		listener: listener, upstream: upstream, accept: accept, budget: -1,
		stalled: make(chan struct{}), accepted: make(chan struct{}), done: make(chan struct{}),
	}
	s.stall = sync.OnceFunc(func() { close(s.stalled) })
	if configure != nil {
		configure(s)
	}
	t.Cleanup(s.closeConnections)
	go func() {
		defer close(s.done)
		conn, err := listener.Accept()
		s.conn = conn
		close(s.accepted)
		if err == nil {
			s.serve(conn)
		}
	}()
	return s
}

func (s *proxyServer) closeConnections() {
	s.listener.Close()
	<-s.accepted
	if s.conn != nil {
		s.conn.Close()
	}
}

func (s *proxyServer) address() shared.Server {
	return shared.Server{Name: "test", Host: "localhost", Port: s.listener.Addr().(*net.TCPAddr).Port}
}

func (s *proxyServer) serve(conn net.Conn) {
	defer conn.Close()
	client, err := s.accept(&pacedConn{Conn: conn, slow: s.slow, budget: s.budget, stall: s.stall})
	if err != nil {
		return
	}
	upstream, err := net.Dial("tcp", s.upstream)
	if err != nil {
		return
	}
	defer upstream.Close()
	clientGone := make(chan struct{})
	go func() {
		defer close(clientGone)
		io.Copy(upstream, client)
		upstream.(*net.TCPConn).CloseWrite()
	}()
	io.Copy(client, upstream)
	if !s.hold {
		conn.Close()
	}
	<-clientGone
}

// clientsGone reports whether all clients close their connections in time.
func (s *proxyServer) clientsGone(timeout time.Duration) bool {
	s.listener.Close()
	select {
	case <-s.done:
		return true
	case <-time.After(timeout):
		return false
	}
}

// upstreamServer answers requests with their method, path, Host and body.
func upstreamServer(t *testing.T, useTLS bool) string {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if useTLS {
		listener = tls.NewListener(listener, &tls.Config{Certificates: []tls.Certificate{testCertificate()}})
	}
	server := &http.Server{ErrorLog: log.New(io.Discard, "", 0), Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		fmt.Fprintf(w, "%s %s %s %d ", r.Method, r.URL, r.Host, len(body))
		w.Write(body)
	})}
	go server.Serve(listener)
	t.Cleanup(func() { server.Close() })
	return listener.Addr().String()
}

// halves is a plaintext stream over the two directions of a connection.
type halves struct {
	io.Reader
	io.Writer
}

type readFunc func(p []byte) (int, error)

func (f readFunc) Read(p []byte) (int, error) { return f(p) }

type writeFunc func(p []byte) (int, error)

func (f writeFunc) Write(p []byte) (int, error) { return f(p) }

// chunked returns a reader of the chunks that next returns.
func chunked(next func() ([]byte, error)) io.Reader {
	var unread []byte
	return readFunc(func(p []byte) (int, error) {
		for len(unread) == 0 {
			var err error
			if unread, err = next(); err != nil {
				return 0, err
			}
		}
		n := copy(p, unread)
		unread = unread[n:]
		return n, nil
	})
}

var errProxyRefused = errors.New("refused")

func acceptHTTPConnect(authorization string) func(net.Conn) (io.ReadWriter, error) {
	return func(conn net.Conn) (io.ReadWriter, error) {
		reader := bufio.NewReader(conn)
		request, err := http.ReadRequest(reader)
		if err != nil {
			return nil, err
		}
		if request.Method != "CONNECT" || request.Header.Get("Proxy-Authorization") != authorization {
			io.WriteString(conn, "HTTP/1.1 407 Proxy Authentication Required\r\n\r\n")
			return nil, errProxyRefused
		}
		_, err = io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\nX-Proxy: test\r\n\r\n")
		return halves{reader, conn}, err
	}
}

// readSOCKSAddress skips an address and a port.
func readSOCKSAddress(r io.Reader, types addressTypes) error {
	kind := make([]byte, 1)
	if _, err := io.ReadFull(r, kind); err != nil {
		return err
	}
	length := map[byte]int{types.v4: 4, types.v6: 16}[kind[0]]
	if kind[0] == types.domain {
		if _, err := io.ReadFull(r, kind); err != nil {
			return err
		}
		length = int(kind[0])
	}
	_, err := io.CopyN(io.Discard, r, int64(length+2))
	return err
}

func acceptSOCKS5(username, password string) func(net.Conn) (io.ReadWriter, error) {
	return func(conn net.Conn) (io.ReadWriter, error) {
		reader := bufio.NewReader(conn)
		if _, err := io.ReadFull(reader, make([]byte, 4)); err != nil {
			return nil, err
		}
		conn.Write([]byte{5, 2})
		login := make([]byte, 3+len(username)+len(password))
		if _, err := io.ReadFull(reader, login); err != nil {
			return nil, err
		}
		if want := "\x01" + string(rune(len(username))) + username + string(rune(len(password))) + password; string(login) != want {
			conn.Write([]byte{1, 1})
			return nil, errProxyRefused
		}
		conn.Write([]byte{1, 0})
		if _, err := io.ReadFull(reader, make([]byte, 3)); err != nil {
			return nil, err
		}
		if err := readSOCKSAddress(reader, socksAddressTypes); err != nil {
			return nil, err
		}
		_, err := conn.Write([]byte{5, 0, 0, 3, 2, 'o', 'k', 1, 2})
		return halves{reader, conn}, err
	}
}

func newSalt(n int) []byte {
	salt := make([]byte, n)
	rand.Read(salt)
	return salt
}

func acceptShadowsocks(methodName, password string) func(net.Conn) (io.ReadWriter, error) {
	return func(conn net.Conn) (io.ReadWriter, error) {
		method := shadowsocksCiphers[methodName]
		key := evpBytesToKey([]byte(password), method.keyBytes)
		requests := &frameReader{exactReader: newExactReader(conn, "server")}
		salt, err := requests.read(method.keyBytes)
		if err != nil {
			return nil, err
		}
		requests.aeadSequence, _ = shadowsocksSequence(method, key, salt)
		plaintext := chunked(requests.readShadowsocksFrame)
		if err := readSOCKSAddress(plaintext, socksAddressTypes); err != nil {
			return nil, err
		}
		prefix := newSalt(method.keyBytes)
		replies, _ := shadowsocksSequence(method, key, prefix)
		return halves{plaintext, writeFunc(func(p []byte) (int, error) {
			for payload := range slices.Chunk(p, maxShadowsocksPayload) {
				if _, err := conn.Write(replies.sealFrame(prefix, payload)); err != nil {
					return 0, err
				}
				prefix = nil
			}
			return len(p), nil
		})}, nil
	}
}

func acceptShadowsocks2022(methodName string, key []byte) func(net.Conn) (io.ReadWriter, error) {
	return func(conn net.Conn) (io.ReadWriter, error) {
		method := shadowsocks2022Ciphers[methodName]
		requests := &frameReader{exactReader: newExactReader(conn, "server")}
		requestSalt, err := requests.read(method.keyBytes)
		if err != nil {
			return nil, err
		}
		requests.aeadSequence = shadowsocks2022Sequence(method, key, requestSalt)
		header, err := requests.readSealed(11)
		if err != nil {
			return nil, err
		}
		if _, err := requests.readSealed(int(binary.BigEndian.Uint16(header[9:]))); err != nil {
			return nil, err
		}
		prefix := newSalt(method.keyBytes)
		replies := shadowsocks2022Sequence(method, key, prefix)
		return halves{chunked(requests.readShadowsocks2022Frame), writeFunc(func(p []byte) (int, error) {
			for payload := range slices.Chunk(p, maxShadowsocks2022Payload) {
				var frame []byte
				if prefix != nil {
					header := binary.BigEndian.AppendUint64([]byte{responseHeaderType}, uint64(time.Now().Unix()))
					header = binary.BigEndian.AppendUint16(append(header, requestSalt...), uint16(len(payload)))
					frame = replies.seal(replies.seal(prefix, header), payload)
					prefix = nil
				} else {
					frame = replies.sealFrame(nil, payload)
				}
				if _, err := conn.Write(frame); err != nil {
					return 0, err
				}
			}
			return len(p), nil
		})}, nil
	}
}

// overTLS performs a TLS handshake first.
func overTLS(accept func(net.Conn) (io.ReadWriter, error)) func(net.Conn) (io.ReadWriter, error) {
	return func(conn net.Conn) (io.ReadWriter, error) {
		server := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{testCertificate()}})
		if err := server.Handshake(); err != nil {
			return nil, err
		}
		return accept(server)
	}
}

func acceptTrojan(password string) func(net.Conn) (io.ReadWriter, error) {
	return overTLS(func(conn net.Conn) (io.ReadWriter, error) {
		reader := bufio.NewReader(conn)
		login := make([]byte, 59)
		if _, err := io.ReadFull(reader, login); err != nil {
			return nil, err
		}
		if want := fmt.Sprintf("%x\r\n\x01", sha256.Sum224([]byte(password))); string(login) != want {
			return nil, errProxyRefused
		}
		if err := readSOCKSAddress(reader, socksAddressTypes); err != nil {
			return nil, err
		}
		_, err := io.ReadFull(reader, make([]byte, 2))
		return halves{reader, conn}, err
	})
}

func acceptVLESS(id string) func(net.Conn) (io.ReadWriter, error) {
	return func(conn net.Conn) (io.ReadWriter, error) { return vlessServer(conn, id) }
}

func vlessServer(stream io.ReadWriter, id string) (io.ReadWriter, error) {
	reader := bufio.NewReader(stream)
	head := make([]byte, 22)
	if _, err := io.ReadFull(reader, head); err != nil {
		return nil, err
	}
	raw, _ := parseUUID(id)
	if !bytes.Equal(head[1:17], raw) {
		return nil, errProxyRefused
	}
	// The port precedes the address, unlike in SOCKS.
	kind := head[21]
	length := map[byte]int{vlessAddressTypes.v4: 4, vlessAddressTypes.v6: 16}[kind]
	if kind == vlessAddressTypes.domain {
		size, err := reader.ReadByte()
		if err != nil {
			return nil, err
		}
		length = int(size)
	}
	if _, err := reader.Discard(length); err != nil {
		return nil, err
	}
	_, err := stream.Write([]byte{0, 3, 'a', 'd', 'd'})
	return halves{reader, stream}, err
}

func acceptVLESSWebSocket(id string) func(net.Conn) (io.ReadWriter, error) {
	return overTLS(func(conn net.Conn) (io.ReadWriter, error) {
		reader := bufio.NewReader(conn)
		request, err := http.ReadRequest(reader)
		if err != nil {
			return nil, err
		}
		digest := sha1.Sum([]byte(request.Header.Get("Sec-Websocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
		fmt.Fprintf(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n",
			base64.StdEncoding.EncodeToString(digest[:]))
		messages := chunked(func() ([]byte, error) { return readClientFrame(reader) })
		return vlessServer(halves{messages, writeFunc(func(p []byte) (int, error) {
			for payload := range slices.Chunk(p, 60000) {
				frame := append(binary.BigEndian.AppendUint16([]byte{0x82, 126}, uint16(len(payload))), payload...)
				if _, err := conn.Write(frame); err != nil {
					return 0, err
				}
			}
			return len(p), nil
		})}, id)
	})
}

func readClientFrame(r *bufio.Reader) ([]byte, error) {
	head := make([]byte, 2)
	if _, err := io.ReadFull(r, head); err != nil {
		return nil, err
	}
	length := int(head[1] & 0x7f)
	switch length {
	case 126:
		extended := make([]byte, 2)
		if _, err := io.ReadFull(r, extended); err != nil {
			return nil, err
		}
		length = int(binary.BigEndian.Uint16(extended))
	case 127:
		extended := make([]byte, 8)
		if _, err := io.ReadFull(r, extended); err != nil {
			return nil, err
		}
		length = int(binary.BigEndian.Uint64(extended))
	}
	data := make([]byte, 4+length)
	if _, err := io.ReadFull(r, data); err != nil {
		return nil, err
	}
	mask, payload := data[:4], data[4:]
	for i := range payload {
		payload[i] ^= mask[i%4]
	}
	if head[0]&0xf == 8 {
		return nil, io.EOF
	}
	return payload, nil
}

// realityTestServer is the server side of a REALITY handshake.
type realityTestServer struct {
	key     *ecdh.PrivateKey
	shortID []byte
	suite   uint16

	requestClientCertificate bool
	omitCertificate          bool
	omitCertificateVerify    bool
	certificateVerifyOnly    bool // sends CertificateVerify without Certificate
	certificateDER           []byte
	certificateVerifyBody    []byte
	wrongHMAC                bool
	scheme                   uint16 // of the CertificateVerify message
	fragment                 int    // splits messages over records of this size
	separateFinished         bool   // delivers Finished in a separate read
}

func newREALITYTestServer(shortID []byte) *realityTestServer {
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		panic(err)
	}
	return &realityTestServer{key: key, shortID: shortID, suite: 0x1301, scheme: signatureEd25519}
}

// realityServerConn is the plaintext of the server side.
type realityServerConn struct {
	conn      net.Conn
	reader    *bufio.Reader
	handshake *tls13Handshake // from the point of view of the client
}

func (s *realityServerConn) readRecord() (byte, []byte, error) {
	header := make([]byte, recordHeaderBytes)
	if _, err := io.ReadFull(s.reader, header); err != nil {
		return 0, nil, err
	}
	payload := make([]byte, binary.BigEndian.Uint16(header[3:]))
	if _, err := io.ReadFull(s.reader, payload); err != nil {
		return 0, nil, err
	}
	return s.handshake.out.open(header[0], payload)
}

func (s *realityServerConn) Write(p []byte) (int, error) {
	for content := range slices.Chunk(p, 16000) {
		if _, err := s.conn.Write(s.handshake.in.seal(recordApplicationData, content)); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

// updateKey announces and performs a change of the server's key.
func (s *realityServerConn) updateKey() error {
	if _, err := s.conn.Write(s.handshake.in.seal(recordHandshake, []byte{messageKeyUpdate, 0, 0, 1, 1})); err != nil {
		return err
	}
	return s.handshake.handleLater(messageKeyUpdate, nil)
}

func (r *realityTestServer) accept(conn net.Conn) (*realityServerConn, error) {
	c := &tlsClient{in: plainRecords{}, out: plainRecords{}}
	s := &realityServerConn{conn: conn, reader: bufio.NewReader(conn), handshake: &tls13Handshake{tlsClient: c}}
	_, hello, err := s.readRecord()
	if err != nil {
		return nil, err
	}
	hello = bytes.Clone(hello)
	random, sealed := hello[6:38], hello[sessionIDOffset:sessionIDOffset+sessionIDBytes]
	clientShare, _ := ecdh.X25519().NewPublicKey(hello[len(hello)-32:])
	secret, err := r.key.ECDH(clientShare)
	if err != nil {
		return nil, err
	}
	authKey, _ := hkdf.Key(sha256.New, secret, random[:20], "REALITY", 32)
	block, _ := aes.NewCipher(authKey)
	opener, _ := cipher.NewGCM(block)
	sessionID, err := opener.Open(nil, random[20:], sealed, buildREALITYAdditionalData(hello))
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(sessionID[8:16], r.shortID) {
		return nil, errProxyRefused
	}

	ephemeral, _ := ecdh.X25519().GenerateKey(rand.Reader)
	serverHello, _ := buildMessage(messageServerHello, func(b *cryptobyte.Builder) {
		b.AddUint16(versionTLS12)
		b.AddBytes(newSalt(32))
		b.AddUint8LengthPrefixed(func(b *cryptobyte.Builder) { b.AddBytes(sealed) })
		b.AddUint16(r.suite)
		b.AddUint8(0)
		b.AddUint16LengthPrefixed(func(b *cryptobyte.Builder) {
			b.AddBytes([]byte{0, extensionSupportedVersions, 0, 2, 3, 4, 0, extensionKeyShare, 0, 36, 0, groupX25519, 0, 32})
			b.AddBytes(ephemeral.PublicKey().Bytes())
		})
	})
	flight := plainRecords{}.seal(recordHandshake, serverHello)
	flight = append(flight, plainRecords{}.seal(recordChangeCipherSpec, []byte{1})...)
	c.transcript = append(hello, serverHello...)
	c.hello = &realityHello{keyShare: ephemeral}
	protocol, err := c.newTLS13Handshake(r.suite, clientShare.Bytes())
	if err != nil {
		return nil, err
	}
	h := protocol.(*tls13Handshake)
	s.handshake = h

	var messages []byte
	add := func(messageType byte, body []byte) {
		message, _ := buildMessage(messageType, func(b *cryptobyte.Builder) { b.AddBytes(body) })
		messages = append(messages, message...)
		h.transcript = append(h.transcript, message...)
	}
	add(messageEncryptedExtensions, []byte{0, 0})
	if r.requestClientCertificate {
		add(messageCertificateRequest, []byte{0, 0, 8, 0, 13, 0, 4, 0, 2, 4, 3})
	}
	sendCertificate := !r.omitCertificate && !r.certificateVerifyOnly
	sendCertificateVerify := (!r.omitCertificate && !r.omitCertificateVerify) || r.certificateVerifyOnly
	var private ed25519.PrivateKey
	if sendCertificate {
		var leaf []byte
		leaf, private = r.leaf(authKey)
		if r.certificateDER != nil {
			leaf = r.certificateDER
		}
		var body cryptobyte.Builder
		body.AddUint8(0)
		body.AddUint24LengthPrefixed(func(b *cryptobyte.Builder) {
			b.AddUint24LengthPrefixed(func(b *cryptobyte.Builder) { b.AddBytes(leaf) })
			b.AddUint16(0)
		})
		add(messageCertificate, body.BytesOrPanic())
	}
	if sendCertificateVerify {
		verifyBody := []byte{byte(r.scheme >> 8), byte(r.scheme), 0, 0}
		if private != nil {
			signature := ed25519.Sign(private, h.serverVerifyInput())
			verifyBody[3] = byte(len(signature))
			verifyBody = append(verifyBody, signature...)
		}
		if r.certificateVerifyBody != nil {
			verifyBody = r.certificateVerifyBody
		}
		add(messageCertificateVerify, verifyBody)
	}
	if r.separateFinished {
		flight = append(flight, h.in.seal(recordHandshake, messages)...)
		if _, err := conn.Write(flight); err != nil {
			return nil, err
		}
		flight, messages = nil, nil
	}
	add(messageFinished, h.verifyData(h.serverSecret))
	fragment := len(messages)
	if r.fragment > 0 {
		fragment = r.fragment
	}
	for part := range slices.Chunk(messages, fragment) {
		flight = append(flight, h.in.seal(recordHandshake, part)...)
	}
	if _, err := conn.Write(flight); err != nil {
		return nil, err
	}

	finished := h.transcript
	if r.requestClientCertificate {
		_, message, err := s.readRecord()
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(message, []byte{messageCertificate, 0, 0, 4, 0, 0, 0, 0}) {
			return nil, fmt.Errorf("client certificate %x", message)
		}
		h.transcript = append(bytes.Clone(h.transcript), message...)
	}
	want := h.verifyData(h.clientSecret)
	_, message, err := s.readRecord()
	if err != nil {
		return nil, err
	}
	if !hmac.Equal(message[messageHeaderBytes:], want) {
		return nil, errInvalidFinished
	}
	// Derive the final secrets as the client does, which sends its flight to
	// nowhere.
	h.transcript, h.certificateRequested = finished, false
	h.transport = discardStream{}
	return s, h.finish()
}

type discardStream struct{ httpx.DuplexStream }

func (discardStream) Write(p []byte) (int, error) { return len(p), nil }

// leaf returns a certificate with the proof of authKey as its signature.
func (r *realityTestServer) leaf(authKey []byte) ([]byte, ed25519.PrivateKey) {
	public, private, _ := ed25519.GenerateKey(rand.Reader)
	leaf := bytes.Clone(issueCertificate(public, private).Certificate[0])
	mac := hmac.New(sha512.New, authKey)
	mac.Write(public)
	copy(leaf[len(leaf)-sha512.Size:], mac.Sum(nil))
	if r.wrongHMAC {
		leaf[len(leaf)-1] ^= 1
	}
	return leaf, private
}

func acceptREALITY(server *realityTestServer, id string) func(net.Conn) (io.ReadWriter, error) {
	return func(conn net.Conn) (io.ReadWriter, error) {
		s, err := server.accept(conn)
		if err != nil {
			return nil, err
		}
		updated := false
		reader := chunked(func() ([]byte, error) {
			_, content, err := s.readRecord()
			return content, err
		})
		return vlessServer(halves{reader, writeFunc(func(p []byte) (int, error) {
			if !updated {
				updated = true
				ticket := []byte{messageNewSessionTicket, 0, 0, 2, 1, 2}
				if _, err := conn.Write(s.handshake.in.seal(recordHandshake, ticket)); err != nil {
					return 0, err
				}
				if err := s.updateKey(); err != nil {
					return 0, err
				}
			}
			return s.Write(p)
		})}, id)
	}
}
