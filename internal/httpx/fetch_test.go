package httpx

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"

	"github.com/XiaoMengXinX/Floway-Go/internal/bodysource"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

// wantError checks the class and text of an error, and the text of its cause
// unless that is empty.
func wantError(t *testing.T, err error, name, message, cause string) {
	t.Helper()
	if err == nil {
		t.Fatalf("no error, want %s: %s", name, message)
	}
	if testvec.ErrorName(err) != name || err.Error() != message {
		t.Errorf("got %s: %s, want %s: %s", testvec.ErrorName(err), err, name, message)
	}
	if cause != "" {
		if inner := errors.Unwrap(err); inner == nil || inner.Error() != cause {
			t.Errorf("got cause %v, want %s", inner, cause)
		}
	}
}

// pipeClient returns a client whose connections are served by serve. It works
// inside of a synctest bubble.
func pipeClient(t *testing.T, serve func(conn net.Conn)) *Client {
	t.Helper()
	client := NewClient(ClientOptions{Dial: func(context.Context, string, string) (net.Conn, error) {
		local, remote := net.Pipe()
		go func() {
			defer remote.Close()
			serve(remote)
		}()
		return local, nil
	}})
	t.Cleanup(client.CloseIdleConnections)
	return client
}

func reply(response string) func(net.Conn) {
	return func(conn net.Conn) {
		for {
			if _, err := readRequest(conn); err != nil {
				return
			}
			if _, err := io.WriteString(conn, response); err != nil {
				return
			}
		}
	}
}

func TestFetchHeaderErrors(t *testing.T) {
	client := NewClient(ClientOptions{Dial: func(context.Context, string, string) (net.Conn, error) {
		t.Error("an invalid request opened a connection")
		return nil, net.ErrClosed
	}})
	for _, test := range []struct{ field, value, message string }{
		{"X", " a\nb ", "Headers.append: \"a\nb\" is an invalid header value."},
		{"X", "a\x00", "Headers.append: \"a\x00\" is an invalid header value."},
		{"X", "Bearer é中", "Cannot convert argument to a ByteString because the character at index 8 has a value of 20013 which is greater than 255."},
		{"X", "🚀", "Cannot convert argument to a ByteString because the character at index 0 has a value of 55357 which is greater than 255."},
		{"中", "v", "Cannot convert argument to a ByteString because the character at index 0 has a value of 20013 which is greater than 255."},
		{"a b", "v", "Headers.append: \"a b\" is an invalid header name."},
		{"X", "a\x01b", "fetch failed"},
		{"X", "a\x7fb", "fetch failed"},
		{"Transfer-Encoding", "chunked", "fetch failed"},
		{"Expect", "100-continue", "fetch failed"},
	} {
		_, err := client.Fetch(context.Background(), "http://h/", FetchInit{Headers: []HeaderLine{{test.field, test.value}}})
		wantError(t, err, "TypeError", test.message, "")
	}
	for url, message := range map[string]string{
		"foo":           "Failed to parse URL from foo",
		"http://a:b@h/": "Request cannot be constructed from a URL that includes credentials: http://a:b@h/",
		"ftp://h/":      "fetch failed",
	} {
		_, err := client.Fetch(context.Background(), url, FetchInit{})
		wantError(t, err, "TypeError", message, "")
	}
}

func TestFetchWireDetails(t *testing.T) {
	t.Parallel()
	const accept = "accept: */*\r\naccept-language: *\r\n"
	for _, test := range []struct {
		name string
		init FetchInit
		want string
	}{
		{"connection close", FetchInit{Headers: []HeaderLine{{"Connection", "close"}, {"Host", "other"}}},
			"GET / HTTP/1.1\r\nhost: h\r\nconnection: close\r\n" + accept + "sec-fetch-mode: cors\r\nuser-agent: node\r\naccept-encoding: gzip, deflate\r\n\r\n"},
		{"range", FetchInit{Headers: []HeaderLine{{"Range", "bytes=0-"}, {"Sec-Fetch-Mode", "x"}}},
			"GET / HTTP/1.1\r\nhost: h\r\nconnection: keep-alive\r\nRange: bytes=0-\r\nsec-fetch-mode: cors\r\n" + accept + "user-agent: node\r\naccept-encoding: identity\r\n\r\n"},
		{"empty DELETE", FetchInit{Method: "delete", Body: BytesBody{}, Headers: []HeaderLine{{"Cookie", "a=1"}, {"cookie", "b=2"}}},
			"DELETE / HTTP/1.1\r\nhost: h\r\nconnection: keep-alive\r\nCookie: a=1; b=2\r\n" + accept + "sec-fetch-mode: cors\r\nuser-agent: node\r\naccept-encoding: gzip, deflate\r\n\r\n"},
		{"PATCH without body", FetchInit{Method: "PATCH", Headers: []HeaderLine{{"accept", "a"}, {"accept-language", "b"}, {"user-agent", "c"}, {"accept-encoding", "d"}}},
			"PATCH / HTTP/1.1\r\nhost: h\r\nconnection: keep-alive\r\naccept: a\r\naccept-language: b\r\nuser-agent: c\r\naccept-encoding: d\r\nsec-fetch-mode: cors\r\ncontent-length: 0\r\n\r\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := make(chan string, 1)
			client := pipeClient(t, func(conn net.Conn) {
				request, _ := readRequest(conn)
				got <- request
				io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
			})
			response, err := client.Fetch(context.Background(), "http://h/", test.init)
			if err != nil {
				t.Fatal(err)
			}
			response.Body.Close()
			if request := <-got; request != test.want {
				t.Errorf("got  %q\nwant %q", request, test.want)
			}
		})
	}
}

func TestFetchResponses(t *testing.T) {
	t.Parallel()
	for _, test := range []struct{ name, response, status, body, headErr, bodyErr string }{
		{"no reason", "HTTP/1.1 200\r\nContent-Length: 2\r\n\r\nok", "200 ", "ok", "", ""},
		{"UTF-8 reason", "HTTP/1.1 200 \xc3\xa9\xe9\r\nContent-Length: 2\r\n\r\nok", "200 é\uFFFD", "ok", "", ""},
		{"interim", "HTTP/1.1 103 E\r\nLink: x\r\n\r\nHTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok", "200 OK", "ok", "", ""},
		{"status 600", "HTTP/1.1 600 X\r\nContent-Length: 2\r\n\r\nok", "600 X", "ok", "", ""},
		{"trailers", "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n2\r\nok\r\n0\r\nX: y\r\n\r\n", "200 OK", "ok", "", ""},
		{"other transfer coding", "HTTP/1.1 200 OK\r\nTransfer-Encoding: gzip\r\n\r\nok", "200 OK", "ok", "", ""},
		{"100", "HTTP/1.1 100 Continue\r\n\r\nHTTP/1.1 200 OK\r\n\r\n", "", "", "bad response", ""},
		{"zero-padded length", "HTTP/1.1 200 OK\r\nContent-Length: 02\r\n\r\nok", "200 OK", "ok", "", ""},
		{"length and coding", "HTTP/1.1 200 OK\r\nTransfer-Encoding: gzip\r\nContent-Length: 2\r\n\r\nok", "", "", "Response does not match the HTTP/1.1 protocol (Content-Length can't be present with Transfer-Encoding)", ""},
		{"last coding decides", "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked,\r\n\r\n2\r\nok\r\n0\r\n\r\n", "200 OK", "2\r\nok\r\n0\r\n\r\n", "", ""},
		{"other version", "\r\nHTTP/2.0 200  OK \r\nContent-Length: 2\r\n\r\nok", "200  OK ", "ok", "", ""},
		{"line feeds only", "HTTP/1.1 200 OK\nContent-Length: 2\n\nok", "", "", "Response does not match the HTTP/1.1 protocol (Missing expected CR after response line)", ""},
		{"large head", "HTTP/1.1 200 OK\r\nX: " + strings.Repeat("a", 16383) + "\r\n\r\nok", "", "", "Headers Overflow Error", ""},
		{"chunk extensions", "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n0002;a;=b;c=\"d;e\"\r\nok\r\n0\r\n\r\n", "200 OK", "ok", "", ""},
		{"space after chunk size", "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n2 \r\nok\r\n0\r\n\r\n", "200 OK", "", "", "Response does not match the HTTP/1.1 protocol (Invalid character in chunk size)"},
		{"101", "HTTP/1.1 101 S\r\nUpgrade: x\r\n\r\n", "", "", "bad upgrade", ""},
		{"two lengths", "HTTP/1.1 200 OK\r\nContent-Length: 2\r\nContent-Length: 2\r\n\r\nok", "", "", "Response body length does not match content-length header", ""},
		{"closed before head", "", "", "", "other side closed", ""},
		{"cut body", "HTTP/1.1 200 OK\r\nContent-Length: 9\r\n\r\nok", "200 OK", "ok", "", "other side closed"},
		{"cut chunk", "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n4\r\nok", "200 OK", "ok", "", "other side closed"},
		{"six codings", "HTTP/1.1 200 OK\r\nContent-Encoding: gzip,gzip,gzip,gzip,gzip,gzip\r\n\r\n", "", "", "too many content-encodings in response: 6, maximum allowed is 5", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := pipeClient(t, func(conn net.Conn) {
				readRequest(conn)
				io.WriteString(conn, test.response)
			})
			response, err := client.Fetch(context.Background(), "http://h/", FetchInit{})
			if test.headErr != "" {
				wantError(t, err, "TypeError", "fetch failed", test.headErr)
				return
			}
			if err != nil {
				t.Fatal(err, errors.Unwrap(err))
			}
			defer response.Body.Close()
			if status := fmt.Sprint(response.Status, " ", response.StatusText); status != test.status {
				t.Errorf("got status %q", status)
			}
			body, err := io.ReadAll(response.Body)
			if string(body) != test.body {
				t.Errorf("got body %q", body)
			}
			if test.bodyErr != "" {
				wantError(t, err, "TypeError", "terminated", test.bodyErr)
			} else if err != nil {
				t.Error(err)
			}
		})
	}
}

// TestFetchResponsesMatchNode checks how Node.js 26.15.1 took malformed and
// unusual responses, recorded in testdata/http1_responses.json. Every character
// of a response is one byte.
func TestFetchResponsesMatchNode(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile("testdata/http1_responses.json")
	if err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		Status    int
		Text      string
		Headers   [][]string
		Body      string
		Error     string
		BodyError string
	}
	var recording []struct {
		Name, Response string
		Result         outcome
	}
	if err := json.Unmarshal(data, &recording); err != nil {
		t.Fatal(err)
	}
	for _, record := range recording {
		t.Run(record.Name, func(t *testing.T) {
			raw, err := toByteString(record.Response)
			if err != nil {
				t.Fatal(err)
			}
			client := pipeClient(t, func(conn net.Conn) {
				readRequest(conn)
				io.WriteString(conn, raw)
			})
			var got outcome
			response, err := client.Fetch(context.Background(), "http://h/", FetchInit{Redirect: RedirectManual})
			if err != nil {
				got.Error = testvec.ErrorName(err) + ": " + err.Error()
			} else {
				got = outcome{Status: response.Status, Text: response.StatusText, Headers: pairsOf(response.Headers.Lines())}
				if response.Body != nil {
					body, err := io.ReadAll(response.Body)
					if err != nil {
						got.BodyError = testvec.ErrorName(err) + ": " + err.Error()
					}
					got.Body = decodeLatin1(string(body))
				}
			}
			if !reflect.DeepEqual(got, record.Result) {
				t.Errorf("got  %+v\nwant %+v", got, record.Result)
			}
		})
	}
}

func TestFetchContentCodings(t *testing.T) {
	t.Parallel()
	text := []byte(strings.Repeat("hello world ", 20))
	compress := func(create func(io.Writer) io.WriteCloser) []byte {
		var out bytes.Buffer
		w := create(&out)
		w.Write(text)
		w.Close()
		return out.Bytes()
	}
	gz := compress(func(w io.Writer) io.WriteCloser { return gzip.NewWriter(w) })
	zl := compress(func(w io.Writer) io.WriteCloser { return zlib.NewWriter(w) })
	raw := compress(func(w io.Writer) io.WriteCloser { r, _ := flate.NewWriter(w, 6); return r })
	br := compress(func(w io.Writer) io.WriteCloser { return brotli.NewWriter(w) })
	zs := compress(func(w io.Writer) io.WriteCloser { r, _ := zstd.NewWriter(w); return r })
	junk := []byte("JUNK")
	double := string(text) + string(text)
	for _, test := range []struct {
		name, coding string
		data         []byte
		want         string // "partial" for any prefix, "error" for a failure
	}{
		{"gzip", "gzip", gz, string(text)},
		{"x-gzip", "X-GZIP", gz, string(text)},
		{"gzip truncated", "gzip", gz[:len(gz)-12], "partial"},
		{"gzip without trailer", "gzip", gz[:len(gz)-4], string(text)},
		{"gzip junk", "gzip", slices.Concat(gz, junk), "error"},
		{"gzip zero padding", "gzip", slices.Concat(gz, make([]byte, 9)), string(text)},
		{"gzip members", "gzip", slices.Concat(gz, gz), double},
		{"gzip empty", "gzip", nil, ""},
		{"gzip garbage", "gzip", junk, "error"},
		{"gzip bad checksum", "gzip", slices.Concat(gz[:len(gz)-8], make([]byte, 8)), "error"},
		{"deflate", "deflate", zl, string(text)},
		{"deflate raw", "deflate", raw, string(text)},
		{"deflate junk", "deflate", slices.Concat(zl, junk), string(text)},
		{"br", "br", br, string(text)},
		{"br truncated", "br", br[:len(br)-3], "partial"},
		{"br junk", "br", slices.Concat(br, junk), string(text)},
		{"zstd truncated", "zstd", zs[:len(zs)-3], "error"},
		{"zstd frames", "zstd", slices.Concat(zs, zs), double},
		{"zstd junk", "zstd", slices.Concat(zs, junk), string(text)},
		{"zstd empty", "zstd", nil, "error"},
		{"stacked", "deflate, gzip", func() []byte {
			var out bytes.Buffer
			w := gzip.NewWriter(&out)
			w.Write(zl)
			w.Close()
			return out.Bytes()
		}(), string(text)},
		{"identity in the list", "identity, gzip", gz, string(gz)},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := pipeClient(t, reply(fmt.Sprintf("HTTP/1.1 200 OK\r\nContent-Encoding: %s\r\nContent-Length: %d\r\n\r\n%s", test.coding, len(test.data), test.data)))
			response, err := client.Fetch(context.Background(), "http://h/", FetchInit{})
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			got, err := io.ReadAll(response.Body)
			switch test.want {
			case "error":
				wantError(t, err, "TypeError", "terminated", "")
			case "partial":
				if err != nil || !bytes.HasPrefix(text, got) {
					t.Errorf("got %q, %v", got, err)
				}
			default:
				if err != nil || string(got) != test.want {
					t.Errorf("got %q, %v", got, err)
				}
			}
			if value, _ := response.Headers.Get("content-encoding"); value != test.coding {
				t.Errorf("content-encoding is now %q", value)
			}
		})
	}
}

// flusher is a compressor that can end a block.
type flusher interface {
	io.WriteCloser
	Flush() error
}

func TestDecodingIsIncremental(t *testing.T) {
	t.Parallel()
	for coding, create := range map[string]func(io.Writer) flusher{
		"gzip":    func(w io.Writer) flusher { return gzip.NewWriter(w) },
		"deflate": func(w io.Writer) flusher { return zlib.NewWriter(w) },
		"br":      func(w io.Writer) flusher { return brotli.NewWriter(w) },
		"zstd":    func(w io.Writer) flusher { r, _ := zstd.NewWriter(w); return r },
	} {
		for kind, decoders := range map[string]ContentDecoders{
			"stream": slices.Concat(builtinDecoders, extendedDecoders), "fetch": fetchContentDecoders,
		} {
			t.Run(coding+" "+kind, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					source, sink := io.Pipe()
					body, err := decoders.find(coding).Decode(source)
					if err != nil {
						t.Fatal(err)
					}
					received := make(chan string)
					go func() {
						defer close(received)
						buf := make([]byte, 100)
						for {
							n, err := body.Read(buf)
							if n > 0 {
								received <- string(buf[:n])
							}
							if err != nil {
								if err != io.EOF {
									t.Error(err)
								}
								return
							}
						}
					}()
					w := create(sink)
					for i := range 3 {
						event := fmt.Sprintf("data: %d\n\n", i)
						var got string
						done := make(chan struct{})
						go func() {
							defer close(done)
							for got != event {
								got += <-received
							}
						}()
						io.WriteString(w, event)
						w.Flush()
						<-done // deadlocks unless the event is delivered now
					}
					w.Close()
					sink.Close()
					if rest, ok := <-received; ok {
						t.Errorf("extra data %q", rest)
					}
				})
			})
		}
	}
}

func TestFetchRedirects(t *testing.T) {
	t.Parallel()
	// A path is "/<status>/<next>", answered by a redirect to "/<next>".
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "other %s auth=%q key=%q", r.Method, r.Header.Get("Authorization"), r.Header.Get("X-Apikey"))
	}))
	t.Cleanup(other.Close)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch path := r.URL.Path; path {
		case "/loop":
			w.Header().Set("Location", "/loop")
			w.WriteHeader(302)
		case "/other":
			w.Header().Set("Location", other.URL)
			w.WriteHeader(307)
		case "/ftp":
			w.Header().Set("Location", "ftp://h/")
			w.WriteHeader(302)
		case "/utf8":
			w.Header().Set("Location", "/é")
			w.WriteHeader(302)
		case "/none":
			w.WriteHeader(302)
			io.WriteString(w, "no location")
		case "/301", "/302", "/303", "/307", "/308":
			w.Header().Set("Location", "/end?x=1#frag")
			status := 0
			fmt.Sscan(path[1:], &status)
			w.WriteHeader(status)
		default:
			fmt.Fprintf(w, "%s %s %q %q", r.Method, r.URL.RequestURI(), body, r.Header.Get("Content-Type"))
		}
	}))
	t.Cleanup(server.Close)
	client := newTestClient(t)
	fetch := func(path string, init FetchInit) (string, *Response, error) {
		response, err := client.Fetch(context.Background(), server.URL+path, init)
		if err != nil {
			return "", nil, err
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		return string(body), response, err
	}
	for _, test := range []struct{ method, path, want string }{
		{"POST", "/301", `GET /end?x=1 "" ""`},
		{"POST", "/302", `GET /end?x=1 "" ""`},
		{"PUT", "/303", `GET /end?x=1 "" ""`},
		{"PUT", "/301", `PUT /end?x=1 "b" "text/plain;charset=UTF-8"`},
		{"POST", "/307", `POST /end?x=1 "b" "text/plain;charset=UTF-8"`},
		{"POST", "/308", `POST /end?x=1 "b" "text/plain;charset=UTF-8"`},
		{"POST", "/none", "no location"},
		{"POST", "/utf8", `GET /%C3%A9 "" ""`},
	} {
		got, response, err := fetch(test.path, FetchInit{Method: test.method, Body: TextBody("b")})
		if err != nil || got != test.want {
			t.Errorf("%s %s: got %s, %v", test.method, test.path, got, err)
			continue
		}
		if test.path == "/301" && (!response.Redirected || response.URL != server.URL+"/end?x=1") {
			t.Errorf("got URL %s, redirected %v", response.URL, response.Redirected)
		}
	}
	credentials := []HeaderLine{{"authorization", "Bearer x"}, {"x-apikey", "k"}}
	if got, _, err := fetch("/other", FetchInit{Headers: credentials}); err != nil || got != `other GET auth="" key="k"` {
		t.Errorf("got %s, %v", got, err)
	}
	_, _, err := fetch("/loop", FetchInit{})
	wantError(t, err, "TypeError", "fetch failed", "redirect count exceeded")
	_, _, err = fetch("/ftp", FetchInit{})
	wantError(t, err, "TypeError", "fetch failed", "unknown scheme")
	_, _, err = fetch("/301", FetchInit{Redirect: RedirectError})
	wantError(t, err, "TypeError", "fetch failed", "unexpected redirect")
	_, _, err = fetch("/307", FetchInit{Method: "POST", Body: newFakeSource(1, [][]byte{[]byte("b")}, nil)})
	wantError(t, err, "TypeError", "fetch failed", "request body cannot be replayed for a redirect")
}

func TestFetchReusesConnections(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var connections atomic.Int32
		client := pipeClient(t, func(conn net.Conn) {
			connections.Add(1)
			reply("HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok")(conn)
		})
		fetch := func(init FetchInit) *Response {
			response, err := client.Fetch(context.Background(), "http://h/", init)
			if err != nil {
				t.Fatal(err)
			}
			return response
		}
		read := func(init FetchInit) {
			response := fetch(init)
			io.ReadAll(response.Body)
			response.Body.Close()
		}
		expect := func(what string, want int32) {
			t.Helper()
			if got := connections.Load(); got != want {
				t.Errorf("%s: %d connections, want %d", what, got, want)
			}
		}
		read(FetchInit{Method: "POST", Body: TextBody("x")})
		read(FetchInit{})
		expect("sequential requests", 1)
		first, second := fetch(FetchInit{}), fetch(FetchInit{})
		expect("overlapping requests", 2)
		second.Body.Close()
		io.ReadAll(first.Body)
		read(FetchInit{})
		expect("after an unread body", 2)
		time.Sleep(5 * time.Second)
		read(FetchInit{})
		expect("after the idle timeout", 3)
		read(FetchInit{Headers: []HeaderLine{{"connection", "close"}}})
		read(FetchInit{})
		expect("after connection: close", 4)
	})
}

func TestFetchConcurrently(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Write(body)
	}))
	t.Cleanup(server.Close)
	client := newTestClient(t)
	var group sync.WaitGroup
	for i := range 16 {
		group.Go(func() {
			for j := range 20 {
				want := strings.Repeat(fmt.Sprint(i, j, " "), 5000)
				response, err := client.Fetch(context.Background(), server.URL, FetchInit{Method: "POST", Body: TextBody(want)})
				if err != nil {
					t.Error(err, errors.Unwrap(err))
					return
				}
				got, err := io.ReadAll(response.Body)
				response.Body.Close()
				if string(got) != want || err != nil {
					t.Errorf("got %d bytes, %v", len(got), err)
				}
			}
		})
	}
	group.Wait()
}

func TestFetchTimeouts(t *testing.T) {
	t.Parallel()
	hang := func(response string) func(net.Conn) {
		return func(conn net.Conn) {
			readRequest(conn)
			io.WriteString(conn, response)
			io.Copy(io.Discard, conn)
		}
	}
	t.Run("connect", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			client := NewClient(ClientOptions{Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
				<-ctx.Done()
				return nil, ctx.Err()
			}})
			start := time.Now()
			_, err := client.Fetch(context.Background(), "http://h/", FetchInit{})
			wantError(t, err, "TypeError", "fetch failed", "Connect Timeout Error (attempted address: h:80, timeout: 10000ms)")
			if elapsed := time.Since(start); elapsed != 10*time.Second {
				t.Errorf("after %v", elapsed)
			}
		})
	})
	t.Run("headers", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			_, err := pipeClient(t, hang("")).Fetch(context.Background(), "http://h/", FetchInit{})
			wantError(t, err, "TypeError", "fetch failed", "Headers Timeout Error")
			if elapsed := time.Since(start); elapsed != 300*time.Second {
				t.Errorf("after %v", elapsed)
			}
		})
	})
	t.Run("body", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			response, err := pipeClient(t, hang("HTTP/1.1 200 OK\r\n\r\nok")).Fetch(context.Background(), "http://h/", FetchInit{})
			if err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Hour) // a slow reader is not a slow server
			start := time.Now()
			got, err := io.ReadAll(response.Body)
			wantError(t, err, "TypeError", "terminated", "Body Timeout Error")
			if elapsed := time.Since(start); string(got) != "ok" || elapsed != 300*time.Second {
				t.Errorf("got %q after %v", got, elapsed)
			}
		})
	})
}

func TestFetchCancellation(t *testing.T) {
	t.Parallel()
	stop := errors.New("stop")
	serve := func(response string) func(net.Conn) {
		return func(conn net.Conn) {
			readRequest(conn)
			io.WriteString(conn, response)
			io.Copy(io.Discard, conn) // returns only when the client gives up
		}
	}
	t.Run("before", func(t *testing.T) {
		ctx, cancel := context.WithCancelCause(context.Background())
		cancel(stop)
		source := newFakeSource(0, nil, nil)
		_, err := pipeClient(t, serve("")).Fetch(ctx, "http://h/", FetchInit{Method: "POST", Stream: source})
		if err != stop || !source.isClosed() {
			t.Errorf("got %v, source closed: %v", err, source.isClosed())
		}
	})
	t.Run("awaiting head", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			time.AfterFunc(time.Second, cancel)
			_, err := pipeClient(t, serve("")).Fetch(ctx, "http://h/", FetchInit{})
			wantError(t, err, "AbortError", "This operation was aborted", "")
		})
	})
	t.Run("reading the body", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(context.Background())
			response, err := pipeClient(t, serve("HTTP/1.1 200 OK\r\nContent-Encoding: gzip\r\n\r\n")).Fetch(ctx, "http://h/", FetchInit{})
			if err != nil {
				t.Fatal(err)
			}
			time.AfterFunc(time.Second, func() { cancel(stop) })
			if _, err := io.ReadAll(response.Body); err != stop {
				t.Errorf("got %v", err)
			}
		})
	})
	t.Run("closing the body", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			response, err := pipeClient(t, serve("HTTP/1.1 200 OK\r\n\r\n")).Fetch(context.Background(), "http://h/", FetchInit{})
			if err != nil {
				t.Fatal(err)
			}
			time.AfterFunc(time.Second, func() { response.Body.Close() })
			if _, err := io.ReadAll(response.Body); err != errBodyClosed {
				t.Errorf("got %v", err)
			}
		})
	})
	t.Run("sending the body", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(context.Background())
			time.AfterFunc(time.Second, func() { cancel(stop) })
			source := newFakeSource(0, [][]byte{[]byte("a")}, nil)
			source.block = true
			client := pipeClient(t, func(conn net.Conn) { io.Copy(io.Discard, conn) })
			if _, err := client.Fetch(ctx, "http://h/", FetchInit{Method: "POST", Stream: source}); err != stop {
				t.Errorf("got %v", err)
			}
			synctest.Wait()
			if !source.isClosed() {
				t.Error("the source was not closed")
			}
		})
	})
}

func TestFetchReportsBodySourceErrors(t *testing.T) {
	t.Parallel()
	failure := &bodysource.Error{Message: "blob is gone"}
	source := newFakeSource(9, [][]byte{[]byte("a")}, failure)
	client := pipeClient(t, func(conn net.Conn) { io.Copy(io.Discard, conn) })
	_, err := client.Fetch(context.Background(), "http://h/", FetchInit{Method: "POST", Body: source})
	wantError(t, err, "TypeError", "fetch failed", "blob is gone")
	if FindBodySourceError(err) != failure {
		t.Error("the source error is not found")
	}
}

func TestFetchSendsStreamsChunked(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		fmt.Fprintln(w, r.TransferEncoding, r.ContentLength, string(body), err)
	}))
	t.Cleanup(server.Close)
	response, err := newTestClient(t).Fetch(context.Background(), server.URL, FetchInit{
		Method: "POST", Stream: newFakeSource(0, [][]byte{[]byte("ab"), []byte("c")}, nil),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if got, _ := io.ReadAll(response.Body); string(got) != "[chunked] -1 abc <nil>\n" {
		t.Errorf("got %s", got)
	}
}

// TestFetchAcceptsEarlyResponses covers a server that answers without reading
// the request body.
func TestFetchAcceptsEarlyResponses(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		client := pipeClient(t, func(conn net.Conn) {
			src := &buffered{r: conn}
			src.more()
			io.WriteString(conn, "HTTP/1.1 413 Too Large\r\nContent-Length: 3\r\n\r\nbig")
			io.Copy(io.Discard, conn) // until the client gives up
		})
		source := newFakeSource(1<<20, nil, nil)
		source.block = true
		response, err := client.Fetch(context.Background(), "http://h/", FetchInit{Method: "POST", Body: source})
		if err != nil {
			t.Fatal(err)
		}
		if body, err := io.ReadAll(response.Body); string(body) != "big" || err != nil || response.Status != 413 {
			t.Errorf("got %d %q, %v", response.Status, body, err)
		}
		synctest.Wait()
		if !source.isClosed() {
			t.Error("the rest of the body is still being sent")
		}
	})
}

func BenchmarkFetchEventStream(b *testing.B) {
	const wire = "HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nTransfer-Encoding: chunked\r\n\r\n9\r\ndata: x\n\n\r\n"
	var event [9]byte
	b.ReportAllocs()
	for b.Loop() {
		src := &buffered{r: strings.NewReader(wire)}
		head, err := readFetchHead(src)
		if err != nil {
			b.Fatal(err)
		}
		body, _, err := head.body(src)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := io.ReadFull(body, event[:]); err != nil {
			b.Fatal(err)
		}
		b.ReportMetric(float64(cap(src.storage)), "buffer-B/stream")
	}
}

func TestFetchLongChunkedStream(t *testing.T) {
	payload := strings.Repeat("data: abcdefghijklmnopqrstuvwxyz\n\n", 32768)
	client := pipeClient(t, func(conn net.Conn) {
		readRequest(conn)
		fmt.Fprintf(conn, "HTTP/1.1 200 OK\r\nX-Test: %s\r\nTransfer-Encoding: chunked\r\n\r\n", strings.Repeat("a", 9000))
		fmt.Fprintf(conn, "%x;tag=%s\r\n%s\r\n9\r\ndata: x\n\n\r\n0\r\nX-End: ok\r\n\r\n", len(payload), strings.Repeat("b", 20000), payload)
	})
	response, err := client.Fetch(context.Background(), "http://h/", FetchInit{})
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil || string(data) != payload+"data: x\n\n" {
		t.Fatalf("got %d body bytes, err %v", len(data), err)
	}
}
