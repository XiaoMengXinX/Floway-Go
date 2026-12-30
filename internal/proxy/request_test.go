package proxy

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy/shared"
)

type countingSocket struct {
	*fakeSocket
	closes int
}

func (s *countingSocket) Close() error {
	s.closes++
	return s.fakeSocket.Close()
}

func TestResponseAbortClosesSocketOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		socket := &countingSocket{fakeSocket: newFakeSocket(context.Background(), &recorder{})}
		response := &httpx.Response{Body: io.NopCloser(strings.NewReader("data"))}
		owned := closeSocketWithResponse(ctx, response, socket)
		cancel()
		synctest.Wait()
		if socket.closes != 1 {
			t.Fatalf("Close called %d times after abort", socket.closes)
		}
		owned.Body.Close()
		if socket.closes != 1 {
			t.Errorf("Close called %d times after body close", socket.closes)
		}
	})
}

func TestExplicitEmptyTLSNames(t *testing.T) {
	for _, test := range []struct {
		name                     string
		sni, verifyHost          *string
		wantHost, wantVerifyHost string
	}{
		{"empty SNI", new(""), nil, "", ""},
		{"empty verifyHost", nil, new(""), "up.test", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			failure := errors.New("stop at StartTLS")
			dial := &fakeDial{recorder: &recorder{}, startTLSError: failure}
			target := upstreamTarget(true)
			target.SNI, target.VerifyHost = test.sni, test.verifyHost
			_, err := RunDirectRequest(t.Context(), target, &httpx.Request{Method: "GET", Path: "/"}, Options{SocketDial: dial})
			if !errors.Is(err, failure) {
				t.Fatal(err)
			}
			for _, e := range dial.recorder.take() {
				if options, ok := e.value.(httpx.TLSOptions); ok {
					verifyHost := ""
					if options.VerifyHost != nil {
						verifyHost = *options.VerifyHost
					}
					if options.Host != test.wantHost || options.VerifyHost == nil || verifyHost != test.wantVerifyHost {
						t.Errorf("got host %q, verifyHost %v", options.Host, options.VerifyHost)
					}
					return
				}
			}
			t.Fatal("missing StartTLS")
		})
	}
}

type blockingReadCloser struct {
	started chan struct{}
	unblock chan struct{}
}

func (b *blockingReadCloser) Read([]byte) (int, error) {
	close(b.started)
	<-b.unblock
	return 0, io.EOF
}

func (b *blockingReadCloser) Close() error { return nil }

func TestResponseAbortPendingRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		socket := &countingSocket{fakeSocket: newFakeSocket(context.Background(), &recorder{})}
		body := &blockingReadCloser{started: make(chan struct{}), unblock: make(chan struct{})}
		owned := closeSocketWithResponse(ctx, &httpx.Response{Body: body}, socket)
		errCh := make(chan error, 1)
		go func() {
			_, err := owned.Body.Read(make([]byte, 1))
			errCh <- err
		}()
		<-body.started
		cancel()
		synctest.Wait()
		close(body.unblock)
		err := <-errCh
		if system, ok := err.(*httpx.SystemError); !ok || system.Name != "AbortError" || system.Code != "ABORT_ERR" || system.Message != "The operation was aborted" {
			t.Errorf("error = %#v", err)
		}
	})
}

func TestResponsePreAbortedWrapsBody(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	socket := &countingSocket{fakeSocket: newFakeSocket(context.Background(), &recorder{})}
	response := &httpx.Response{Body: io.NopCloser(strings.NewReader("data"))}
	owned := closeSocketWithResponse(ctx, response, socket)
	if owned == response {
		t.Error("returned the original response")
	}
	if socket.closes != 1 {
		t.Errorf("Close called %d times before returning", socket.closes)
	}
	buf := make([]byte, 4)
	if n, err := owned.Body.Read(buf); n != 0 || err == nil {
		t.Fatalf("read %q, %v", buf[:n], err)
	} else if system, ok := err.(*httpx.SystemError); !ok || system.Name != "AbortError" || system.Code != "ABORT_ERR" || system.Message != "The operation was aborted" {
		t.Errorf("error = %#v", err)
	}
	owned.Body.Close()
	if socket.closes != 1 {
		t.Errorf("Close called %d times after body close", socket.closes)
	}
}

func TestREALITYServerNameEncoding(t *testing.T) {
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	build := func(name string) ([]byte, error) {
		return buildClientHello(make([]byte, 32), make([]byte, 32), key.PublicKey(), name)
	}
	hello, err := build("münchen.de")
	if err != nil {
		t.Fatal(err)
	}
	if want := []byte("m\xfcnchen.de"); !bytes.Contains(hello, want) {
		t.Errorf("ClientHello does not contain SNI %x", want)
	}
	if _, err := build("名.com"); err == nil || err.Error() != "Invalid ASCII character at index 0: 名" {
		t.Errorf("invalid SNI = %v", err)
	}
	for _, name := range []string{"+", "-", "+."} {
		hello, err := build(name)
		if err != nil {
			t.Errorf("%q: %v", name, err)
			continue
		}
		extension := []byte{0, 0, 0, byte(5 + len(name)), 0, byte(3 + len(name)), 0, 0, byte(len(name))}
		if !bytes.Contains(hello, append(extension, name...)) {
			t.Errorf("%q: SNI extension missing", name)
		}
	}
	dial := &fakeDial{recorder: &recorder{}}
	config := &shared.REALITY{
		Server: shared.Server{Host: "proxy.example", Port: 443}, UUID: testUUID,
		PublicKey: shared.EncodeBase64URL(make([]byte, 32)), ServerName: "名.com",
	}
	_, err = RunRequest(t.Context(), config, upstreamTarget(false), &httpx.Request{Method: "GET", Path: "/"}, Options{SocketDial: dial})
	failure, ok := err.(*DialError)
	if !ok || failure.Stage != StageOuterTLS || failure.Cause == nil || failure.Cause.Error() != "Invalid ASCII character at index 0: 名" {
		t.Errorf("error = %v", err)
	}
}

func TestTLS12CertificateRequestFlight(t *testing.T) {
	keyShare, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serverKey, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rec := &recorder{}
	socket := newFakeSocket(context.Background(), rec)
	client := &tlsClient{
		transport: socket, rand: rand.Reader, in: plainRecords{}, out: plainRecords{},
		hello: &realityHello{random: make([]byte, 32), keyShare: keyShare},
	}
	handshake := &tls12Handshake{
		tlsClient: client, suite: tls12Suites[0xc02f], serverRandom: make([]byte, 32),
		leaf: []byte{1}, serverShare: serverKey.PublicKey().Bytes(),
	}
	if err := handshake.handle(messageCertificateRequest, tlsHandshakeMessage(messageCertificateRequest, nil)); err != nil {
		t.Fatal(err)
	}
	if err := handshake.answer(); err != nil {
		t.Fatal(err)
	}
	var types []byte
	for transcript := handshake.transcript; len(transcript) >= messageHeaderBytes; {
		length := int(transcript[1])<<16 | int(transcript[2])<<8 | int(transcript[3])
		types = append(types, transcript[0])
		transcript = transcript[messageHeaderBytes+length:]
	}
	if want := []byte{messageCertificateRequest, messageClientKeyExchange, messageFinished}; !bytes.Equal(types, want) {
		t.Errorf("transcript messages %v, want %v", types, want)
	}
	var wrote []byte
	for _, event := range rec.take() {
		if event.name == "clientWrite" {
			wrote = append(wrote, event.value.([]byte)[0])
		}
	}
	if !bytes.Equal(wrote, []byte{recordHandshake, recordChangeCipherSpec, recordHandshake}) {
		t.Errorf("record types %v", wrote)
	}
}

func TestSS2022UnknownMethod(t *testing.T) {
	for _, test := range []struct {
		name, psk, want string
	}{
		{"empty", "", "SS2022: PSK is 0 bytes, expected undefined"},
		{"non-empty", base64.StdEncoding.EncodeToString(make([]byte, 16)), "SS2022: PSK is 16 bytes, expected undefined"},
	} {
		t.Run(test.name, func(t *testing.T) {
			dial := &fakeDial{recorder: &recorder{}}
			config := &shared.Shadowsocks2022{Server: shared.Server{Host: "proxy.example", Port: 8388}, Method: "bogus", PasswordBase64: test.psk}
			_, err := RunRequest(t.Context(), config, upstreamTarget(false), &httpx.Request{Method: "GET", Path: "/"}, Options{SocketDial: dial})
			failure, ok := err.(*DialError)
			if !ok || failure.Stage != StageConfig || failure.Message != test.want {
				t.Errorf("error = %v, want %q", err, test.want)
			}
			for _, event := range dial.recorder.take() {
				if event.name == "connect" {
					t.Error("connected before rejecting the method")
				}
			}
		})
	}
}

func TestInnerTLSWrappedDialError(t *testing.T) {
	wrapper := fmt.Errorf("wrapper: %w", newDialError(StageConfig, "nested", nil))
	dial := &fakeDial{recorder: &recorder{}, startTLSError: wrapper}
	_, err := RunDirectRequest(t.Context(), upstreamTarget(true), &httpx.Request{}, Options{SocketDial: dial})
	if e, ok := err.(*DialError); !ok || e.Stage != StageInnerTLS || e.Cause != wrapper || !e.TransportFailure() {
		t.Fatal(err)
	}
}

func TestConnectStatusDigits(t *testing.T) {
	if err := checkConnectHead([]byte("HTTP/1.1 099 Nope")); err == nil || err.Error() != "CONNECT replied 099 Nope" {
		t.Fatal(err)
	}
}

type delayedSocket struct {
	*fakeSocket
	unblock chan struct{}
	started atomic.Bool
}

func (s *delayedSocket) Close() error {
	s.started.Store(true)
	<-s.unblock
	return s.fakeSocket.Close()
}

type delayedDial struct {
	*fakeDial
	conn *delayedSocket
}

func (d delayedDial) Connect(context.Context, string, int, bool) (platform.DialedSocket, error) {
	return d.conn, nil
}

func TestDelayedSocketClose(t *testing.T) {
	for _, mode := range []string{"direct", "proxy", "handshake", "empty", "eof"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				socket := &delayedSocket{fakeSocket: newFakeSocket(t.Context(), &recorder{}), unblock: make(chan struct{})}
				defer close(socket.unblock)
				var returned bool
				go func() {
					switch mode {
					case "direct", "proxy":
						dial := delayedDial{&fakeDial{recorder: &recorder{}, startTLSError: io.ErrUnexpectedEOF}, socket}
						options := Options{SocketDial: dial}
						var err error
						if mode == "direct" {
							_, err = RunDirectRequest(t.Context(), upstreamTarget(true), &httpx.Request{}, options)
						} else {
							config := &shared.HTTP{Server: shared.Server{Host: "proxy.test", Port: 80}}
							_, err = RunRequest(t.Context(), config, upstreamTarget(true), &httpx.Request{}, options)
						}
						returned = errors.Is(err, io.ErrUnexpectedEOF)
					case "handshake":
						_, err := negotiate(socket, func() (httpx.DuplexStream, error) { return nil, io.ErrUnexpectedEOF })
						returned = err == io.ErrUnexpectedEOF
					case "empty":
						returned = closeSocketWithResponse(t.Context(), &httpx.Response{}, socket) != nil
					case "eof":
						r := closeSocketWithResponse(t.Context(), &httpx.Response{Body: io.NopCloser(strings.NewReader(""))}, socket)
						_, err := r.Body.Read(make([]byte, 1))
						returned = err == io.EOF
					}
				}()
				synctest.Wait()
				if !returned || !socket.started.Load() {
					t.Fatalf("returned=%v started=%v", returned, socket.started.Load())
				}
			})
		})
	}
}

func TestAbortBeforeBufferedBodyEOF(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	socket := newFakeSocket(context.Background(), &recorder{})
	owned := closeSocketWithResponse(ctx, &httpx.Response{Body: io.NopCloser(strings.NewReader("body"))}, socket)
	cancel()
	defer owned.Body.Close()
	_, err := io.ReadAll(owned.Body)
	if e, ok := err.(*httpx.SystemError); !ok || e.Code != "ABORT_ERR" {
		t.Fatalf("got %v", err)
	}
}

func TestResponseAbortWithBufferedBytes(t *testing.T) {
	for _, tc := range []struct {
		wire, prefix string
		complete     bool
	}{
		{"Content-Length: 3\r\n\r\nab", "ab", false},
		{"Content-Length: 3\r\n\r\nabc", "abc", true},
		{"Transfer-Encoding: chunked\r\n\r\n3\r\nabc\r\n0\r\n\r\n", "abc", false},
		{"Connection: close\r\n\r\nabc", "abc", false},
	} {
		for _, before := range []bool{false, true} {
			ctx, cancel := context.WithCancel(t.Context())
			s := newFakeSocket(t.Context(), &recorder{})
			s.push([]byte("HTTP/1.1 200 OK\r\n"+tc.wire), nil)
			raw, err := httpx.ParseResponse(ctx, s)
			if err != nil {
				cancel()
				t.Fatal(err)
			}
			response, err := raw.ToResponse(nil)
			if err != nil {
				cancel()
				t.Fatal(err)
			}
			if before {
				cancel()
			}
			r := closeSocketWithResponse(ctx, response, s)
			cancel()
			data, err := io.ReadAll(r.Body)
			r.Body.Close()
			if string(data) != tc.prefix || tc.complete != (err == nil) {
				t.Errorf("wire %q, cancel before wrap=%t: %q, %v", tc.wire, before, data, err)
			}
			if err != nil && err.Error() != "upstream EOF after 2/3 body bytes" && err.Error() != "The operation was aborted" {
				t.Errorf("unexpected read failure: %v", err)
			}
		}
	}
}
