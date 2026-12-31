package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	gwruntime "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"golang.org/x/text/encoding/charmap"
)

// Separate pipes allow the client to send FIN while it continues reading.
type halfPipe struct {
	net.Conn
	out net.Conn
}

func (p halfPipe) Write(b []byte) (int, error) { return p.out.Write(b) }
func (p halfPipe) Close() error                { p.out.Close(); return p.Conn.Close() }

type httpTrace struct {
	response       string
	closed         bool
	elapsed        time.Duration
	events         []any
	log            []string
	signal, stream *jsonx.Object
}

func headerPairs(lines []httpx.HeaderLine) [][]string {
	a := make([][]string, 0, len(lines))
	for _, h := range lines {
		a = append(a, []string{h.Name, h.Value})
	}
	return a
}

func requestFrames(c *testvec.Case) []any {
	if gen, ok := c.Raw.Object("generate"); ok {
		path := "/" + strings.Repeat("u", max(0, int(nodeNum(gen, "targetLength"))-1))
		head := "GET " + path + " HTTP/1.1\r\nHost: x.test\r\n"
		if n := int(nodeNum(gen, "headerValueLength")); n > 0 {
			head += "X-Big: " + strings.Repeat("a", n) + "\r\n"
		}
		return []any{head + strings.Repeat("a: b\r\n", int(nodeNum(gen, "headerCount"))) + "\r\n"}
	}
	if !c.Raw.Has("send") {
		return []any{"GET / HTTP/1.1\r\nHost: x.test\r\n\r\n", nodeObj("wait", 60), nodeObj("destroy", true)}
	}
	return c.Field("send").(*jsonx.Array).Items()
}

func sendFrame(in, out net.Conn, part any) {
	switch v := part.(type) {
	case string:
		b, _ := charmap.ISO8859_1.NewEncoder().Bytes([]byte(v))
		in.Write(b)
	case []byte:
		in.Write(v)
	case *jsonx.Object:
		switch {
		case v.Has("wait"):
			time.Sleep(time.Duration(nodeNum(v, "wait")) * time.Millisecond)
		case v.Has("frame"):
			frame, _ := v.Object("frame")
			n := int(nodeNum(frame, "length")) - 14
			data := append(binary.BigEndian.AppendUint64([]byte{0x81, 0xff}, uint64(n)), 1, 2, 3, 4)
			for i := range n {
				data = append(data, 'a'^byte(i%4+1))
			}
			in.Write(data)
		case v.Has("end"):
			in.Close()
		case v.Has("destroy"):
			in.Close()
			out.Close()
		}
	}
}

func (t *httpTrace) webSocketHandler(w http.ResponseWriter, r *http.Request) error {
	switch r.URL.Path {
	case "/no":
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Why", "no")
		w.WriteHeader(403)
		io.WriteString(w, "{}")
	case "/ok":
		io.WriteString(w, "plain")
	case "/throw":
		return errors.New("bad")
	case "/ws":
		events := gwruntime.WebSocketHandlers{
			OnOpen: func(gwruntime.WebSocketSocket) { t.events = append(t.events, []any{"open"}) },
			OnError: func(err error, s gwruntime.WebSocketSocket) {
				t.events = append(t.events, []any{"error", err.Error(), err.(*httpx.SystemError).Code})
			},
			OnClose: func(info httpx.CloseInfo, s gwruntime.WebSocketSocket) {
				t.events = append(t.events, []any{"close", info.Code, info.Reason})
			},
			OnMessage: func(m httpx.Message, s gwruntime.WebSocketSocket) {
				var data any = m.Text
				size := jsonx.UTF16Len(m.Text)
				if m.Binary {
					data = m.Data
				} else if size > 200 {
					data = nodeObj("length", size)
				}
				t.events = append(t.events, []any{"message", data})
				switch {
				case m.Binary:
					s.Send(m)
				case size > 200:
					s.Send(httpx.Message{Text: fmt.Sprintf("len %d", size)})
				case m.Text == "throw":
					panic(errors.New("handler"))
				case m.Text == "state":
					s.Send(httpx.Message{Text: strconv.Itoa(s.ReadyState())})
				case m.Text == "close":
					s.(gwruntime.WebSocketCloser).Close(4001, "bye")
				case m.Text == "close0":
					s.(gwruntime.WebSocketCloser).Close(0, "")
				default:
					s.Send(httpx.Message{Text: "echo:" + m.Text})
				}
			},
		}
		return UpgradeNodeWebSocket(w, r, events, []httpx.HeaderLine{{Name: "X-Up", Value: "1"}, {Name: "X-Up", Value: "2"}, {Name: "Content-Length", Value: "9"}, {Name: "Set-Cookie", Value: "a=1"}})
	default:
		w.WriteHeader(404)
		io.WriteString(w, "404 Not Found")
	}
	return nil
}

func (t *httpTrace) handler(kind string, reply *jsonx.Object) gwruntime.Handler {
	return func(dst http.ResponseWriter, r *http.Request) error {
		w := dst.(*nodeResponse)
		switch kind {
		case "echo":
			var body any
			if b, ok := r.Body.(*incomingBody); ok {
				text, err := b.text()
				if err != nil {
					body = nodeObj("error", testvec.ErrorName(err)+": "+err.Error())
				} else {
					body = text
				}
			}
			data, err := jsonx.Encode(nodeObj("method", r.Method, "url", r.Context().Value(requestURLKey{}), "headers", headerPairs(headerLines(r.Header)), "body", body))
			if err != nil {
				return err
			}
			w.objectHeaders([]httpx.HeaderLine{{Name: "x-echo", Value: "1"}})
			_, err = w.Write(data)
			return err
		case "counts values of header a":
			fmt.Fprint(w, len(strings.Split(r.Header.Get("a"), ", ")))
		case "returns x", "":
			io.Copy(io.Discard, r.Body)
			io.WriteString(w, "x")
		case "returns early without reading the body":
			w.pairs = true
			w.Header().Set("x-a", "1")
			io.WriteString(w, "early")
		case "reads the body twice and returns the error":
			b := r.Body.(*incomingBody)
			b.text()
			_, err := b.text()
			io.WriteString(w, testvec.ErrorName(err)+": "+err.Error())
		case "waits 150ms and returns late":
			io.Copy(io.Discard, r.Body)
			select {
			case <-r.Context().Done():
				t.signal = nodeObj("aborted", true, "reason", context.Cause(r.Context()).Error())
			case <-time.After(150 * time.Millisecond):
				io.WriteString(w, "late")
			}
		case "endless stream":
			w.Flush()
			for {
				select {
				case <-r.Context().Done():
					t.stream = nodeObj("cancelled", true, "reason", nil)
					return nil
				case <-time.After(10 * time.Millisecond):
					if _, e := io.WriteString(w, "xxxxxxxxxx"); e != nil {
						t.stream = nodeObj("cancelled", true, "reason", nil)
						return e
					}
				}
			}
		case "returns `reply`":
			if reply.Has("status") {
				w.WriteHeader(int(nodeNum(reply, "status")))
			}
			if pairs, ok := reply.Array("headers"); ok {
				var lines []httpx.HeaderLine
				for _, pair := range pairs.All() {
					p := pair.(*jsonx.Array)
					lines = append(lines, httpx.HeaderLine{Name: p.At(0).(string), Value: p.At(1).(string)})
				}
				if nodeStr(reply, "headerKind") == "object" {
					w.objectHeaders(lines)
				} else {
					w.pairs = true
					for _, h := range lines {
						w.Header().Add(h.Name, h.Value)
					}
				}
			}
			switch body := reply.Field("body").(type) {
			case string:
				io.WriteString(w, body)
			case []byte:
				w.Write(body)
			case *jsonx.Object:
				w.Flush()
				stream, _ := body.Array("stream")
				for _, item := range stream.All() {
					if n, ok := item.(jsonx.Number); ok {
						time.Sleep(time.Duration(n.Float64()) * time.Millisecond)
					} else {
						io.WriteString(w, item.(string))
					}
				}
				if msg, ok := body.String("error"); ok {
					return errors.New(msg)
				}
			}
		case "rejects TimeoutError":
			return &httpx.SystemError{Name: "TimeoutError", Message: "bad"}
		case "rejects Error(\"bad\")":
			return errors.New("bad")
		case "throws Error(\"bad\")":
			panic(errors.New("bad"))
		default:
			panic(kind)
		}
		return nil
	}
}

var responseDate = regexp.MustCompile(`Date: \w+, \d+ \w+ \d+ \d+:\d+:\d+ GMT`)

func runHTTPVector(c *testvec.Case) {
	ws := c.Field("symbol") == "upgradeNodeWebSocket"
	trace := httpTrace{events: []any{}}
	reply, _ := c.Field("reply").(*jsonx.Object)
	fetch := trace.handler(nodeStr(c.Raw, "handler"), reply)
	if ws {
		fetch = trace.webSocketHandler
	}
	frames := requestFrames(c)
	s := NewHTTPServer(fetch, "127.0.0.1")
	s.log = func(msg string) { trace.log = append(trace.log, msg) }
	tune, _ := c.Raw.Object("tune")
	for k, d := range map[string]*time.Duration{"keepAliveTimeout": &s.KeepAliveTimeout, "keepAliveTimeoutBuffer": &s.KeepAliveTimeoutBuffer, "headersTimeout": &s.HeadersTimeout, "requestTimeout": &s.RequestTimeout} {
		if tune.Has(k) {
			*d = time.Duration(nodeNum(tune, k)) * time.Millisecond
		}
	}
	observe := 150 * time.Millisecond
	if c.Raw.Has("afterMs") {
		observe = 100 * time.Second
	} else if c.Field("name") == "server close, client silent" {
		observe = 31 * time.Second
	} else if strings.HasPrefix(nodeStr(c.Raw, "handler"), "returns early") || tune != nil {
		observe = time.Second
	}
	synctest.Test(c.TB.(*testing.T), func(t *testing.T) {
		a, in := net.Pipe()
		b, out := net.Pipe()
		start := time.Now()
		done := make(chan struct{})
		var raw bytes.Buffer
		go func() { s.ServeConn(halfPipe{a, b}); close(done) }()
		go io.Copy(&raw, out)
		for _, part := range frames {
			sendFrame(in, out, part)
		}
		select {
		case <-done:
			trace.closed = true
		case <-time.After(observe):
		}
		trace.elapsed = time.Since(start)
		in.Close()
		<-done
		synctest.Wait()
		out.Close()
		trace.response = responseDate.ReplaceAllString(raw.String(), "Date: <date>")
	})
	if c.Raw.Has("closed") {
		c.Diff("closed", c.Field("closed"), trace.closed)
	}
	if c.Raw.Has("afterMs") {
		if delta := trace.elapsed.Milliseconds() - int64(nodeNum(c.Raw, "afterMs")); delta < -100 || delta > 100 {
			c.Errorf("elapsed %s", trace.elapsed)
		}
	}
	if ws {
		head, body, _ := strings.Cut(trace.response, "\r\n\r\n")
		c.Diff("head", c.Field("responseHead"), head+"\r\n\r\n")
		if c.Raw.Has("framesHex") {
			c.Diff("frames", c.Field("framesHex"), hex.EncodeToString([]byte(body)))
		} else {
			c.Diff("body", c.Field("body"), body)
		}
		c.Diff("events", c.Field("events"), trace.events)
	} else {
		response, _ := charmap.ISO8859_1.NewDecoder().String(trace.response)
		switch c.Field("response") {
		case "<200>":
			if !strings.HasPrefix(response, "HTTP/1.1 200 OK") {
				c.Error(response)
			}
		case "<head and some chunks>":
			if !strings.Contains(response, "\r\na\r\nxxxxxxxxxx\r\n") {
				c.Error(response)
			}
		default:
			c.Diff("response", c.Field("response"), response)
		}
	}
	if c.Raw.Has("log") {
		c.Diff("log", c.Field("log"), trace.log)
	}
	if c.Raw.Has("stderr") {
		c.Diff("stderr", c.Field("stderr"), trace.log)
	}
	if c.Raw.Has("signal") {
		c.Diff("signal", c.Field("signal"), trace.signal)
	}
	if c.Raw.Has("stream") {
		c.Diff("stream", c.Field("stream"), trace.stream)
	}
}

func TestWebSocketCloseInfo(t *testing.T) {
	server, client := net.Pipe()
	defer client.Close()
	var got httpx.CloseInfo
	ws := &webSocket{Raw: server, events: gwruntime.WebSocketHandlers{
		OnClose: func(info httpx.CloseInfo, _ gwruntime.WebSocketSocket) { got = info },
	}, log: func(string) {}}
	done := make(chan struct{})
	go func() { ws.run(bufio.NewReader(server)); close(done) }()
	if _, err := client.Write([]byte{0x88, 0x82, 0, 0, 0, 0, 0x03, 0xe8}); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(client, make([]byte, 4)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("websocket did not finish")
	}
	if got.Code != 1000 || got.Reason != "" || got.WasClean {
		t.Fatalf("got %+v", got)
	}
}

func TestWebSocketFragmentLimit(t *testing.T) {
	frame := func(op byte, fin bool) []byte {
		head := op
		if fin {
			head |= 0x80
		}
		return []byte{head, 0x80, 0, 0, 0, 0}
	}
	data := frame(1, false)
	for range 16383 {
		data = append(data, frame(0, false)...)
	}
	data = append(data, frame(0, true)...)
	ws := &webSocket{events: gwruntime.WebSocketHandlers{}, log: func(string) {}}
	_, err := ws.receive(bufio.NewReader(bytes.NewReader(data)))
	limit, ok := err.(*frameError)
	if !ok {
		t.Fatalf("error = %#v", err)
	}
	if limit.status != 1008 || limit.Name != "RangeError" || limit.Code != "WS_ERR_TOO_MANY_BUFFERED_PARTS" || limit.Message != "Too many message fragments" {
		t.Fatalf("fragment limit error = %+v, status %d", limit.SystemError, limit.status)
	}
}

func TestHTTPServerClose(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	s := NewHTTPServer(func(w http.ResponseWriter, r *http.Request) error {
		if r.URL.Path == "/slow" {
			close(started)
			<-release
		}
		_, err := io.WriteString(w, r.URL.Path)
		return err
	}, "127.0.0.1")
	activeServer, activeClient := net.Pipe()
	idleServer, idleClient := net.Pipe()
	defer activeClient.Close()
	defer idleClient.Close()
	activeDone, idleDone := make(chan struct{}), make(chan struct{})
	go func() { s.ServeConn(activeServer); close(activeDone) }()
	go func() { s.ServeConn(idleServer); close(idleDone) }()
	if _, err := activeClient.Write([]byte("GET /slow HTTP/1.1\r\nHost: x.test\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	<-started
	deadline := time.Now().Add(time.Second)
	for {
		s.mu.Lock()
		n := len(s.connections)
		s.mu.Unlock()
		if n == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("connections not registered")
		}
		time.Sleep(time.Millisecond)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	idleClient.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := idleClient.Read(make([]byte, 1)); err == nil {
		t.Fatal("idle connection stayed open")
	}
	close(release)
	reader := bufio.NewReader(activeClient)
	response, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || string(body) != "/slow" {
		t.Fatalf("active response: %q, %v", body, err)
	}
	if _, err := activeClient.Write([]byte("GET /next HTTP/1.1\r\nHost: x.test\r\nConnection: close\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	response, err = http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	body, err = io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || string(body) != "/next" {
		t.Fatalf("next response: %q, %v", body, err)
	}
	select {
	case <-activeDone:
	case <-time.After(time.Second):
		t.Fatal("active connection did not finish")
	}
	select {
	case <-idleDone:
	case <-time.After(time.Second):
		t.Fatal("idle connection did not finish")
	}
}

func TestNodeHTTP(t *testing.T) {
	for _, file := range []string{"httpServer", "httpServerTimeouts", "webSocket"} {
		nodeVectors(t, file, runHTTPVector)
	}
}

func TestRequestLineAcrossBuffers(t *testing.T) {
	for _, n := range []int{4095, 4096, 8191, 32766} {
		line := strings.Repeat("a", n)
		r := bufio.NewReader(strings.NewReader(line + "\r\nend\r\n"))
		if got, err := readLine(r); err != nil || got != line {
			t.Fatalf("line length %d: got %d, %v", n, len(got), err)
		}
		if next, err := readLine(r); err != nil || next != "end" {
			t.Fatalf("next line: %q, %v", next, err)
		}
	}
	for n, want := range map[int]error{4096: io.ErrUnexpectedEOF, 32768: bufio.ErrBufferFull} {
		if _, err := readLine(bufio.NewReader(strings.NewReader(strings.Repeat("x", n)))); err != want {
			t.Fatalf("unterminated %d: %v", n, err)
		}
	}
}

func TestRequestHeadLargeLatin1Header(t *testing.T) {
	value := strings.Repeat("x", 12000) + "\xe9"
	r := bufio.NewReader(strings.NewReader("POST / HTTP/1.1\r\nX-Header: " + value + "\r\nContent-Length: 3\r\n\r\nabc"))
	req, err := readRequestHead(r)
	if err != nil || req.Header.Get("X-Header") != strings.Repeat("x", 12000)+"é" {
		t.Fatalf("header mismatch: %v", err)
	}
	if body, err := io.ReadAll(r); err != nil || string(body) != "abc" {
		t.Fatalf("body: %q, %v", body, err)
	}
}

func TestUploadHandoff(t *testing.T) {
	for _, blocked := range []bool{false, true} {
		t.Run(fmt.Sprintf("pending=%t", blocked), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				conn, client := net.Pipe()
				defer conn.Close()
				defer client.Close()
				r := bufio.NewReader(conn)
				s := NewHTTPServer(func(w http.ResponseWriter, req *http.Request) error {
					if _, err := io.ReadFull(req.Body, make([]byte, 65)); err != nil {
						return err
					}
					if blocked {
						go func() {
							if _, err := req.Body.Read(make([]byte, 1)); err == nil {
								t.Error("expected read interruption")
							}
						}()
						synctest.Wait()
					}
					req.Body.Close()
					w.WriteHeader(413)
					return nil
				}, "localhost")
				s.connections[conn] = false
				done := make(chan bool, 1)
				go func() { done <- s.serveRequest(conn, r) }()
				io.WriteString(client, "POST / HTTP/1.1\r\nHost: x\r\nTransfer-Encoding: chunked\r\n\r\n41\r\n"+strings.Repeat("x", 65)+"\r\n")
				res, err := http.ReadResponse(bufio.NewReader(client), nil)
				if err != nil {
					t.Fatal(err)
				}
				if res.StatusCode != 413 {
					t.Fatalf("status %d", res.StatusCode)
				}
				io.Copy(io.Discard, res.Body)
				res.Body.Close()
				if !blocked {
					io.WriteString(client, "1\r\nx\r\n0\r\n\r\nGET /next HTTP/1.1\r\nHost: x\r\n\r\n")
				}
				if reuse := <-done; reuse == blocked {
					t.Fatalf("reuse=%v", reuse)
				}
				if !blocked {
					next, err := readRequestHead(r)
					if err != nil || next.RequestURI != "/next" {
						t.Fatalf("next=%v err=%v", next, err)
					}
				}
			})
		})
	}
}
