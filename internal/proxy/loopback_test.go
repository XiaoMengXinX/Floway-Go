package proxy

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy/shared"
)

const testUUID = "b831381d-6324-4d53-ad4f-8cda48b30811"

// protocolCase is a proxy protocol with a server for it.
type protocolCase struct {
	name   string
	accept func(net.Conn) (io.ReadWriter, error)
	config func(server shared.Server) shared.Config
	// waits is set if a dial takes until the server has answered.
	waits bool
	// stage is where the deadline of such a dial can strike, in bytes that the
	// server sends before.
	handshakeBytes int
}

func protocolCases() []protocolCase {
	user, password := "user", "pass"
	reality := newREALITYTestServer([]byte{0xab, 0x12, 0, 0, 0, 0, 0, 0})
	cases := []protocolCase{
		{name: "http", accept: acceptHTTPConnect("Basic dXNlcjpwYXNz"), handshakeBytes: 58, config: func(s shared.Server) shared.Config {
			return &shared.HTTP{Server: s, Username: &user, Password: &password}
		}},
		{name: "https", accept: overTLS(acceptHTTPConnect("")), waits: true, handshakeBytes: 900, config: func(s shared.Server) shared.Config {
			return &shared.HTTP{Server: s, TLS: true}
		}},
		{name: "socks5", accept: acceptSOCKS5(user, password), waits: true, handshakeBytes: 13, config: func(s shared.Server) shared.Config {
			return &shared.SOCKS5{Server: s, Username: &user, Password: &password}
		}},
		{name: "trojan", accept: acceptTrojan(password), waits: true, handshakeBytes: 900, config: func(s shared.Server) shared.Config {
			return &shared.Trojan{Server: s, Password: password}
		}},
		{name: "vless-tcp", accept: overTLS(acceptVLESS(testUUID)), waits: true, handshakeBytes: 900, config: func(s shared.Server) shared.Config {
			return &shared.VLESSTCP{Server: s, UUID: testUUID}
		}},
		{name: "vless-ws", accept: acceptVLESSWebSocket(testUUID), waits: true, handshakeBytes: 1100, config: func(s shared.Server) shared.Config {
			return &shared.VLESSWebSocket{Server: s, UUID: testUUID, Path: "/ws?ed=2048"}
		}},
		{name: "reality", accept: acceptREALITY(reality, testUUID), waits: true, handshakeBytes: 500, config: func(s shared.Server) shared.Config {
			return realityConfig(s, reality)
		}},
	}
	for method := range shadowsocksCiphers {
		cases = append(cases, protocolCase{name: method, accept: acceptShadowsocks(method, password), handshakeBytes: 60, config: func(s shared.Server) shared.Config {
			return &shared.Shadowsocks{Server: s, Method: method, Password: password}
		}})
	}
	for method, spec := range shadowsocks2022Ciphers {
		// Exercise both '+' and '/' in the standard Base64 alphabet.
		key := bytes.Repeat([]byte{0xfb, 0xff}, spec.keyBytes/2)
		cases = append(cases, protocolCase{name: method, accept: acceptShadowsocks2022(method, key), handshakeBytes: 60, config: func(s shared.Server) shared.Config {
			return &shared.Shadowsocks2022{Server: s, Method: method, PasswordBase64: base64.StdEncoding.EncodeToString(key)}
		}})
	}
	return cases
}

func realityConfig(server shared.Server, reality *realityTestServer) *shared.REALITY {
	shortID := hex.EncodeToString(reality.shortID)
	return &shared.REALITY{
		Server: server, UUID: testUUID, PublicKey: shared.EncodeBase64URL(reality.key.PublicKey().Bytes()),
		ServerName: "www.example.com", ShortID: &shortID,
	}
}

func upstreamTarget(useTLS bool) RequestTarget {
	target := RequestTarget{Target: Target{Host: "up.test", Port: 80}}
	if useTLS {
		target.Port, target.TLS = 443, true
	}
	return target
}

func within(t *testing.T, limit time.Duration, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()
	select {
	case <-done:
	case <-time.After(limit):
		t.Fatalf("%s takes too long", what)
	}
}

func TestRequestThroughEveryProtocol(t *testing.T) {
	body := bytes.Repeat([]byte("0123456789abcdef"), 9000) // several frames of every protocol
	for _, protocol := range protocolCases() {
		for _, useTLS := range []bool{false, true} {
			for _, slow := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/tls=%v/slow=%v", protocol.name, useTLS, slow), func(t *testing.T) {
					t.Parallel()
					server := startProxyServer(t, upstreamServer(t, useTLS), protocol.accept, func(s *proxyServer) { s.slow = slow })
					within(t, 20*time.Second, "the request", func() {
						request := &httpx.Request{Method: "POST", Path: "/a?b=c", Body: httpx.BytesBody(body)}
						response, err := RunRequest(context.Background(), protocol.config(server.address()), upstreamTarget(useTLS), request, Options{SocketDial: loopbackDial{}})
						if err != nil {
							t.Error(err)
							return
						}
						defer response.Body.Close()
						got, err := io.ReadAll(response.Body)
						if want := fmt.Sprintf("POST /a?b=c up.test %d %s", len(body), body); err != nil || string(got) != want {
							t.Errorf("got %d bytes (%v), want %d", len(got), err, len(want))
						}
					})
				})
			}
		}
	}
}

func TestWebSocketThroughProxy(t *testing.T) {
	// The upstream is the WebSocket server of the VLESS tests, which answers the
	// first message like a VLESS server.
	for _, direct := range []bool{false, true} {
		t.Run(fmt.Sprintf("direct=%v", direct), func(t *testing.T) {
			upstream := startProxyServer(t, upstreamServer(t, false), acceptVLESSWebSocket(testUUID), nil)
			server := startProxyServer(t, upstream.listener.Addr().String(), acceptSOCKS5("u", "p"), nil)
			target := RequestTarget{Target: Target{Host: "localhost", Port: upstream.address().Port}, TLS: true}
			username, password := "u", "p"
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			connect := func() (httpx.WebSocketConn, error) {
				options := Options{SocketDial: loopbackDial{}}
				if direct {
					return ConnectWebSocketDirect(ctx, target, &WebSocketRequest{Path: "/"}, options)
				}
				config := &shared.SOCKS5{Server: server.address(), Username: &username, Password: &password}
				return ConnectWebSocket(ctx, config, target, &WebSocketRequest{Path: "/"}, options)
			}
			conn, err := connect()
			if err != nil {
				t.Fatal(err)
			}
			cancel() // covers the handshake only
			id, _ := parseUUID(testUUID)
			if err := conn.SendBinary(context.Background(), buildVLESSHeader(id, target.Target)); err != nil {
				t.Fatal(err)
			}
			message, err := conn.Read(context.Background())
			if err != nil || string(message.Data) != "\x00\x03add" {
				t.Fatalf("got %q, %v", message.Data, err)
			}
			conn.Close(httpx.CloseNormal, "")
			if !upstream.clientsGone(5 * time.Second) {
				t.Error("the connection is still open")
			}
		})
	}
}

// stages returns up to 25 of the first n numbers of bytes that a server may
// send before it falls silent.
func stages(n int) []int {
	var all []int
	for i := 0; i < n; i += max(1, n/25) {
		all = append(all, i)
	}
	return all
}

func TestCancellationAtEveryStage(t *testing.T) {
	for _, protocol := range protocolCases() {
		for _, useTLS := range []bool{false, true} {
			for _, sent := range stages(protocol.handshakeBytes) {
				t.Run(fmt.Sprintf("%s/tls=%v/%d", protocol.name, useTLS, sent), func(t *testing.T) {
					t.Parallel()
					server := startProxyServer(t, upstreamServer(t, useTLS), protocol.accept, func(s *proxyServer) { s.budget = sent })
					ctx, cancel := context.WithCancelCause(context.Background())
					defer cancel(nil)
					reason := httpx.NewAbortError("client gone")
					go func() {
						select {
						case <-server.stalled:
							cancel(reason)
						case <-ctx.Done():
						}
					}()
					var err error
					within(t, 10*time.Second, "the request", func() {
						_, err = RunRequest(ctx, protocol.config(server.address()), upstreamTarget(useTLS), &httpx.Request{Method: "GET", Path: "/"}, Options{SocketDial: loopbackDial{}})
					})
					if !errors.Is(err, reason) {
						t.Errorf("got %v", err)
					}
					if !server.clientsGone(5 * time.Second) {
						t.Error("the connection is still open")
					}
				})
			}
		}
	}
}

func TestDeadlineAtEveryStage(t *testing.T) {
	timeout := int64(80)
	for _, protocol := range protocolCases() {
		if !protocol.waits {
			continue
		}
		// The end of the handshake does not have to be reached.
		for _, sent := range stages(protocol.handshakeBytes / 3) {
			t.Run(fmt.Sprintf("%s/%d", protocol.name, sent), func(t *testing.T) {
				t.Parallel()
				server := startProxyServer(t, upstreamServer(t, false), protocol.accept, func(s *proxyServer) { s.budget = sent })
				var err error
				within(t, 10*time.Second, "the request", func() {
					options := Options{SocketDial: loopbackDial{}, DialTimeoutMS: &timeout}
					_, err = RunRequest(context.Background(), protocol.config(server.address()), upstreamTarget(false), &httpx.Request{Method: "GET", Path: "/"}, options)
				})
				config := protocol.config(server.address())
				want := fmt.Sprintf("%s: dial to localhost:%d → up.test:80 exceeded deadline of 80ms", config.Kind(), config.Address().Port)
				if failure, ok := err.(*DialError); !ok || failure.Message != want || failure.Stage != StageTCPConnect {
					t.Errorf("got %v, want %s", err, want)
				}
				if !server.clientsGone(5 * time.Second) {
					t.Error("the connection is still open")
				}
			})
		}
	}
}

func TestDeadlineDoesNotCoverTheAnswer(t *testing.T) {
	timeout := int64(50)
	for _, protocol := range protocolCases() {
		if protocol.waits {
			continue
		}
		t.Run(protocol.name, func(t *testing.T) {
			t.Parallel()
			server := startProxyServer(t, upstreamServer(t, false), protocol.accept, func(s *proxyServer) { s.budget = 0 })
			ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
			defer cancel()
			options := Options{SocketDial: loopbackDial{}, DialTimeoutMS: &timeout}
			_, err := RunRequest(ctx, protocol.config(server.address()), upstreamTarget(false), &httpx.Request{Method: "GET", Path: "/"}, options)
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("got %v", err)
			}
		})
	}
}

func TestDirectRequestOwnsItsSocket(t *testing.T) {
	for _, useTLS := range []bool{false, true} {
		for _, end := range []string{"read", "close", "abort"} {
			t.Run(fmt.Sprintf("tls=%v/%s", useTLS, end), func(t *testing.T) {
				t.Parallel()
				// A server that forwards without a handshake shows when the client
				// closes the connection.
				server := startProxyServer(t, upstreamServer(t, useTLS), func(conn net.Conn) (io.ReadWriter, error) { return conn, nil },
					func(s *proxyServer) { s.hold = true })
				target := RequestTarget{Target: Target(Target{"localhost", server.address().Port}), TLS: useTLS}
				ctx, cancel := context.WithCancelCause(context.Background())
				defer cancel(nil)
				request := &httpx.Request{Method: "POST", Path: "/", Body: httpx.BytesBody(bytes.Repeat([]byte("x"), 1<<20))}
				response, err := RunDirectRequest(ctx, target, request, Options{SocketDial: loopbackDial{}})
				if err != nil {
					t.Fatal(err)
				}
				switch end {
				case "read":
					if _, err := io.ReadAll(response.Body); err != nil {
						t.Error(err)
					}
				case "close":
					response.Body.Close()
				case "abort":
					cancel(httpx.NewAbortError("gone"))
					if _, err := io.ReadAll(response.Body); err == nil {
						t.Error("the body ended regularly")
					}
				}
				if !server.clientsGone(5 * time.Second) {
					t.Error("the connection is still open")
				}
			})
		}
	}
}

// With HTTP CONNECT and SOCKS5, the socket of a plain request outlives the
// response, until the proxy does something.
func TestSocketAfterResponse(t *testing.T) {
	for _, protocol := range protocolCases() {
		if protocol.name != "http" && protocol.name != "socks5" {
			continue
		}
		for _, useTLS := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/tls=%v", protocol.name, useTLS), func(t *testing.T) {
				t.Parallel()
				server := startProxyServer(t, upstreamServer(t, useTLS), protocol.accept, func(s *proxyServer) { s.hold = true })
				response, err := RunRequest(context.Background(), protocol.config(server.address()), upstreamTarget(useTLS), &httpx.Request{Method: "GET", Path: "/"}, Options{SocketDial: loopbackDial{}})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := io.ReadAll(response.Body); err != nil {
					t.Fatal(err)
				}
				response.Body.Close()
				if closed := server.clientsGone(time.Second); closed != useTLS {
					t.Errorf("connection closed after a second: %v, want %v", closed, useTLS)
				}
				server.closeConnections()
				if !server.clientsGone(5 * time.Second) {
					t.Error("the connection is still open")
				}
			})
		}
	}
}

func TestRefusalBehindTLS(t *testing.T) {
	server := startProxyServer(t, "", acceptHTTPConnect("something else"), nil)
	_, err := RunRequest(context.Background(), &shared.HTTP{Server: server.address()}, upstreamTarget(true), &httpx.Request{Method: "GET", Path: "/"}, Options{SocketDial: loopbackDial{}})
	failure, ok := err.(*DialError)
	if !ok || failure.Stage != StageProxyHandshake || failure.Message != "CONNECT replied 407 Proxy Authentication Required" {
		t.Errorf("got %v (cause: %v)", err, errors.Unwrap(err))
	}
}

func TestProxyAddressedByIPOverTLS(t *testing.T) {
	for _, config := range []shared.Config{
		&shared.HTTP{Server: shared.Server{Host: "127.0.0.1", Port: 443}, TLS: true},
		&shared.VLESSTCP{Server: shared.Server{Host: "[::1]", Port: 443}, UUID: testUUID},
		&shared.VLESSWebSocket{Server: shared.Server{Host: "127.0.0.1", Port: 443}, UUID: testUUID, Path: "/"},
	} {
		_, err := RunRequest(context.Background(), config, upstreamTarget(false), &httpx.Request{Method: "GET", Path: "/"}, Options{SocketDial: loopbackDial{}})
		failure, ok := err.(*DialError)
		if want := fmt.Sprintf("tcp connect to %s:443 failed", config.Address().Host); !ok || failure.Message != want || failure.Stage != StageTCPConnect {
			t.Errorf("%s: got %v, want %s", config.Kind(), err, want)
		}
	}
}

// net.Pipe keeps separate writes in separate reads, which matters when
// CertificateVerify and Finished arrive together.
type pipeDial struct {
	loopbackDial
	client net.Conn
}

func (d pipeDial) Connect(ctx context.Context, _ string, _ int, _ bool) (platform.DialedSocket, error) {
	return httpx.NewConnStream(ctx, d.client), nil
}

func TestSS2022DelayedRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client, peer := net.Pipe()
		defer client.Close()
		const method = "2022-blake3-aes-128-gcm"
		key := bytes.Repeat([]byte{0xfb, 0xff}, 8)
		go func() {
			defer peer.Close()
			server, err := acceptShadowsocks2022(method, key)(peer)
			if err != nil {
				t.Error(err)
				return
			}
			if _, err := server.Write([]byte("ok")); err != nil {
				t.Error(err)
			}
		}()
		config := &shared.Shadowsocks2022{Method: method, PasswordBase64: base64.StdEncoding.EncodeToString(key)}
		conn, err := dial(t.Context(), config, upstreamTarget(false).Target, Options{SocketDial: pipeDial{client: client}})
		if err != nil {
			t.Fatal(err)
		}
		defer conn.stream.CancelRead(nil)
		synctest.Wait()
		time.Sleep(31 * time.Second)
		var data [2]byte
		if _, err = io.ReadFull(conn.stream, data[:]); err != nil {
			t.Errorf("read %q, %v", data, err)
		}
		if string(data[:]) != "ok" {
			t.Errorf("read %q, want ok", data)
		}
	})
}

func requestThroughREALITY(t *testing.T, accept func(net.Conn) (io.ReadWriter, error), reality *realityTestServer) error {
	t.Helper()
	client, peer := net.Pipe()
	defer client.Close()
	server := &proxyServer{upstream: upstreamServer(t, false), accept: accept, budget: -1}
	go server.serve(peer)
	config := realityConfig(shared.Server{Host: "localhost", Port: 443}, reality)
	var err error
	within(t, 10*time.Second, "the request", func() {
		var response *httpx.Response
		response, err = RunRequest(context.Background(), config, upstreamTarget(false), &httpx.Request{Method: "GET", Path: "/x"}, Options{SocketDial: pipeDial{client: client}})
		if err != nil {
			return
		}
		defer response.Body.Close()
		if got, readErr := io.ReadAll(response.Body); string(got) != "GET /x up.test 0 " {
			err = fmt.Errorf("got %q, %v", got, readErr)
		}
	})
	return err
}

func TestREALITYServers(t *testing.T) {
	const (
		rejected   = "REALITY: server HMAC-SHA512 over leaf pubkey did not match cert signatureValue"
		outerError = "REALITY outer tls handshake failed"
	)
	for _, test := range []struct {
		name      string
		configure func(*realityTestServer)
		want      string // the error
	}{
		{"AES-128", func(*realityTestServer) {}, ""},
		{"AES-256", func(s *realityTestServer) { s.suite = 0x1302 }, ""},
		{"ChaCha20", func(s *realityTestServer) { s.suite = 0x1303 }, ""},
		{"client certificate requested", func(s *realityTestServer) { s.requestClientCertificate = true }, ""},
		{"messages over several records", func(s *realityTestServer) { s.fragment = 7 }, ""},
		{"no certificate", func(s *realityTestServer) { s.omitCertificate = true }, "REALITY: server authentication missing"},
		{"wrong proof", func(s *realityTestServer) { s.wrongHMAC, s.separateFinished = true, true }, rejected},
		{"wrong proof at once", func(s *realityTestServer) { s.wrongHMAC = true }, rejected},
		{"Ed25519 signature", func(s *realityTestServer) { s.scheme, s.separateFinished = signatureEd25519, true }, ""},
		{"invalid CertificateVerify signature", func(s *realityTestServer) { s.certificateVerifyBody = append([]byte{8, 7, 0, 64}, make([]byte, 64)...) }, outerError},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			reality := newREALITYTestServer(make([]byte, 8))
			test.configure(reality)
			err := requestThroughREALITY(t, acceptREALITY(reality, testUUID), reality)
			if test.want == "" && err != nil || test.want != "" && (err == nil || err.Error() != test.want) {
				t.Errorf("got %v, want %q", err, test.want)
			}
		})
	}
}

func TestREALITYRejectsTLS12(t *testing.T) {
	body := append([]byte{0x03, 0x03}, bytes.Repeat([]byte{0xaa}, 32)...)
	body = append(body, 0, 0xc0, 0x2f, 0)
	msg := append([]byte{messageServerHello, 0, 0, byte(len(body))}, body...)
	flight := plainRecords{}.seal(recordHandshake, msg)
	r := newREALITYTestServer(make([]byte, 8))
	err := requestThroughREALITY(t, scriptedFlight(flight), r)
	var failure *DialError
	if !errors.As(err, &failure) || failure.Stage != StageOuterTLS ||
		failure.Cause == nil || failure.Cause.Error() != "Server selected an unsupported TLS version" {
		t.Fatalf("unexpected TLS 1.2 result: %v", err)
	}
}

func scriptedFlight(flight []byte) func(net.Conn) (io.ReadWriter, error) {
	return func(conn net.Conn) (io.ReadWriter, error) {
		header := make([]byte, recordHeaderBytes)
		if _, err := io.ReadFull(conn, header); err != nil {
			return nil, err
		}
		if _, err := io.CopyN(io.Discard, conn, int64(binary.BigEndian.Uint16(header[3:]))); err != nil {
			return nil, err
		}
		if _, err := conn.Write(flight); err != nil {
			return nil, err
		}
		io.Copy(io.Discard, conn)
		return nil, errProxyRefused
	}
}

func TestREALITYTLS13CertificateVerifyParsing(t *testing.T) {
	for _, test := range []struct {
		name string
		body []byte
		want string
	}{
		{"empty body", []byte{}, "Unsupported signature algorithm ''"},
		{"one byte 04", []byte{0x04}, "Unsupported signature algorithm '4'"},
		{"one byte 00", []byte{0x00}, "Unsupported signature algorithm '0'"},
		{"known scheme without length", []byte{0x08, 0x07}, "Offset is outside the bounds of the DataView"},
		{"known scheme partial length", []byte{0x08, 0x07, 0x00}, "Offset is outside the bounds of the DataView"},
		{"known scheme missing one byte", []byte{0x08, 0x07, 0x00, 0x01}, "malformed TLS handshake message of type 15"},
		{"known scheme missing two bytes", []byte{0x08, 0x07, 0x00, 0x02, 0x00}, "malformed TLS handshake message of type 15"},
		{"known scheme three byte signature", []byte{0x08, 0x07, 0x00, 0x03, 0x00, 0x00}, "malformed TLS handshake message of type 15"},
		{"unknown scheme", []byte{0x99, 0x99}, "Unsupported signature algorithm '153,153'"},
		{"unknown scheme with signature", []byte{0x99, 0x99, 0x00, 0x01, 0x00}, "Unsupported signature algorithm '153,153'"},
	} {
		t.Run(test.name, func(t *testing.T) {
			reality := newREALITYTestServer(make([]byte, 8))
			reality.certificateVerifyBody, reality.separateFinished = test.body, true
			err := requestThroughREALITY(t, acceptREALITY(reality, testUUID), reality)
			failure, ok := err.(*DialError)
			if !ok || failure.Stage != StageOuterTLS || failure.Message != "REALITY outer tls handshake failed" {
				t.Fatalf("got %v", err)
			}
			if failure.Cause == nil || failure.Cause.Error() != test.want {
				t.Errorf("cause %v, want %q", failure.Cause, test.want)
			}
		})
	}
	ecdsaKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ecdsaDER := issueCertificate(ecdsaKey.Public(), ecdsaKey).Certificate[0]
	for _, body := range [][]byte{
		{0x04, 0x03, 0x00, 0x00}, {0x04, 0x03, 0x00, 0x01, 0x00},
		{0x04, 0x03, 0x00, 0x00, 0x00}, {0x04, 0x03, 0x00, 0x01, 0x02},
		{0x04, 0x03, 0x00, 0x02, 0x00, 0x00},
	} {
		for _, split := range []bool{true, false} {
			reality := newREALITYTestServer(make([]byte, 8))
			reality.certificateVerifyBody, reality.certificateDER, reality.separateFinished = body, ecdsaDER, split
			err := requestThroughREALITY(t, acceptREALITY(reality, testUUID), reality)
			var failure *DialError
			if !errors.As(err, &failure) || failure.Stage != StageProxyHandshake || failure.Message != "REALITY: leaf cert is not Ed25519 (REALITY servers always present an Ed25519 leaf)" {
				t.Errorf("body %x: got %v", body, err)
				continue
			}
			if failure.Cause == nil || failure.Cause.Error() != "Ed25519 SPKI must be 44 bytes, got 91" {
				t.Errorf("body %x: cause %v", body, failure.Cause)
			}
		}
	}
}

func TestREALITYTLS13HandshakeRejections(t *testing.T) {
	for _, test := range []struct {
		name        string
		configure   func(*realityTestServer)
		wantMessage string
	}{
		{
			"invalid certificate DER",
			func(s *realityTestServer) { s.certificateDER, s.omitCertificateVerify = []byte{0}, true },
			"Unsupported certificate: ",
		},
		{
			"CertificateVerify without certificate",
			func(s *realityTestServer) { s.certificateVerifyOnly = true },
			"No certificates received",
		},
		{
			"CertificateVerify without signature length",
			func(s *realityTestServer) { s.certificateVerifyBody = []byte{0x08, 0x07} },
			"Offset is outside the bounds of the DataView",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			reality := newREALITYTestServer(make([]byte, 8))
			test.configure(reality)
			err := requestThroughREALITY(t, acceptREALITY(reality, testUUID), reality)
			failure, ok := err.(*DialError)
			if !ok || failure.Stage != StageOuterTLS || failure.Message != "REALITY outer tls handshake failed" {
				t.Fatalf("got %v", err)
			}
			if failure.Cause == nil || !strings.HasPrefix(failure.Cause.Error(), test.wantMessage) {
				t.Errorf("cause %v, want prefix %q", failure.Cause, test.wantMessage)
			}
			if _, isDial := failure.Cause.(*DialError); isDial {
				t.Errorf("cause is a ProxyDialError: %v", failure.Cause)
			}
		})
	}
}
