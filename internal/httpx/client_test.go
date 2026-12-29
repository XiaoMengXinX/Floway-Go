package httpx

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

// rawServer runs serve for every connection to a loopback port.
func rawServer(t testing.TB, serve func(conn net.Conn)) (port int) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				serve(conn)
			}()
		}
	}()
	return listener.Addr().(*net.TCPAddr).Port
}

func newTestClient(t testing.TB) *Client {
	client := NewClient(ClientOptions{})
	t.Cleanup(client.CloseIdleConnections)
	return client
}

// readRequest returns the next request on conn as sent.
func readRequest(conn net.Conn) (string, error) {
	var request bytes.Buffer
	src := &buffered{r: io.TeeReader(conn, &request)}
	for {
		if head, body, ok := strings.Cut(request.String(), crlf+crlf); ok {
			length := 0
			for line := range strings.SplitSeq(head, crlf) {
				if name, value, _ := strings.Cut(line, ": "); name == "content-length" {
					length, _ = strconv.Atoi(value)
				}
			}
			if len(body) >= length {
				return request.String(), nil
			}
		}
		if err := src.more(); err != nil {
			return request.String(), err
		}
	}
}

func testDirectFetcher(c *testvec.Case) {
	response, _ := c.Field("server").([]byte)
	var connections atomic.Int32
	requests := make(chan string, 1)
	port := rawServer(c, func(conn net.Conn) {
		connections.Add(1)
		request, err := readRequest(conn)
		if err != nil {
			return
		}
		requests <- request
		conn.Write(response)
	})
	url := testvec.Arg[string](c, 0)
	if strings.Contains(url, "{closed port}") {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			c.Fatal(err)
		}
		port = listener.Addr().(*net.TCPAddr).Port
		listener.Close()
	}
	url = strings.NewReplacer("{port}", strconv.Itoa(port), "{closed port}", strconv.Itoa(port)).Replace(url)

	arg := testvec.Arg[*jsonx.Object](c, 1)
	init := FetchInit{Headers: linesOf(arg.Field("headers"))}
	init.Method, _ = arg.String("method")
	if arg.Field("redirect") == "manual" {
		init.Redirect = RedirectManual
	}
	switch body := arg.Field("body").(type) {
	case string:
		init.Body = TextBody(body)
	case []byte:
		init.Body = BytesBody(body)
	case *jsonx.Object:
		init.Body = replayableOf(c, body)
	}
	got, err := newTestClient(c).Fetch(context.Background(), url, init)
	if want := c.WantError(); want != nil || err != nil {
		if err != nil && strings.Contains(string(mustJSON(c.Raw)), "connect ECONNREFUSED") {
			cause := errors.Unwrap(err).(*SystemError)
			cause.Message = strings.ReplaceAll(cause.Message, strconv.Itoa(port), "{port}")
		}
		c.CheckError(err)
		return
	}
	body, err := io.ReadAll(got.Body)
	if err != nil {
		c.Error(err)
	}
	c.Diff("result", c.Raw.Field("result"), jsonx.NewObject(
		jsonx.M("status", testvec.Normalize(got.Status)), jsonx.M("statusText", got.StatusText),
		jsonx.M("headers", testvec.Normalize(pairsOf(got.Headers.Lines()))),
		jsonx.M("redirected", got.Redirected), jsonx.M("body", string(body)),
	))
	request := decodeLatin1(<-requests)
	c.Diff("request", c.Raw.Field("request"), strings.ReplaceAll(request, strconv.Itoa(port), "{port}"))
	c.Diff("connections", c.Raw.Field("connections"), int(connections.Load()))
}

func mustJSON(v jsonx.Value) []byte {
	data, err := jsonx.Encode(v)
	if err != nil {
		panic(err)
	}
	return data
}

func TestDirectDataHEAD(t *testing.T) {
	r, err := NewClient(ClientOptions{}).Fetch(t.Context(), "data:,abc?", FetchInit{Method: "HEAD"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != 200 || r.Body != nil || r.URL != "data:,abc?" {
		t.Fatalf("response = %+v", r)
	}
}

func TestDirectReplayHeadersBeforeOpen(t *testing.T) {
	body := newFakeSource(0, nil, nil)
	_, err := NewClient(ClientOptions{}).Fetch(t.Context(), "data:,abc", FetchInit{Method: "POST", Body: body, Headers: []HeaderLine{{Name: "bad name"}}})
	if err == nil || err.Error() != "Headers.append: \"bad name\" is an invalid header name." || body.opened != 0 {
		t.Fatalf("err=%v opens=%d", err, body.opened)
	}
}
