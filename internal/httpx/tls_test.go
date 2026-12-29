package httpx

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

type testCA struct {
	certificate *x509.Certificate
	key         *ecdsa.PrivateKey
}

func newTestCA(t *testing.T) *testCA {
	t.Helper()
	ca := &testCA{}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	ca.certificate, ca.key = issue(t, template, template, nil)
	return ca
}

func issue(t *testing.T, template, parent *x509.Certificate, parentKey *ecdsa.PrivateKey) (*x509.Certificate, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err, errors.Unwrap(err))
	}
	if parentKey == nil {
		parentKey = key
	}
	der, err := x509.CreateCertificate(rand.Reader, template, parent, &key.PublicKey, parentKey)
	if err != nil {
		t.Fatal(err, errors.Unwrap(err))
	}
	certificate, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err, errors.Unwrap(err))
	}
	return certificate, key
}

func (ca *testCA) serverConfig(t *testing.T, commonName string, names ...string) *tls.Config {
	t.Helper()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: commonName},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	for _, name := range names {
		if ip := net.ParseIP(name); ip != nil {
			template.IPAddresses = append(template.IPAddresses, ip)
		} else {
			template.DNSNames = append(template.DNSNames, name)
		}
	}
	certificate, key := issue(t, template, ca.certificate, ca.key)
	// net.Pipe cannot buffer tickets sent concurrently with the client Finished.
	return &tls.Config{SessionTicketsDisabled: true, Certificates: []tls.Certificate{{Certificate: [][]byte{certificate.Raw}, PrivateKey: key}}}
}

func (ca *testCA) roots(t *testing.T) *x509.CertPool {
	t.Helper()
	roots, err := NewTrustStore(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.certificate.Raw}))
	if err != nil {
		t.Fatal(err, errors.Unwrap(err))
	}
	return roots
}

func TestStartTLS(t *testing.T) {
	t.Parallel()
	ca := newTestCA(t)
	for _, test := range []struct {
		name, commonName string
		names            []string
		options          TLSOptions
		wantSNI, wantErr string
	}{
		{name: "DNS name", names: []string{"a.test"}, options: TLSOptions{Host: "a.test", ALPN: []string{"x", "http/1.1"}}, wantSNI: "a.test"},
		{name: "IP address", names: []string{"127.0.0.1"}, options: TLSOptions{Host: "127.0.0.1"}},
		{name: "common name only", commonName: "a.test", options: TLSOptions{Host: "A.test"}, wantSNI: "A.test"},
		{name: "partial wildcard", names: []string{"f*.a.test"}, options: TLSOptions{Host: "foo.a.test"}, wantSNI: "foo.a.test"},
		{name: "separate identity", names: []string{"b.test"}, options: TLSOptions{Host: "a.test", VerifyHost: new("b.test")}, wantSNI: "a.test"},
		{name: "prefix", names: []string{"a.test"}, options: TLSOptions{Host: "a.test", Prefix: []byte("PRE")}, wantSNI: "a.test"},
		{name: "insecure", names: []string{"b.test"}, options: TLSOptions{Host: "a.test", Insecure: true}, wantSNI: "a.test"},
		{name: "wrong name", names: []string{"b.test"}, options: TLSOptions{Host: "a.test"},
			wantErr: "Hostname/IP does not match certificate's altnames: Host: a.test. is not in the cert's altnames: DNS:b.test"},
		{name: "invalid host", options: TLSOptions{Host: "a b"}, wantErr: "Invalid TLS host identity a b"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			local, remote := net.Pipe()
			config := ca.serverConfig(t, test.commonName, test.names...)
			config.NextProtos = []string{"http/1.1"}
			if len(test.options.ALPN) == 0 {
				config.NextProtos = nil
			}
			state := make(chan tls.ConnectionState, 1)
			go func() {
				defer remote.Close()
				prefix := make([]byte, len(test.options.Prefix))
				io.ReadFull(remote, prefix)
				if string(prefix) != string(test.options.Prefix) {
					t.Errorf("got prefix %q", prefix)
				}
				server := tls.Server(remote, config)
				if server.Handshake() != nil {
					return
				}
				state <- server.ConnectionState()
				io.Copy(server, server)
				server.CloseWrite()
			}()
			options := test.options
			options.RootCAs = ca.roots(t)
			stream, err := StartTLS(context.Background(), NewConnStream(context.Background(), local), options)
			if test.wantErr != "" {
				if err == nil || err.Error() != test.wantErr {
					t.Errorf("got %v", err)
				}
				local.Close()
				return
			}
			if err != nil {
				t.Fatal(err, errors.Unwrap(err))
			}
			if got := <-state; got.ServerName != strings.ToLower(test.wantSNI) && got.ServerName != test.wantSNI {
				t.Errorf("got SNI %q", got.ServerName)
			}
			go func() {
				io.WriteString(stream, "hello")
				stream.CloseWrite()
			}()
			if got, err := io.ReadAll(stream); string(got) != "hello" || err != nil {
				t.Errorf("got %q, %v", got, err)
			}
			stream.CancelRead(nil)
			if _, err := local.Write(nil); err == nil {
				t.Error("the connection is still open")
			}
		})
	}
}

func TestStartTLSDefaultsToTheEmbeddedRoots(t *testing.T) {
	t.Parallel()
	ca := newTestCA(t)
	local, remote := net.Pipe()
	defer remote.Close()
	go tls.Server(remote, ca.serverConfig(t, "", "a.test")).Handshake()
	_, err := StartTLS(context.Background(), NewConnStream(context.Background(), local), TLSOptions{Host: "a.test"})
	if _, ok := errors.AsType[x509.UnknownAuthorityError](err); !ok {
		t.Errorf("got %v", err)
	}
}

func TestStartTLSCheckServerIdentity(t *testing.T) {
	t.Parallel()
	ca := newTestCA(t)
	otherCA := newTestCA(t)
	callbackErr := errors.New("rejected by CheckServerIdentity")
	handshake := func(t *testing.T, options TLSOptions) (DuplexStream, error) {
		t.Helper()
		local, remote := net.Pipe()
		t.Cleanup(func() { local.Close() })
		go func() {
			defer remote.Close()
			server := tls.Server(remote, ca.serverConfig(t, "", "a.test"))
			if server.Handshake() != nil {
				return
			}
			io.Copy(io.Discard, server)
		}()
		stream, err := StartTLS(context.Background(), NewConnStream(context.Background(), local), options)
		if err != nil {
			return nil, err
		}
		return stream, nil
	}

	t.Run("rejects before chain validation", func(t *testing.T) {
		calls := 0
		var identity string
		var certificate *x509.Certificate
		_, err := handshake(t, TLSOptions{
			Host: "a.test", VerifyHost: new("custom identity"), RootCAs: otherCA.roots(t),
			CheckServerIdentity: func(gotIdentity string, gotCertificate *x509.Certificate) error {
				calls++
				identity, certificate = gotIdentity, gotCertificate
				return callbackErr
			},
		})
		if !errors.Is(err, callbackErr) {
			t.Errorf("got %v", err)
		}
		if calls != 1 || identity != "custom identity" || certificate == nil ||
			len(certificate.Raw) == 0 || !slices.Contains(certificate.DNSNames, "a.test") {
			t.Errorf("got %d calls, identity %q, certificate %v", calls, identity, certificate)
		}
	})

	t.Run("accepting still requires a trusted root", func(t *testing.T) {
		_, err := handshake(t, TLSOptions{
			Host: "a.test", RootCAs: otherCA.roots(t),
			CheckServerIdentity: func(string, *x509.Certificate) error { return nil },
		})
		if _, ok := errors.AsType[x509.UnknownAuthorityError](err); !ok {
			t.Errorf("got %v", err)
		}
	})

	t.Run("accepting replaces the identity check", func(t *testing.T) {
		var identity string
		stream, err := handshake(t, TLSOptions{
			Host: "a.test", VerifyHost: new("b.test"), RootCAs: ca.roots(t),
			CheckServerIdentity: func(gotIdentity string, _ *x509.Certificate) error {
				identity = gotIdentity
				return nil
			},
		})
		if err != nil {
			t.Fatal(err, errors.Unwrap(err))
		}
		if identity != "b.test" {
			t.Errorf("got identity %q", identity)
		}
		stream.CancelRead(nil)
	})

	t.Run("explicit empty verifyHost is preserved", func(t *testing.T) {
		var identity string
		stream, err := handshake(t, TLSOptions{
			Host: "a.test", VerifyHost: new(""), RootCAs: ca.roots(t),
			CheckServerIdentity: func(gotIdentity string, _ *x509.Certificate) error {
				identity = gotIdentity
				return nil
			},
		})
		if err != nil {
			t.Fatal(err, errors.Unwrap(err))
		}
		if identity != "" {
			t.Errorf("got identity %q", identity)
		}
		stream.CancelRead(nil)
	})

	t.Run("identity defaults to host", func(t *testing.T) {
		var identity string
		stream, err := handshake(t, TLSOptions{
			Host: "a.test", RootCAs: ca.roots(t),
			CheckServerIdentity: func(gotIdentity string, _ *x509.Certificate) error {
				identity = gotIdentity
				return nil
			},
		})
		if err != nil {
			t.Fatal(err, errors.Unwrap(err))
		}
		if identity != "a.test" {
			t.Errorf("got identity %q", identity)
		}
		stream.CancelRead(nil)
	})

	t.Run("insecure does not call it", func(t *testing.T) {
		called := false
		stream, err := handshake(t, TLSOptions{
			Host: "a.test", Insecure: true,
			CheckServerIdentity: func(string, *x509.Certificate) error {
				called = true
				return callbackErr
			},
		})
		if err != nil {
			t.Fatal(err, errors.Unwrap(err))
		}
		if called {
			t.Error("callback was called")
		}
		stream.CancelRead(nil)
	})
}

func TestStartNodeTLSCipherSuites(t *testing.T) {
	t.Parallel()
	ca := newTestCA(t)
	const suite = tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256
	for _, test := range []struct {
		name        string
		suites      []uint16
		maxVersion  uint16
		wantVersion uint16
		wantSuite   uint16
		wantErr     bool
	}{
		{name: "TLS 1.2 suite selected", suites: []uint16{suite}, maxVersion: tls.VersionTLS12,
			wantVersion: tls.VersionTLS12, wantSuite: suite},
		{name: "TLS 1.2 suite excluded", suites: []uint16{tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384},
			maxVersion: tls.VersionTLS12, wantErr: true},
		{name: "TLS 1.3 stays available", suites: []uint16{suite}, maxVersion: tls.VersionTLS13,
			wantVersion: tls.VersionTLS13},
	} {
		t.Run(test.name, func(t *testing.T) {
			local, remote := net.Pipe()
			config := ca.serverConfig(t, "", "a.test")
			config.MaxVersion = test.maxVersion
			config.CipherSuites = []uint16{suite}
			state := make(chan tls.ConnectionState, 1)
			go func() {
				defer remote.Close()
				server := tls.Server(remote, config)
				if server.Handshake() != nil {
					return
				}
				state <- server.ConnectionState()
				io.Copy(io.Discard, server)
			}()
			stream, err := StartNodeTLS(context.Background(), NewConnStream(context.Background(), local), TLSOptions{
				Host: "a.test", RootCAs: ca.roots(t), CipherSuites: test.suites,
			})
			if test.wantErr {
				if err == nil {
					t.Error("no error")
				}
				local.Close()
				return
			}
			if err != nil {
				t.Fatal(err, errors.Unwrap(err))
			}
			got := <-state
			if got.Version != test.wantVersion || (test.wantSuite != 0 && got.CipherSuite != test.wantSuite) {
				t.Errorf("got version %x, suite %x", got.Version, got.CipherSuite)
			}
			stream.CancelRead(nil)
		})
	}
}

func TestStartTLSCancellation(t *testing.T) {
	t.Parallel()
	stop := errors.New("stop")
	t.Run("handshake", func(t *testing.T) {
		stream := newFakeStream(nil, nil)
		ctx, cancel := context.WithCancelCause(context.Background())
		time.AfterFunc(10*time.Millisecond, func() { cancel(stop) })
		if _, err := StartTLS(ctx, stream, TLSOptions{Host: "a.test"}); err != stop {
			t.Errorf("got %v", err)
		}
		if _, transport := stream.snapshot(); !transport.cancelled || transport.write != "aborted" {
			t.Errorf("transport is %+v", transport)
		}
	})
	t.Run("afterwards", func(t *testing.T) {
		ca := newTestCA(t)
		local, remote := net.Pipe()
		go func() {
			server := tls.Server(remote, ca.serverConfig(t, "", "a.test"))
			server.Handshake()
			io.Copy(io.Discard, server)
		}()
		ctx, cancel := context.WithCancelCause(context.Background())
		stream, err := StartTLS(ctx, NewConnStream(context.Background(), local), TLSOptions{Host: "a.test", RootCAs: ca.roots(t)})
		if err != nil {
			t.Fatal(err, errors.Unwrap(err))
		}
		time.AfterFunc(10*time.Millisecond, func() { cancel(stop) })
		if _, err := stream.Read(make([]byte, 1)); err != stop {
			t.Errorf("got %v", err)
		}
		if _, err := stream.Write([]byte("x")); err != stop {
			t.Errorf("got %v", err)
		}
	})
}

func TestFetchOverTLS(t *testing.T) {
	t.Parallel()
	ca := newTestCA(t)
	for _, protocol := range []string{"http/1.1", "h2"} {
		t.Run(protocol, func(t *testing.T) {
			t.Parallel()
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.EscapedPath() {
				case "/echo%20x":
					names := []string{}
					for name := range r.Header {
						names = append(names, strings.ToLower(name))
					}
					slices.Sort(names)
					body, _ := io.ReadAll(r.Body)
					w.Header()["Set-Cookie"] = []string{"a=1", "b=2"}
					fmt.Fprint(w, r.Proto, " ", r.Method, " ", r.RequestURI, " ", r.Host == r.TLS.ServerName || r.TLS.ServerName == "", " ", r.ContentLength, " ", string(body), " ", names, " ", r.Header.Get("Accept-Encoding"))
				case "/hang":
					<-r.Context().Done()
				case "/stream":
					io.WriteString(w, "first")
					w.(http.Flusher).Flush()
					<-r.Context().Done()
				case "/break":
					io.WriteString(w, "first")
					w.(http.Flusher).Flush()
					panic(http.ErrAbortHandler)
				}
			}))
			server.TLS = ca.serverConfig(t, "", "127.0.0.1")
			server.EnableHTTP2 = protocol == "h2"
			server.Config.ErrorLog = nil
			server.StartTLS()
			t.Cleanup(server.Close)
			client := NewClient(ClientOptions{RootCAs: ca.roots(t)})
			t.Cleanup(client.CloseIdleConnections)

			for range 2 {
				response, err := client.Fetch(context.Background(), server.URL+"/echo%20x?q=%22", FetchInit{
					Method: "POST", Headers: []HeaderLine{{"X-A", "1"}}, Body: newFakeSource(3, [][]byte{[]byte("ab"), []byte("c")}, nil),
				})
				if err != nil {
					t.Fatal(err, errors.Unwrap(err))
				}
				body, err := io.ReadAll(response.Body)
				if err != nil {
					t.Fatal(err, errors.Unwrap(err))
				}
				want := map[string]string{"http/1.1": "HTTP/1.1", "h2": "HTTP/2.0"}[protocol] + " POST /echo%20x?q=%22 true 3 abc "
				if !strings.HasPrefix(string(body), want) || !strings.HasSuffix(string(body), " br, gzip, deflate, zstd") {
					t.Errorf("got %s", body)
				}
				for _, name := range []string{"accept", "accept-encoding", "accept-language", "content-length", "sec-fetch-mode", "user-agent", "x-a"} {
					if !strings.Contains(string(body), name) {
						t.Errorf("%s is missing in %s", name, body)
					}
				}
				if got := response.Headers.Lines(); !slices.Contains(got, HeaderLine{"set-cookie", "a=1"}) || !slices.Contains(got, HeaderLine{"set-cookie", "b=2"}) {
					t.Errorf("got headers %v", got)
				}
			}

			stop := errors.New("stop")
			ctx, cancel := context.WithCancelCause(context.Background())
			time.AfterFunc(20*time.Millisecond, func() { cancel(stop) })
			if _, err := client.Fetch(ctx, server.URL+"/hang", FetchInit{}); err != stop {
				t.Errorf("awaiting head: got %v", err)
			}
			ctx, cancel = context.WithCancelCause(context.Background())
			response, err := client.Fetch(ctx, server.URL+"/stream", FetchInit{})
			if err != nil {
				t.Fatal(err, errors.Unwrap(err))
			}
			time.AfterFunc(20*time.Millisecond, func() { cancel(stop) })
			if got, err := io.ReadAll(response.Body); string(got) != "first" || err != stop {
				t.Errorf("reading: got %q, %v", got, err)
			}
			response, err = client.Fetch(context.Background(), server.URL+"/break", FetchInit{})
			if err != nil {
				t.Fatal(err, errors.Unwrap(err))
			}
			_, err = io.ReadAll(response.Body)
			wantError(t, err, "TypeError", "terminated", "")

			_, err = NewClient(ClientOptions{}).Fetch(context.Background(), server.URL, FetchInit{})
			wantError(t, err, "TypeError", "fetch failed", "")
		})
	}
}

func TestTrustStoreRejectsUselessPEM(t *testing.T) {
	if _, err := NewTrustStore([]byte("nothing")); err == nil {
		t.Error("no error")
	}
}

func TestTrustStoreExtraCertificateBlocks(t *testing.T) {
	root := func(serial int64, commonName string) (*testCA, string) {
		ca := &testCA{}
		template := &x509.Certificate{
			SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: commonName},
			NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
			IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
		}
		ca.certificate, ca.key = issue(t, template, template, nil)
		return ca, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.certificate.Raw}))
	}
	rootA, pemA := root(1, "root A")
	rootB, pemB := root(2, "root B")
	poolTrusts := func(pool *x509.CertPool, certificate *x509.Certificate) bool {
		if pool == nil {
			return false
		}
		_, err := certificate.Verify(x509.VerifyOptions{Roots: pool, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny}})
		return err == nil
	}
	const (
		begin      = "-----BEGIN CERTIFICATE-----\n"
		end        = "-----END CERTIFICATE-----\n"
		emptyBlock = begin + end
		badBase64  = begin + "!!!!\n" + end
		badASN1    = begin + "AAAA\n" + end
		truncated  = begin + "AAAA\n"
		wrongEnd   = begin + "AAAA\n-----END FOO-----\n"
		headerOnly = begin
	)
	mapPEMLines := func(data string, transform func(string) string) string {
		lines := strings.Split(data, "\n")
		for i, line := range lines {
			lines[i] = transform(line)
		}
		return strings.Join(lines, "\n")
	}
	insertBlankLine := func(data string, pos int) string {
		lines := strings.Split(data, "\n")
		withBlank := make([]string, 0, len(lines)+1)
		withBlank = append(withBlank, lines[:pos]...)
		withBlank = append(withBlank, "")
		withBlank = append(withBlank, lines[pos:]...)
		return strings.Join(withBlank, "\n")
	}
	withBlankBeforeEnd := func(data string) string {
		return strings.Replace(data, "\n-----END CERTIFICATE-----", "\n\n-----END CERTIFICATE-----", 1)
	}
	for _, tc := range []struct {
		name string
		data string
		want error
		hasA bool
		hasB bool
	}{
		{"nothing", "nothing", ErrNoExtraCertificates, false, false},
		{"valid", pemA, nil, true, false},
		{"empty block", emptyBlock, ErrNoExtraCertificates, false, false},
		{"bad base64", badBase64, ErrExtraCertificateBase64, false, false},
		{"bad ASN1", badASN1, ErrExtraCertificateASN1, false, false},
		{"missing end", truncated, ErrExtraCertificateEndLine, false, false},
		{"header only", headerOnly, ErrExtraCertificateEndLine, false, false},
		{"mismatched end", wrongEnd, ErrExtraCertificateEndLine, false, false},
		{"header only then root", headerOnly + pemA, ErrNoExtraCertificates, false, false},
		{"empty block then root", emptyBlock + pemA, ErrNoExtraCertificates, false, false},
		{"bad base64 then root", badBase64 + pemA, ErrExtraCertificateBase64, false, false},
		{"bad ASN1 then root", badASN1 + pemA, ErrExtraCertificateASN1, false, false},
		{"truncated then root", truncated + pemA, ErrExtraCertificateASN1, false, false},
		{"mismatched end then root", wrongEnd + pemA, ErrExtraCertificateEndLine, false, false},
		{"root then bad base64", pemA + badBase64 + pemB, ErrExtraCertificateBase64, true, false},
		{"root then bad ASN1", pemA + badASN1 + pemB, ErrExtraCertificateASN1, true, false},
		{"root then truncated", pemA + truncated, ErrExtraCertificateEndLine, true, false},
		{"root then mismatched end", pemA + wrongEnd, ErrExtraCertificateEndLine, true, false},
		{"root then mismatched end then root", pemA + wrongEnd + pemB, ErrExtraCertificateEndLine, true, false},
		{"both roots then truncated", pemA + pemB + truncated, ErrExtraCertificateEndLine, true, true},
		{"root then empty block then root", pemA + emptyBlock + pemB, nil, true, false},
		{"root then empty block then truncated", pemA + emptyBlock + truncated, nil, true, false},
		{"empty block then truncated", emptyBlock + truncated, ErrNoExtraCertificates, false, false},
		{"leading space before begin", " " + pemA, ErrNoExtraCertificates, false, false},
		{"leading spaces on all lines", mapPEMLines(pemA, func(line string) string {
			if line == "" {
				return line
			}
			return "  " + line
		}), ErrNoExtraCertificates, false, false},
		{"blank line in body", insertBlankLine(pemA, 2), ErrExtraCertificateNotProcType, false, false},
		{"blank line after third line", insertBlankLine(pemA, 4), ErrExtraCertificateNotProcType, false, false},
		{"root then blank line in body then root", pemA + insertBlankLine(pemB, 2), ErrExtraCertificateNotProcType, true, false},
		{"leading space before end", strings.Replace(pemA, "\n-----END CERTIFICATE-----", "\n -----END CERTIFICATE-----", 1), ErrExtraCertificateEndLine, false, false},
		{"blank line after begin", begin + "\n" + strings.TrimPrefix(pemA, begin), nil, true, false},
		{"two blank lines after begin", begin + "\n\n" + strings.TrimPrefix(pemA, begin), ErrExtraCertificateEndLine, false, false},
		{"blank line before end", withBlankBeforeEnd(pemA), ErrNoExtraCertificates, false, false},
		{"two blank lines before end", strings.Replace(pemA, "\n-----END CERTIFICATE-----", "\n\n\n-----END CERTIFICATE-----", 1), ErrExtraCertificateEndLine, false, false},
		{"root then blank line before end then root", pemA + withBlankBeforeEnd(pemB), nil, true, false},
		{"blank line between roots", pemA + "\n" + pemB, nil, true, true},
		{"trailing spaces", mapPEMLines(pemA, func(line string) string {
			if line == "" {
				return line
			}
			return line + " "
		}), nil, true, false},
		{"tab after begin", strings.Replace(pemA, begin, "-----BEGIN CERTIFICATE-----\t\n", 1), nil, true, false},
		{"CRLF", strings.ReplaceAll(pemA, "\n", "\r\n"), nil, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool, err := NewTrustStore([]byte(tc.data))
			if tc.want == nil {
				if err != nil {
					t.Fatalf("error = %v, want nil", err)
				}
			} else if !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
			if (pool != nil) != tc.hasA {
				t.Fatalf("pool non-nil = %v, want %v", pool != nil, tc.hasA)
			}
			if got := poolTrusts(pool, rootA.certificate); got != tc.hasA {
				t.Errorf("root A trusted = %v, want %v", got, tc.hasA)
			}
			if got := poolTrusts(pool, rootB.certificate); got != tc.hasB {
				t.Errorf("root B trusted = %v, want %v", got, tc.hasB)
			}
		})
	}
}
