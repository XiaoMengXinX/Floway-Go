package httpx

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
)

// http2Server is the server side of a connection without TLS.
type http2Server struct {
	conn   net.Conn
	framer *http2.Framer // only for reading
	out    *queueWriter

	mu  sync.Mutex
	log []string // frames received, other than SETTINGS acknowledgements
}

// newHTTP2Server adds a connection to client's pool that serve answers. serve is
// called for every frame, after the preface has been checked.
func newHTTP2Server(t *testing.T, client *Client, serve func(s *http2Server, frame http2.Frame)) *http2Server {
	t.Helper()
	local, remote := net.Pipe()
	s := &http2Server{conn: remote, framer: http2.NewFramer(nil, remote), out: newQueueWriter(remote)}
	s.framer.ReadMetaHeaders = hpack.NewDecoder(4096, nil)
	const origin = "https://127.0.0.1:18443"
	conn := newHTTP2Conn(client.pool, origin, local, local, client.timeouts.idle)
	conn.mu.Lock()
	conn.releaseLocked()
	conn.mu.Unlock()
	client.pool.endConnect(origin, nil, conn)
	go func() {
		defer remote.Close()
		preface := make([]byte, len(http2.ClientPreface))
		if _, err := io.ReadFull(remote, preface); err != nil {
			return
		}
		if string(preface) != http2.ClientPreface {
			t.Errorf("got preface %q", preface)
		}
		for {
			frame, err := s.framer.ReadFrame()
			if err != nil {
				s.record("closed")
				return
			}
			if settings, ok := frame.(*http2.SettingsFrame); !ok || !settings.IsAck() {
				s.record(describeFrame(frame))
			}
			serve(s, frame)
		}
	}()
	t.Cleanup(func() { remote.Close(); close(s.out.chunks); client.CloseIdleConnections() })
	return s
}

func (s *http2Server) record(event string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.log = append(s.log, event)
}

func (s *http2Server) write(frames func(f *http2.Framer)) { frames(http2.NewFramer(s.out, nil)) }

// queueWriter decouples writing from the peer's reading, like the buffers of a
// socket.
type queueWriter struct{ chunks chan []byte }

func newQueueWriter(conn net.Conn) *queueWriter {
	w := &queueWriter{make(chan []byte, 1000)}
	go func() {
		for chunk := range w.chunks {
			if _, err := conn.Write(chunk); err != nil {
				for len(w.chunks) > 0 {
					<-w.chunks
				}
				return
			}
		}
	}()
	return w
}

func (w *queueWriter) Write(p []byte) (int, error) {
	w.chunks <- append([]byte{}, p...)
	return len(p), nil
}

func (s *http2Server) events() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.log)
}

func describeFrame(frame http2.Frame) string {
	id := frame.Header().StreamID
	switch frame := frame.(type) {
	case *http2.MetaHeadersFrame:
		return fmt.Sprintf("%s %d end=%v", frame.PseudoValue("method"), id, frame.StreamEnded())
	case *http2.DataFrame:
		return fmt.Sprintf("DATA %d %d end=%v", id, len(frame.Data()), frame.StreamEnded())
	case *http2.WindowUpdateFrame:
		return fmt.Sprintf("WINDOW_UPDATE %d %d", id, frame.Increment)
	case *http2.RSTStreamFrame:
		return fmt.Sprintf("RST_STREAM %d %v", id, frame.ErrCode)
	case *http2.GoAwayFrame:
		return fmt.Sprintf("GOAWAY %v", frame.ErrCode)
	}
	return frame.Header().Type.String()
}

func (s *http2Server) headers(id uint32, end bool, fields ...string) {
	s.write(func(f *http2.Framer) {
		f.WriteHeaders(http2.HeadersFrameParam{StreamID: id, BlockFragment: hpackBlock(fields...), EndHeaders: true, EndStream: end})
	})
}

func hpackBlock(fields ...string) []byte {
	var lines []HeaderLine
	for i := 0; i < len(fields); i += 2 {
		lines = append(lines, HeaderLine{fields[i], fields[i+1]})
	}
	encoder := newHPACKEncoder()
	encoder.setMaxSize(0)
	encoder.resized = false
	return encoder.encode(lines)
}

// endOfRequest returns the stream whose request is complete with frame.
func endOfRequest(frame http2.Frame) (id uint32, ok bool) {
	switch frame := frame.(type) {
	case *http2.MetaHeadersFrame:
		return frame.StreamID, frame.StreamEnded()
	case *http2.DataFrame:
		return frame.StreamID, frame.StreamEnded()
	}
	return 0, false
}

func (s *http2Server) wantLog(t *testing.T, want ...string) {
	t.Helper()
	synctest.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	opening := []string{"SETTINGS", "WINDOW_UPDATE 0 458753"}
	if got := fmt.Sprintf("%q", s.log); got != fmt.Sprintf("%q", append(opening, want...)) {
		t.Errorf("got  %s\nwant %q", got, append(opening, want...))
	}
}

const http2URL = "https://127.0.0.1:18443"

func fetchText(client *Client, init FetchInit) (string, error) {
	response, err := client.Fetch(context.Background(), http2URL, init)
	if err != nil || response.Body == nil {
		return "", err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	return string(body), err
}

// TestHTTP2RequestsMatchNode replays requests that Node.js 26.15.1 sent on one
// connection, recorded in testdata/http2_requests.json. SETTINGS that the server
// sent in between change the compression of headers.
func TestHTTP2RequestsMatchNode(t *testing.T) {
	data, err := os.ReadFile("testdata/http2_requests.json")
	if err != nil {
		t.Fatal(err)
	}
	var recording []struct {
		Name   string
		Frames []string
	}
	if err := json.Unmarshal(data, &recording); err != nil {
		t.Fatal(err)
	}
	tableSize := func(sizes ...uint32) func(*http2.Framer) {
		return func(framer *http2.Framer) {
			for _, size := range sizes {
				framer.WriteSettings(http2.Setting{ID: http2.SettingHeaderTableSize, Val: size})
			}
		}
	}
	type step struct {
		path  string
		init  FetchInit
		after func(*http2.Framer)
	}
	small := []HeaderLine{{"x-b", "1, 3"}}
	steps := map[string]step{
		"GET": {}, "repeated GET": {}, "path": {path: "/a%20b?q=1"},
		"caller fields": {path: "/a?q=%22", init: FetchInit{Headers: []HeaderLine{
			{"X-B", "1"}, {"Authorization", "Bearer token"}, {"x-a", "2"}, {"X-B", "3"}, {"User-Agent", "ua/1"},
			{"Accept", "application/json"}, {"Cookie", "a=1"}, {"cookie", "b=2"}, {"Connection", "close"}, {"Host", "other"},
		}}},
		"long cookie":       {init: FetchInit{Headers: []HeaderLine{{"cookie", "0123456789012345678901234"}, {"etag", `"x"`}, {"x-latin", "é"}}}},
		"POST text":         {path: "/v1/messages", init: FetchInit{Method: "POST", Headers: []HeaderLine{{"content-type", "application/json"}}, Body: TextBody(`{"a":1}`)}},
		"POST nothing":      {init: FetchInit{Method: "POST"}},
		"POST empty bytes":  {init: FetchInit{Method: "POST", Body: BytesBody{}}},
		"DELETE empty text": {init: FetchInit{Method: "DELETE", Body: TextBody("")}},
		"PATCH nothing":     {init: FetchInit{Method: "PATCH"}},
		"wrong length":      {init: FetchInit{Method: "POST", Headers: []HeaderLine{{"content-length", "5"}}, Body: BytesBody("a")}},
		"large body":        {init: FetchInit{Method: "POST", Body: BytesBody(strings.Repeat("a", 20000))}},
		"large value":       {init: FetchInit{Headers: []HeaderLine{{"x-large", strings.Repeat("v", 3100)}, {"x-fits", strings.Repeat("w", 2900)}}}},
		"table evicted":     {init: FetchInit{Headers: small}, after: tableSize(0)},
		"no table":          {init: FetchInit{Headers: small}, after: tableSize(100, 8192)},
		"table resized":     {init: FetchInit{Headers: small}},
		"table refilled":    {init: FetchInit{Headers: small}},
	}

	client := newTestClient(t)
	local, remote := net.Pipe()
	defer remote.Close()
	conn := newHTTP2Conn(client.pool, http2URL, local, local, time.Hour)
	conn.active = 0
	client.pool.endConnect(http2URL, nil, conn)
	received := make(chan string, 100)
	after := make(chan func(*http2.Framer), 1)
	go func() {
		defer close(received)
		src := &buffered{r: remote}
		read := func(n int) []byte {
			for len(src.buf) < n {
				if src.more() != nil {
					return nil
				}
			}
			frame := append([]byte{}, src.buf[:n]...)
			src.discard(n)
			return frame
		}
		received <- hex.EncodeToString(read(len(http2.ClientPreface)))
		out := newQueueWriter(remote)
		defer close(out.chunks)
		framer := http2.NewFramer(out, nil)
		framer.WriteSettings()
		for {
			if len(src.buf) < 9 && src.more() != nil {
				return
			}
			length := int(src.buf[0])<<16 | int(src.buf[1])<<8 | int(src.buf[2])
			frame := read(9 + length)
			if frame == nil {
				return
			}
			if frame[3] == byte(http2.FrameSettings) && frame[4] == 1 {
				continue
			}
			text := hex.EncodeToString(frame)
			if len(frame) > 400 {
				text = fmt.Sprintf("%s… %d", text[:80], len(frame))
			}
			received <- text
			if frame[3] <= 1 && frame[4]&1 != 0 {
				if change := <-after; change != nil {
					change(framer)
				}
				id := uint32(frame[7])<<8 | uint32(frame[8])
				framer.WriteHeaders(http2.HeadersFrameParam{StreamID: id, BlockFragment: hpackBlock(":status", "200"), EndHeaders: true, EndStream: true})
			}
		}
	}()
	for _, record := range recording {
		step, ok := steps[record.Name]
		if !ok {
			t.Fatalf("no request for %q", record.Name)
		}
		after <- step.after
		response, err := client.Fetch(context.Background(), http2URL+step.path, step.init)
		if err != nil {
			t.Fatal(record.Name, err, errors.Unwrap(err))
		}
		response.Body.Close()
		for i, want := range record.Frames {
			if got := <-received; got != want {
				t.Errorf("%s, frame %d:\ngot  %s\nwant %s", record.Name, i, got, want)
			}
		}
	}
}

func TestHTTP2Failures(t *testing.T) {
	refuse := func(code http2.ErrCode) func(*http2Server, http2.Frame) {
		return func(s *http2Server, frame http2.Frame) {
			if id, ok := endOfRequest(frame); ok {
				s.write(func(f *http2.Framer) { f.WriteRSTStream(id, code) })
			}
		}
	}
	partial := func(code http2.ErrCode, fields ...string) func(*http2Server, http2.Frame) {
		return func(s *http2Server, frame http2.Frame) {
			if id, ok := endOfRequest(frame); ok {
				s.headers(id, false, append([]string{":status", "200"}, fields...)...)
				s.write(func(f *http2.Framer) { f.WriteData(id, false, []byte("ok")) })
				s.write(func(f *http2.Framer) { f.WriteRSTStream(id, code) })
			}
		}
	}
	post := FetchInit{Method: "POST", Body: TextBody("abc")}
	for _, test := range []struct {
		name           string
		init           FetchInit
		serve          func(*http2Server, http2.Frame)
		body           string
		message, cause string
		log            []string
	}{
		{"refused twice", FetchInit{}, refuse(http2.ErrCodeRefusedStream), "", "fetch failed",
			"Stream closed with error code NGHTTP2_REFUSED_STREAM", []string{"GET 1 end=true", "GET 3 end=true"}},
		{"refused with a body", post, refuse(http2.ErrCodeRefusedStream), "", "fetch failed",
			"Stream closed with error code NGHTTP2_REFUSED_STREAM", []string{"POST 1 end=false", "DATA 1 3 end=true"}},
		{"reset", FetchInit{}, refuse(http2.ErrCodeInternal), "", "fetch failed",
			"Stream closed with error code NGHTTP2_INTERNAL_ERROR", []string{"GET 1 end=true"}},
		{"reset without error", FetchInit{}, refuse(http2.ErrCodeNo), "", "fetch failed",
			"HTTP/2: stream half-closed (remote)", []string{"GET 1 end=true"}},
		{"cancelled", FetchInit{}, refuse(http2.ErrCodeCancel), "", "fetch failed",
			"HTTP/2: stream closed before the response was complete", []string{"GET 1 end=true"}},
		{"reset in the body", FetchInit{}, partial(http2.ErrCodeInternal), "ok", "terminated",
			"Stream closed with error code NGHTTP2_INTERNAL_ERROR", []string{"GET 1 end=true"}},
		{"cancelled in the body", FetchInit{}, partial(http2.ErrCodeCancel), "ok", "", "", []string{"GET 1 end=true"}},
		{"reset without error in the body", FetchInit{}, partial(http2.ErrCodeNo), "ok", "", "", []string{"GET 1 end=true"}},
		{"wrong length", FetchInit{}, func(s *http2Server, frame http2.Frame) {
			if id, ok := endOfRequest(frame); ok {
				s.headers(id, false, ":status", "200", "content-length", "9")
				s.write(func(f *http2.Framer) { f.WriteData(id, true, []byte("ok")) })
			}
		}, "ok", "terminated", "Response body length does not match content-length header", []string{"GET 1 end=true", "RST_STREAM 1 PROTOCOL_ERROR"}},
		{"GOAWAY with an error", FetchInit{}, func(s *http2Server, frame http2.Frame) {
			if _, ok := endOfRequest(frame); ok {
				s.write(func(f *http2.Framer) { f.WriteGoAway(1, http2.ErrCodeInternal, nil) })
			}
		}, "", "fetch failed", "Session closed with error code 2", []string{"GET 1 end=true", "closed"}},
		{"GOAWAY before a request with a body", post, func(s *http2Server, frame http2.Frame) {
			if _, ok := endOfRequest(frame); ok {
				s.write(func(f *http2.Framer) { f.WriteGoAway(0, http2.ErrCodeNo, nil) })
			}
		}, "", "fetch failed", `HTTP/2: "GOAWAY" frame received with code 0`,
			[]string{"POST 1 end=false", "DATA 1 3 end=true", "GOAWAY NO_ERROR", "closed"}},
		{"connection lost", FetchInit{}, func(s *http2Server, frame http2.Frame) {
			if _, ok := endOfRequest(frame); ok {
				s.conn.Close()
			}
		}, "", "fetch failed", "other side closed", []string{"GET 1 end=true", "closed"}},
		{"large response head", FetchInit{}, func(s *http2Server, frame http2.Frame) {
			if id, ok := endOfRequest(frame); ok {
				block := hpackBlock(":status", "200", "x", strings.Repeat("h", 70000))
				s.write(func(f *http2.Framer) {
					f.WriteHeaders(http2.HeadersFrameParam{StreamID: id, BlockFragment: block[:16000]})
				})
				for block = block[16000:]; len(block) > 16000; block = block[16000:] {
					s.write(func(f *http2.Framer) { f.WriteContinuation(id, false, block[:16000]) })
				}
				s.write(func(f *http2.Framer) { f.WriteContinuation(id, true, block) })
			}
		}, "", "fetch failed", "Protocol error", []string{"GET 1 end=true", "GOAWAY PROTOCOL_ERROR", "closed"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				client := newTestClient(t)
				server := newHTTP2Server(t, client, test.serve)
				body, err := fetchText(client, test.init)
				if body != test.body {
					t.Errorf("got body %q", body)
				}
				if test.message != "" {
					wantError(t, err, "TypeError", test.message, test.cause)
				} else if err != nil {
					t.Error(err)
				}
				server.wantLog(t, test.log...)
			})
		})
	}
}

func TestHTTP2GoAwayMovesOn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := newTestClient(t)
		var second *http2Server
		first := newHTTP2Server(t, client, func(s *http2Server, frame http2.Frame) {
			if _, ok := endOfRequest(frame); ok {
				second = newHTTP2Server(t, client, respond("moved"))
				s.write(func(f *http2.Framer) { f.WriteGoAway(0, http2.ErrCodeNo, nil) })
			}
		})
		if body, err := fetchText(client, FetchInit{}); body != "moved" || err != nil {
			t.Errorf("got %q, %v", body, err)
		}
		first.wantLog(t, "GET 1 end=true", "GOAWAY NO_ERROR", "closed")
		second.wantLog(t, "GET 1 end=true")
	})
}

func TestHTTP2GoAwayFinishesOpenStreams(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := newTestClient(t)
		server := newHTTP2Server(t, client, func(s *http2Server, frame http2.Frame) {
			if id, ok := endOfRequest(frame); ok {
				s.write(func(f *http2.Framer) { f.WriteGoAway(id, http2.ErrCodeNo, nil) })
				time.Sleep(time.Second)
				respond("late")(s, frame)
			}
		})
		if body, err := fetchText(client, FetchInit{}); body != "late" || err != nil {
			t.Errorf("got %q, %v", body, err)
		}
		server.wantLog(t, "GET 1 end=true", "GOAWAY NO_ERROR", "GOAWAY NO_ERROR", "closed")
	})
}

func respond(body string) func(*http2Server, http2.Frame) {
	return func(s *http2Server, frame http2.Frame) {
		if id, ok := endOfRequest(frame); ok {
			s.headers(id, false, ":status", "200")
			s.write(func(f *http2.Framer) { f.WriteData(id, true, []byte(body)) })
		}
	}
}

func TestHTTP2Response(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := newTestClient(t)
		server := newHTTP2Server(t, client, func(s *http2Server, frame http2.Frame) {
			if id, ok := endOfRequest(frame); ok {
				s.write(func(f *http2.Framer) { f.WritePing(false, [8]byte{1}) })
				s.headers(id, false, ":status", "103", "link", "x")
				s.headers(id, false, ":status", "200", "x-a", "1", "x-a", "\xe9", "set-cookie", "a=1", "set-cookie", "b=2")
				s.write(func(f *http2.Framer) { f.WriteData(id, false, []byte("ok")) })
				s.headers(id, true, "x-trailer", "1")
			}
		})
		response, err := client.Fetch(context.Background(), http2URL, FetchInit{})
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		if string(body) != "ok" || err != nil || response.Status != 200 || response.StatusText != "" {
			t.Errorf("got %d %q %q, %v", response.Status, response.StatusText, body, err)
		}
		if got := fmt.Sprint(response.Headers.Lines()); got != "[{set-cookie a=1} {set-cookie b=2} {x-a 1, é}]" {
			t.Errorf("got headers %s", got)
		}
		server.wantLog(t, "GET 1 end=true", "PING")
	})
}

// TestHTTP2FlowControl covers both directions: uploads respect the windows of the
// server, and downloads reopen the windows of the client as Node.js does.
func TestHTTP2FlowControl(t *testing.T) {
	t.Run("upload", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			client := newTestClient(t)
			server := newHTTP2Server(t, client, func(s *http2Server, frame http2.Frame) {
				if data, ok := frame.(*http2.DataFrame); ok && data.StreamID == 3 && !data.StreamEnded() {
					s.write(func(f *http2.Framer) { f.WriteWindowUpdate(0, uint32(len(data.Data()))) })
				}
				respond("done")(s, frame)
			})
			if _, err := fetchText(client, FetchInit{}); err != nil {
				t.Fatal(err)
			}
			server.write(func(f *http2.Framer) { f.WriteSettings(http2.Setting{ID: http2.SettingInitialWindowSize, Val: 1000}) })
			synctest.Wait()
			go func() {
				time.Sleep(time.Second)
				server.write(func(f *http2.Framer) { f.WriteWindowUpdate(3, 20000) })
				time.Sleep(time.Second)
				server.write(func(f *http2.Framer) { f.WriteSettings(http2.Setting{ID: http2.SettingInitialWindowSize, Val: 70000}) })
			}()
			body, err := fetchText(client, FetchInit{Method: "POST", Body: BytesBody(make([]byte, 40000))})
			if body != "done" || err != nil {
				t.Errorf("got %q, %v", body, err)
			}
			server.wantLog(t, "GET 1 end=true", "POST 3 end=false", "DATA 3 1000 end=false",
				"DATA 3 16384 end=false", "DATA 3 3616 end=false", "DATA 3 16384 end=false", "DATA 3 2616 end=true")
		})
	})
	t.Run("download", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			client := newTestClient(t)
			server := newHTTP2Server(t, client, func(s *http2Server, frame http2.Frame) {
				if id, ok := endOfRequest(frame); ok {
					go func() {
						s.headers(id, false, ":status", "200")
						for range 40 {
							s.write(func(f *http2.Framer) { f.WriteData(id, false, make([]byte, 10000)) })
							time.Sleep(time.Millisecond)
						}
						s.write(func(f *http2.Framer) { f.WriteData(id, true, nil) })
					}()
				}
			})
			body, err := fetchText(client, FetchInit{})
			if len(body) != 400000 || err != nil {
				t.Errorf("got %d bytes, %v", len(body), err)
			}
			server.wantLog(t, "GET 1 end=true", "WINDOW_UPDATE 1 140000", "WINDOW_UPDATE 0 270000", "WINDOW_UPDATE 1 140000")
		})
	})
}

func TestHTTP2Cancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := newTestClient(t)
		server := newHTTP2Server(t, client, func(s *http2Server, frame http2.Frame) {
			if id, ok := endOfRequest(frame); ok && id > 1 {
				s.headers(id, false, ":status", "200")
				s.write(func(f *http2.Framer) { f.WriteData(id, false, []byte("part")) })
			}
		})
		stop := errors.New("stop")
		ctx, cancel := context.WithCancelCause(context.Background())
		time.AfterFunc(time.Second, func() { cancel(stop) })
		if _, err := client.Fetch(ctx, http2URL, FetchInit{}); err != stop {
			t.Errorf("awaiting head: got %v", err)
		}
		ctx, cancel = context.WithCancelCause(context.Background())
		time.AfterFunc(time.Second, func() { cancel(stop) })
		response, err := client.Fetch(ctx, http2URL, FetchInit{})
		if err != nil {
			t.Fatal(err)
		}
		if body, err := io.ReadAll(response.Body); string(body) != "part" || err != stop {
			t.Errorf("reading: got %q, %v", body, err)
		}
		if response, err = client.Fetch(context.Background(), http2URL, FetchInit{}); err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		synctest.Wait()
		source := newFakeSource(5, [][]byte{[]byte("a")}, errors.New("gone"))
		_, err = client.Fetch(context.Background(), http2URL, FetchInit{Method: "POST", Body: source})
		wantError(t, err, "TypeError", "fetch failed", "gone")
		server.wantLog(t, "GET 1 end=true", "RST_STREAM 1 CANCEL", "GET 3 end=true", "RST_STREAM 3 CANCEL",
			"GET 5 end=true", "RST_STREAM 5 CANCEL", "POST 7 end=false", "DATA 7 1 end=false", "RST_STREAM 7 CANCEL")
	})
}

func TestHTTP2ConnectionLife(t *testing.T) {
	t.Run("idle", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			client := newTestClient(t)
			server := newHTTP2Server(t, client, respond("ok"))
			for range 2 {
				if _, err := fetchText(client, FetchInit{}); err != nil {
					t.Fatal(err)
				}
				time.Sleep(3 * time.Second)
			}
			server.wantLog(t, "GET 1 end=true", "GET 3 end=true")
			time.Sleep(2 * time.Second)
			server.wantLog(t, "GET 1 end=true", "GET 3 end=true", "closed")
			if len(client.pool.http2) != 0 {
				t.Error("the connection is still in the pool")
			}
		})
	})
	t.Run("ping", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			client := newTestClient(t)
			server := newHTTP2Server(t, client, func(s *http2Server, frame http2.Frame) {
				if id, ok := endOfRequest(frame); ok {
					time.AfterFunc(130*time.Second, func() { s.headers(id, true, ":status", "200") })
				}
			})
			if _, err := fetchText(client, FetchInit{}); err != nil {
				t.Fatal(err)
			}
			server.wantLog(t, "GET 1 end=true", "PING", "PING")
		})
	})
	t.Run("HEAD", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			client := newTestClient(t)
			server := newHTTP2Server(t, client, func(s *http2Server, frame http2.Frame) {
				if id, ok := endOfRequest(frame); ok {
					s.headers(id, true, ":status", "200", "content-length", "5")
				}
			})
			if _, err := fetchText(client, FetchInit{Method: "HEAD"}); err != nil {
				t.Fatal(err)
			}
			server.wantLog(t, "HEAD 1 end=true", "GOAWAY INTERNAL_ERROR", "closed")
		})
	})
}

func TestHTTP2LimitsStreams(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := newTestClient(t)
		var servers []*http2Server
		release := make(chan struct{})
		for range 2 {
			servers = append(servers, newHTTP2Server(t, client, func(s *http2Server, frame http2.Frame) {
				if id, ok := endOfRequest(frame); ok {
					go func() {
						<-release
						time.Sleep(time.Duration(id) * time.Millisecond)
						s.headers(id, true, ":status", "200")
					}()
				}
			}))
		}
		var group sync.WaitGroup
		for range http2MaxStreams + 30 {
			group.Go(func() {
				if _, err := fetchText(client, FetchInit{}); err != nil {
					t.Error(err)
				}
			})
		}
		synctest.Wait()
		if a, b := servers[0].events()-2, servers[1].events()-2; a != http2MaxStreams || b != 30 {
			t.Errorf("the connections have %d and %d streams", a, b)
		}
		close(release)
		group.Wait()
	})
}

func TestHPACKEncoderRoundTrip(t *testing.T) {
	encoder := newHPACKEncoder()
	decoder := hpack.NewDecoder(4096, nil)
	for round := range 200 {
		if round%50 == 49 {
			size := uint32(round * 17 % 4096)
			encoder.setMaxSize(size)
		}
		var fields []HeaderLine
		for i := range 10 {
			fields = append(fields, HeaderLine{fmt.Sprintf("x-%d", (round+i)%23), strings.Repeat("v\xe9", (round*i)%400)})
		}
		fields = append(fields, HeaderLine{"authorization", "secret"}, HeaderLine{"user-agent", fmt.Sprint(round % 7)})
		decoded, err := decoder.DecodeFull(encoder.encode(fields))
		if err != nil {
			t.Fatal(err)
		}
		for i, field := range decoded {
			if (HeaderLine{field.Name, field.Value}) != fields[i] || field.Sensitive != (field.Name == "authorization") {
				t.Fatalf("round %d: got %v, want %v", round, field, fields[i])
			}
		}
	}
}
