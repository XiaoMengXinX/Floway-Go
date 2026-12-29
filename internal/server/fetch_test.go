package server

import (
	"bufio"
	"bytes"
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"math"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

func networkErrorObject(err error) *jsonx.Object {
	o := eventError(err)
	if e, ok := err.(*httpx.SystemError); ok {
		o.Set("code", e.Code)
	}
	return o
}

func TestNodeNetwork(t *testing.T) {
	nodeVectors(t, "timingSafeEqual", func(c *testvec.Case) { c.Check(TimingSafeEqual(c.Arg(0).([]byte), c.Arg(1).([]byte))) })
	nodeVectors(t, "isPublicIpAddress", func(c *testvec.Case) { c.Check(IsPublicIPAddress(c.Arg(0).(string)), nil) })
	nodeVectors(t, "publicAddressLookup", func(c *testvec.Case) {
		opts := c.Arg(1).(*jsonx.Object)
		all, _ := opts.Bool("all")
		options := lookupOptions{All: all, Hints: int(nodeNum(opts, "hints")), Family: int(nodeNum(opts, "family"))}
		var resolve []any
		lookup := func(ctx context.Context, host string, o lookupOptions) ([]string, error) {
			resolve = []any{host, nodeObj("all", o.All, "hints", o.Hints, "family", o.Family)}
			if c.Field("addresses") == nil {
				return nil, &httpx.SystemError{Name: "Error", Code: "ENOTFOUND", Message: "lookup"}
			}
			var addresses []string
			for _, addr := range c.Field("addresses").(*jsonx.Array).All() {
				addresses = append(addresses, addr.(string))
			}
			return addresses, nil
		}
		addresses, err := publicAddressLookup(c.Context(), lookup, c.Arg(0).(string), options)
		family := func(a string) int {
			if netip.MustParseAddr(a).Is4() {
				return 4
			}
			return 6
		}
		var callback []any
		switch {
		case err != nil:
			callback = []any{networkErrorObject(err), jsonx.NewArray(), 0}
		case all:
			results := jsonx.NewArray()
			for _, addr := range addresses {
				results.Append(nodeObj("address", addr, "family", family(addr)))
			}
			callback = []any{nil, results}
		default:
			callback = []any{nil, addresses[0], family(addresses[0])}
		}
		c.Check(testvec.AnyOrder(nodeObj("resolve", resolve, "callback", callback)), nil)
	})
	client := httpx.NewClient(httpx.ClientOptions{Dial: func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("unexpected dial") }})
	fetch := externalFetcher(client.Fetch)
	nodeVectors(t, "createNodeExternalResourceFetcher", func(c *testvec.Case) {
		ctx, cancel := context.WithCancelCause(c.Context())
		defer cancel(nil)
		if c.Raw.Has("aborted") {
			cancel(errors.New("stop"))
		}
		u, err := weburl.Parse(c.Arg(0).(string))
		if err != nil {
			c.Fatal(err)
		}
		r, err := fetch(ctx, u)
		if err != nil {
			c.Check(nil, err)
			return
		}
		defer r.Body.Close()
		b, err := io.ReadAll(r.Body)
		c.Check(nodeObj("status", r.Status, "headers", headerPairs(r.Headers.Lines()), "body", string(b)), err)
	})
	nodeVectors(t, "externalResponse", func(c *testvec.Case) {
		name := c.Field("name")
		ctx, cancel := context.WithCancelCause(c.Context())
		defer cancel(nil)
		var trace [][]any
		fetch := externalFetcher(func(got context.Context, u string, init httpx.FetchInit) (*httpx.Response, error) {
			redirect := "follow"
			if init.Redirect == httpx.RedirectManual {
				redirect = "manual"
			}
			trace = append(trace, []any{u, redirect, got == ctx})
			if name == "fetch failure" {
				return nil, errors.New("fetch")
			}
			r := &httpx.Response{Status: 200, StatusText: "sample", Headers: httpx.NewHeaders([]httpx.HeaderLine{{Name: "X-Test", Value: "a"}, {Name: "X-Test", Value: "b"}})}
			if name == "redirect" {
				r.Status = 302
			}
			if name == "no body" {
				r.Status = 204
			} else {
				r.Body = &externalBodyMock{fail: name == "read failure", close: func() {
					if cause := context.Cause(got); cause != nil {
						trace = append(trace, []any{"cancel", cause.Error()})
					}
				}}
			}
			return r, nil
		})
		u, _ := weburl.Parse("https://host.test/path")
		r, err := fetch(ctx, u)
		if err == nil {
			trace = append(trace, []any{r.Status, r.StatusText, headerPairs(r.Headers.Lines()), r.Body == nil})
			if r.Body != nil {
				if name == "cancel" {
					cancel(errors.New("stop"))
				} else {
					var data []byte
					data, err = io.ReadAll(r.Body)
					trace = append(trace, []any{"read", data})
				}
				r.Body.Close()
			}
		}
		c.Diff("trace", c.Field("trace"), trace)
		c.Check(jsonx.Undefined, err)
	})
}

type externalBodyMock struct {
	sent, fail bool
	close      func()
}

func (m *externalBodyMock) Read(p []byte) (int, error) {
	if m.sent {
		if m.fail {
			return 0, errors.New("read")
		}
		return 0, io.EOF
	}
	m.sent = true
	return copy(p, []byte{1, 2}), nil
}

func (m *externalBodyMock) Close() error { m.close(); return nil }

type traceReplayBody struct {
	length        int64
	opens, closes int
}

func (b *traceReplayBody) ContentLength() int64 { return b.length }
func (b *traceReplayBody) Open(context.Context) (io.ReadCloser, error) {
	b.opens++
	return &traceReplayStream{b}, nil
}

type traceReplayStream struct{ b *traceReplayBody }

func (s *traceReplayStream) Read([]byte) (int, error) { return 0, io.EOF }
func (s *traceReplayStream) Close() error {
	s.b.closes++
	return nil
}

func TestFetchRegressions(t *testing.T) {
	ctx := t.Context()
	unusedFetch := func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
		t.Fatal("fetch should not be called")
		return nil, nil
	}
	for _, tc := range []struct {
		name    string
		headers []httpx.HeaderLine
		want    string
	}{
		{"headerName", []httpx.HeaderLine{{Name: "bad name", Value: "x"}}, "invalid header name"},
		{"headerValue", []httpx.HeaderLine{{Name: "content-length", Value: "a\nb"}}, "invalid header value"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := &traceReplayBody{length: 1}
			_, err := fetchWith(ctx, unusedFetch, "data:,ok", httpx.FetchInit{Method: "POST", Headers: tc.headers, Body: body})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %s", err, tc.want)
			}
			if body.opens != 0 || body.closes != 0 {
				t.Fatalf("opens=%d closes=%d", body.opens, body.closes)
			}
		})
	}

	body := &traceReplayBody{length: 1}
	client := httpx.NewClient(httpx.ClientOptions{Dial: func(context.Context, string, string) (net.Conn, error) {
		t.Fatal("dial should not be called")
		return nil, nil
	}})
	_, err := fetchWith(ctx, client.Fetch, "noturl", httpx.FetchInit{Method: "POST", Body: body})
	if err == nil || !strings.Contains(err.Error(), "Failed to parse URL from noturl") {
		t.Fatalf("got %v", err)
	}
	if body.opens != 1 || body.closes != 0 {
		t.Fatalf("opens=%d closes=%d", body.opens, body.closes)
	}

	response, err := NodeFetch(ctx, "data:,hello", httpx.FetchInit{})
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(response.Body)
	if err != nil || string(data) != "hello" {
		t.Fatalf("data URL: %q, %v", data, err)
	}

	fetch := externalFetcher(client.Fetch)
	for _, tc := range []struct {
		url, contentType, body string
	}{
		{"data:,a%zz", "text/plain;charset=US-ASCII", "a%zz"},
		{"data:TEXT/PLAIN;CharSet=UTF-8,A", "text/plain;charset=UTF-8", "A"},
		{"data:bogus,a", "text/plain;charset=US-ASCII", "a"},
		{"data:text/plain; base64,YQ==", "text/plain", "a"},
	} {
		u, err := weburl.Parse(tc.url)
		if err != nil {
			t.Fatal(err)
		}
		response, err := fetch(ctx, u)
		if err != nil {
			t.Fatal(tc.url, err)
		}
		if response.URL != "" {
			t.Fatalf("external response URL = %q", response.URL)
		}
		data, err := io.ReadAll(response.Body)
		response.Body.Close()
		contentType, _ := response.Headers.Get("content-type")
		if err != nil || string(data) != tc.body || contentType != tc.contentType {
			t.Fatalf("%s: %q %q %v", tc.url, contentType, data, err)
		}
	}

	_, err = fetchWith(ctx, unusedFetch, "data:,hello", httpx.FetchInit{Method: "POST", Stream: io.NopCloser(strings.NewReader(""))})
	if err == nil || err.Error() != "RequestInit: duplex option is required when sending a body." {
		t.Fatalf("stream duplex: %v", err)
	}
}

type replayFixture struct {
	length float64
	opens  int
}

func (b *replayFixture) ContentLength() int64 { return int64(b.length) }
func (b *replayFixture) Open(context.Context) (io.ReadCloser, error) {
	b.opens++
	if b.length == 5 {
		return nil, errors.New("open")
	}
	return io.NopCloser(strings.NewReader("abc")), nil
}

func runMockFetch(ctx context.Context, f httpx.Fetcher, url string, init httpx.FetchInit) (*httpx.Response, error) {
	// Fractional lengths and NaN can only enter before conversion to Go's int64.
	if b, ok := init.Body.(*replayFixture); ok && (math.Trunc(b.length) != b.length || math.IsInf(b.length, 0)) {
		if err := prepareBody(ctx, &init, b.length); err != nil {
			return nil, err
		}
	}
	return fetchWith(ctx, f, url, init)
}

func TestNodeFetch(t *testing.T) {
	nodeVectors(t, "nodeFetchInit", func(c *testvec.Case) {
		value := c.Arg(0)
		init := httpx.FetchInit{Method: "PUT", Headers: []httpx.HeaderLine{{Name: "Content-Length", Value: "42"}}}
		src := &replayFixture{}
		if n, ok := value.(jsonx.Number); ok {
			src.length = n.Float64()
			init.Body = src
		}
		var got *jsonx.Object
		_, err := runMockFetch(context.Background(), func(ctx context.Context, u string, i httpx.FetchInit) (*httpx.Response, error) {
			got = nodeObj("url", u, "headers", headerPairs(httpx.NewHeaders(i.Headers).Lines()))
			if _, ok := i.Body.(httpx.PreparedBody); ok {
				got.Set("duplex", "half")
			}
			got.Set("hasSignal", ctx.Done() != nil)
			got.Set("hasBody", i.Body != nil || value == nil)
			got.Set("method", i.Method)
			return nil, nil
		}, "https://host.test/", init)
		c.Diff("opened", c.Field("opened"), src.opens)
		c.Check(got, err)
	})
	nodeVectors(t, "nodeFetch", func(c *testvec.Case) {
		args := c.Arg(0).(*jsonx.Object)
		init := httpx.FetchInit{Method: nodeStr(args, "method")}
		headers, _ := args.Object("headers")
		for k, v := range headers.All() {
			init.Headers = append(init.Headers, httpx.HeaderLine{Name: k, Value: v.(string)})
		}
		src := &replayFixture{}
		if body, ok := args.Object("body"); ok {
			src.length = nodeNum(body, "contentLength")
			init.Body = src
		} else {
			init.Body = httpx.TextBody(nodeStr(args, "body"))
		}
		wire := make(chan *jsonx.Object, 1)
		client := httpx.NewClient(httpx.ClientOptions{Dial: func(context.Context, string, string) (net.Conn, error) {
			a, b := net.Pipe()
			go func() {
				defer b.Close()
				r := bufio.NewReader(b)
				status, _ := r.ReadString('\n')
				method, _, _ := strings.Cut(status, " ")
				var lines []string
				for {
					line, e := r.ReadString('\n')
					if e != nil {
						return
					}
					if line == "\r\n" {
						break
					}
					key, v, _ := strings.Cut(strings.TrimSuffix(line, "\r\n"), ": ")
					lines = append(lines, key, strings.ReplaceAll(v, "127.0.0.1:8080", "127.0.0.1:{port}"))
				}
				var body [3]byte
				io.ReadFull(r, body[:])
				wire <- nodeObj("method", method, "rawHeaders", lines, "body", string(body[:]))
				io.WriteString(b, "HTTP/1.1 204 No Content\r\nConnection: close\r\n\r\n")
			}()
			return a, nil
		}})
		defer client.CloseIdleConnections()
		_, err := runMockFetch(c.Context(), client.Fetch, "http://127.0.0.1:8080/", init)
		if c.Raw.Has("opened") {
			c.Diff("opened", c.Field("opened"), src.opens)
		}
		if err != nil {
			c.Check(nil, err)
		} else {
			c.Check(<-wire, nil)
		}
	})
}

func TestReplayableBodyStaysOpenOnEarlyFailure(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	listener.Close()
	for _, tc := range []struct{ name, url string }{
		{"connect", "http://" + address + "/"},
		{"scheme", "ftp://host.test/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := &traceReplayBody{length: 1}
			if _, err := NodeFetch(t.Context(), tc.url, httpx.FetchInit{Method: "PUT", Body: body}); err == nil {
				t.Fatal("fetch succeeded")
			}
			if body.opens != 1 || body.closes != 0 {
				t.Fatalf("opens = %d, closes = %d", body.opens, body.closes)
			}
		})
	}
}

func TestExtraCACertsLoadWarnings(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.pem")
	var stderr bytes.Buffer
	if pool := loadExtraCACerts(missing, &stderr); pool != nil {
		t.Fatal("missing file returned roots")
	}
	want := "Warning: Ignoring extra certs from `" + missing + "`, load failed: error:80000002:system library::No such file or directory\n"
	if got := stderr.String(); got != want {
		t.Fatalf("stderr = %q, want %q", got, want)
	}
	invalid := filepath.Join(dir, "invalid.pem")
	if err := os.WriteFile(invalid, []byte("not a pem"), 0644); err != nil {
		t.Fatal(err)
	}
	stderr.Reset()
	if pool := loadExtraCACerts(invalid, &stderr); pool != nil {
		t.Fatal("invalid PEM returned roots")
	}
	if stderr.Len() != 0 {
		t.Fatalf("invalid PEM warned: %q", stderr.String())
	}
	empty := filepath.Join(dir, "empty.pem")
	if err := os.WriteFile(empty, []byte("-----BEGIN CERTIFICATE-----\n-----END CERTIFICATE-----\n"), 0644); err != nil {
		t.Fatal(err)
	}
	stderr.Reset()
	if pool := loadExtraCACerts(empty, &stderr); pool != nil {
		t.Fatal("empty PEM returned roots")
	}
	if stderr.Len() != 0 {
		t.Fatalf("empty PEM warned: %q", stderr.String())
	}
	for _, tc := range []struct {
		name, content, detail string
	}{
		{"ASN1", "-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n", "error:0488000D:PEM routines::ASN1 lib"},
		{"base64", "-----BEGIN CERTIFICATE-----\n!!!!\n-----END CERTIFICATE-----\n", "error:04800064:PEM routines::bad base64 decode"},
		{"missing end", "-----BEGIN CERTIFICATE-----\nAAAA\n", "error:04800066:PEM routines::bad end line"},
		{"header only", "-----BEGIN CERTIFICATE-----\n", "error:04800066:PEM routines::bad end line"},
		{"mismatched end", "-----BEGIN CERTIFICATE-----\nAAAA\n-----END FOO-----\n", "error:04800066:PEM routines::bad end line"},
	} {
		path := filepath.Join(dir, tc.name+".pem")
		if err := os.WriteFile(path, []byte(tc.content), 0644); err != nil {
			t.Fatal(err)
		}
		stderr.Reset()
		if pool := loadExtraCACerts(path, &stderr); pool != nil {
			t.Fatalf("%s PEM returned roots", tc.name)
		}
		want := "Warning: Ignoring extra certs from `" + path + "`, load failed: " + tc.detail + "\n"
		if got := stderr.String(); got != want {
			t.Fatalf("%s stderr = %q, want %q", tc.name, got, want)
		}
	}
	subdir := filepath.Join(dir, "certs")
	if err := os.Mkdir(subdir, 0755); err != nil {
		t.Fatal(err)
	}
	stderr.Reset()
	if pool := loadExtraCACerts(subdir, &stderr); pool != nil {
		t.Fatal("directory returned roots")
	}
	if stderr.Len() != 0 {
		t.Fatalf("directory warned: %q", stderr.String())
	}
}

func TestExtraCACertsKeepsCertsBeforeMalformedBlock(t *testing.T) {
	now := time.Now()
	template := testCertificateTemplate(10, "root A", true, now.Add(-time.Hour), now.Add(time.Hour))
	rootA, _ := issueTestCertificate(t, template, template, nil)
	rootPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rootA.Raw}))
	const begin = "-----BEGIN CERTIFICATE-----\n"
	const end = "-----END CERTIFICATE-----\n"
	dir := t.TempDir()
	for _, tc := range []struct {
		name, content, detail string
	}{
		{"truncated", rootPEM + begin + "AAAA\n", "error:04800066:PEM routines::bad end line"},
		{"base64", rootPEM + begin + "!!!!\n" + end, "error:04800064:PEM routines::bad base64 decode"},
		{"ASN1", rootPEM + begin + "AAAA\n" + end, "error:0488000D:PEM routines::ASN1 lib"},
		{"mismatched end", rootPEM + begin + "AAAA\n-----END FOO-----\n", "error:04800066:PEM routines::bad end line"},
	} {
		path := filepath.Join(dir, tc.name+".pem")
		if err := os.WriteFile(path, []byte(tc.content), 0644); err != nil {
			t.Fatal(err)
		}
		var stderr bytes.Buffer
		pool := loadExtraCACerts(path, &stderr)
		if pool == nil {
			t.Fatalf("%s returned no roots", tc.name)
		}
		if _, err := rootA.Verify(x509.VerifyOptions{Roots: pool, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny}}); err != nil {
			t.Errorf("%s dropped the earlier root: %v", tc.name, err)
		}
		want := "Warning: Ignoring extra certs from `" + path + "`, load failed: " + tc.detail + "\n"
		if got := stderr.String(); got != want {
			t.Errorf("%s stderr = %q, want %q", tc.name, got, want)
		}
	}
	malformedFirst := begin + "!!!!\n" + end + rootPEM
	path := filepath.Join(dir, "malformed-first.pem")
	if err := os.WriteFile(path, []byte(malformedFirst), 0644); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	if pool := loadExtraCACerts(path, &stderr); pool != nil {
		t.Fatal("malformed first block returned roots")
	}
	want := "Warning: Ignoring extra certs from `" + path + "`, load failed: error:04800064:PEM routines::bad base64 decode\n"
	if got := stderr.String(); got != want {
		t.Fatalf("malformed first stderr = %q, want %q", got, want)
	}
	lines := strings.Split(rootPEM, "\n")
	blankMidLines := make([]string, 0, len(lines)+1)
	blankMidLines = append(blankMidLines, lines[:2]...)
	blankMidLines = append(blankMidLines, "")
	blankMidLines = append(blankMidLines, lines[2:]...)
	indentedLines := append([]string(nil), lines...)
	for i, line := range indentedLines {
		if line != "" {
			indentedLines[i] = "  " + line
		}
	}
	for _, tc := range []struct {
		name, content, detail string
	}{
		{"leading space before begin", " " + rootPEM, ""},
		{"leading spaces on all lines", strings.Join(indentedLines, "\n"), ""},
		{"blank line in body", strings.Join(blankMidLines, "\n"), "error:0480006B:PEM routines::not proc type"},
		{"two blank lines after begin", begin + "\n\n" + strings.TrimPrefix(rootPEM, begin), "error:04800066:PEM routines::bad end line"},
		{"blank line before end", strings.Replace(rootPEM, "\n-----END CERTIFICATE-----", "\n\n-----END CERTIFICATE-----", 1), ""},
		{"leading space before end", strings.Replace(rootPEM, "\n-----END CERTIFICATE-----", "\n -----END CERTIFICATE-----", 1), "error:04800066:PEM routines::bad end line"},
	} {
		path := filepath.Join(dir, tc.name+".pem")
		if err := os.WriteFile(path, []byte(tc.content), 0644); err != nil {
			t.Fatal(err)
		}
		stderr.Reset()
		if pool := loadExtraCACerts(path, &stderr); pool != nil {
			t.Fatalf("%s returned roots", tc.name)
		}
		want := ""
		if tc.detail != "" {
			want = "Warning: Ignoring extra certs from `" + path + "`, load failed: " + tc.detail + "\n"
		}
		if got := stderr.String(); got != want {
			t.Fatalf("%s stderr = %q, want %q", tc.name, got, want)
		}
	}
}

func TestNodeFetchAbortedDataURL(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := NodeFetch(ctx, "data:,x", httpx.FetchInit{})
	if err == nil || err.Error() != "This operation was aborted" {
		t.Fatal(err)
	}
}
