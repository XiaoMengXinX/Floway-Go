package proxy

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy/proxytest"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

// reader returns the next chunk of whatever a scenario has established.
type reader func() (any, error)

// established is the outcome of a dial.
type established struct {
	value  *jsonx.Object // of the dialResolved event
	read   reader
	stream httpx.DuplexStream // for dials
	body   io.Closer          // for requests
	socket httpx.WebSocketConn
}

type scenario struct {
	c        *testvec.Case
	recorder *recorder
	dial     *fakeDial
	cancel   context.CancelCauseFunc
	settle   func()
	result   *established
	closed   bool // the socket is closed as far as the vector is concerned
	// readCompleted is set when the reference, which reads ahead, has given up a
	// transport that nobody has read to the end yet.
	readCompleted bool
	split         *split
}

// split makes a scenario deliver one chunk in two.
type split struct{ step, offset int }

const (
	// maxSplitChunk bounds the chunks that are split. Longer ones have no more
	// structure, only more data.
	maxSplitChunk = 1024
	// longHead is the size of a chunk that makes the limit of a response head
	// matter, which is applied per chunk.
	longHead = 65000
)

// splits returns every way to split a chunk of the scenario.
func splits(c *testvec.Case) []*split {
	var all []*split
	steps, _ := c.Raw.Array("steps")
	for i, raw := range steps.All() {
		action, _ := raw.(*jsonx.Object).Object("do")
		if !action.Has("serverSend") {
			continue
		}
		chunk := c.Decode(action.Field("serverSend")).([]byte)
		if len(chunk) >= longHead {
			return nil
		}
		if len(chunk) <= maxSplitChunk {
			for offset := 1; offset < len(chunk); offset++ {
				all = append(all, &split{i, offset})
			}
		}
	}
	return all
}

// scenarioHandler replays a scenario with the given operation.
func scenarioHandler(run func(ctx context.Context, c *testvec.Case, options Options) (*established, error)) func(*testvec.Case) {
	return func(c *testvec.Case) {
		name, _ := c.Raw.String("name")
		if strings.HasPrefix(name, "REFERENCE HANG") {
			// The goroutine that hangs would never let a bubble end.
			replay(c, nil, func() { time.Sleep(10 * time.Millisecond) }, run)
			return
		}
		t := c.TB.(*testing.T)
		synctest.Test(t, func(*testing.T) { replay(c, nil, synctest.Wait, run) })
		if strings.HasPrefix(name, "REFERENCE RACE") {
			return // depends on what arrives together
		}
		for _, split := range splits(c) {
			if synctest.Test(t, func(*testing.T) { replay(c, split, synctest.Wait, run) }); t.Failed() {
				t.Fatalf("with the chunk of step %d split after %d bytes", split.step, split.offset)
			}
		}
	}
}

func replay(c *testvec.Case, split *split, settle func(), run func(ctx context.Context, c *testvec.Case, options Options) (*established, error)) {
	s := &scenario{c: c, recorder: &recorder{}, settle: settle, split: split}
	s.dial = &fakeDial{recorder: s.recorder, connectError: s.scriptedError("connectError"), startTLSError: s.scriptedError("startTlsError")}
	options := Options{SocketDial: s.dial, sources: s.sources()}
	if ms, ok := jsonx.ReadSafeInteger(c.Raw.Field("dialTimeoutMs")); ok {
		options.DialTimeoutMS = &ms
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	s.cancel = cancel
	if message, ok := c.Raw.String("preAborted"); ok {
		cancel(httpx.NewAbortError(message))
	}
	steps, _ := c.Raw.Array("steps")
	for i, raw := range steps.All() {
		step := raw.(*jsonx.Object)
		if i == 0 {
			go func() {
				result, err := run(ctx, c, options)
				if err != nil {
					s.recorder.add("dialRejected", err)
					return
				}
				s.result = result
				s.recorder.add("dialResolved", result.value)
			}()
		} else {
			s.act(i, step)
		}
		settle()
		want, _ := step.Array("observe")
		s.compare(fmt.Sprintf("step %d", i), want, s.recorder.take())
	}
	if s.readCompleted {
		c.Error("the transport was not given up")
	}
	if s.dial.socket != nil {
		_ = s.dial.socket.Close()
	}
	cancel(nil)
}

func (s *scenario) scriptedError(field string) error {
	raw, ok := s.c.Raw.Object(field)
	if !ok {
		return nil
	}
	name, _ := raw.String("name")
	message, _ := raw.String("message")
	code, _ := raw.String("code")
	return &httpx.SystemError{Name: name, Message: message, Code: code}
}

func (s *scenario) sources() *sources {
	random := &bytes.Buffer{}
	items, _ := s.c.Field("random").(*jsonx.Array)
	for _, item := range items.All() {
		random.Write(item.([]byte))
	}
	now, _ := jsonx.ReadSafeInteger(s.c.Raw.Field("nowMs"))
	return &sources{
		rand: random,
		now:  func() time.Time { return time.UnixMilli(now) },
		newKeyShare: func() (*ecdh.PrivateKey, error) {
			secrets := testvec.Field[*jsonx.Object](s.c, "secrets")
			return ecdh.X25519().NewPrivateKey(secrets.Field("clientKeySharePrivate").([]byte))
		},
	}
}

func (s *scenario) act(index int, step *jsonx.Object) {
	action, _ := step.Object("do")
	name := action.Keys()[0]
	raw := action.Field(name)
	value := s.c.Decode(raw)
	serve := func(chunk []byte, end error) {
		if !s.dial.socket.push(chunk, end) {
			s.recorder.add("serverSendDropped", nil)
		}
	}
	switch name {
	case "serverSend":
		chunk := value.([]byte)
		if s.split != nil && s.split.step == index {
			serve(chunk[:s.split.offset], nil)
			s.settle()
			s.dial.socket.push(chunk[s.split.offset:], nil) // the first part may have ended it
			return
		}
		serve(chunk, nil)
	case "serverEof":
		serve(nil, io.EOF)
	case "serverError":
		serve(nil, errors.New(value.(string)))
	case "appRead":
		n, _ := jsonx.ReadSafeInteger(value)
		if s.split != nil && s.result.socket == nil {
			s.readMerged(step)
			return
		}
		s.read(int(n))
	case "appWrite":
		if _, err := s.result.stream.Write(value.([]byte)); err != nil {
			s.recorder.add("appWriteError", err)
		}
	case "appCloseWrite":
		s.result.stream.CloseWrite()
	case "appAbortWrite":
		s.result.stream.AbortWrite(errors.New(value.(string)))
	case "appCancelRead":
		if s.result.stream != nil {
			s.result.stream.CancelRead(errors.New(value.(string)))
		} else {
			_ = s.result.body.Close()
		}
	case "abort":
		if message, ok := value.(string); ok {
			s.cancel(httpx.NewAbortError(message))
		} else {
			s.cancel(nil)
		}
	case "wsSendText":
		if err := s.result.socket.SendText(context.Background(), value.(string)); err != nil {
			s.recorder.add("appWriteError", err)
		}
	case "wsClose":
		code, reason := int64(httpx.CloseNormal), ""
		if arguments := value.(*jsonx.Array); arguments.Len() > 0 {
			code, _ = jsonx.ReadSafeInteger(arguments.At(0))
			reason = arguments.At(1).(string)
		}
		s.result.socket.Close(int(code), reason)
	case "wait":
		ms, _ := jsonx.ReadSafeInteger(value)
		time.Sleep(time.Duration(ms) * time.Millisecond)
	default:
		s.c.Fatalf("unknown action %s", name)
	}
}

// read reads up to n chunks and gives up on one that does not arrive.
func (s *scenario) read(n int) {
	for range n {
		type outcome struct {
			value any
			err   error
		}
		done := make(chan outcome, 1)
		go func() {
			value, err := s.result.read()
			done <- outcome{value, err}
		}()
		select {
		case got := <-done:
			switch {
			case got.err == nil:
				s.recorder.add("appReadData", got.value)
			case got.err == io.EOF:
				s.recorder.add("appReadDone", nil)
				return
			default:
				s.recorder.add("appReadError", got.err)
				return
			}
		case <-time.After(120 * time.Millisecond):
			s.recorder.add("appReadPending", nil)
			return
		}
	}
}

// readMerged reads the data that step expects in chunks of any size.
func (s *scenario) readMerged(step *jsonx.Object) {
	want, _ := step.Array("observe")
	events := want.Items()
	for i := 0; i < len(events); i++ {
		raw, isData := events[i].(*jsonx.Object).Get("appReadData")
		if !isData {
			if strings.HasPrefix(events[i].(*jsonx.Object).Keys()[0], "appRead") {
				s.read(1)
			}
			continue
		}
		missing := len(s.c.Decode(raw).([]byte))
		var data []byte
		for missing > 0 {
			value, err := s.result.read()
			if err != nil {
				s.recorder.add("appReadError", err)
				return
			}
			data = append(data, value.([]byte)...)
			missing -= len(value.([]byte))
		}
		s.recorder.add("appReadData", data)
	}
}

// chunkReader reports an error that comes with data on the next call.
func chunkReader(src io.Reader) reader {
	var failure error
	return func() (any, error) {
		if failure != nil {
			return nil, failure
		}
		buf := make([]byte, 1<<20)
		n, err := src.Read(buf)
		if n > 0 {
			failure = err
			return buf[:n], nil
		}
		return nil, err
	}
}

// eventClass groups events whose order among each other is significant.
func eventClass(name string) string {
	switch name {
	case "transportReadCancel", "transportWriteClose", "transportWriteAbort", "transportAborted", "socketClose":
		return "teardown"
	case "connect", "startTls", "clientWrite":
		return "wire"
	}
	return "outcome"
}

// compare checks the events of one step. The order of the events of a teardown
// is not significant, and closing the socket subsumes what happened to its
// halves.
func (s *scenario) compare(label string, want *jsonx.Array, got []event) {
	expected := map[string][]event{}
	for _, raw := range want.All() {
		object := raw.(*jsonx.Object)
		name := object.Keys()[0]
		expected[eventClass(name)] = append(expected[eventClass(name)], event{name, object.Field(name)})
	}
	actual := map[string][]event{}
	for _, e := range got {
		actual[eventClass(e.name)] = append(actual[eventClass(e.name)], e)
	}
	for _, class := range []string{"wire", "outcome"} {
		for i := range max(len(expected[class]), len(actual[class])) {
			if i >= len(expected[class]) {
				s.c.Errorf("%s: unexpected event %s: %v", label, actual[class][i].name, actual[class][i].value)
			} else if i >= len(actual[class]) || actual[class][i].name != expected[class][i].name {
				s.c.Errorf("%s: want event %s, got %v", label, expected[class][i].name, actual[class][min(i, len(actual[class])):])
			} else {
				s.compareValue(label+": "+expected[class][i].name, expected[class][i], actual[class][i].value)
			}
		}
	}
	s.compareTeardown(label, expected["teardown"], actual["teardown"])
}

func (s *scenario) compareTeardown(label string, want, got []event) {
	byName := func(events []event) map[string]any {
		values := map[string]any{}
		for _, e := range events {
			values[e.name] = e.value
		}
		return values
	}
	expected, actual := byName(want), byName(got)
	_, wantClose := expected["socketClose"]
	_, gotClose := actual["socketClose"]
	if wantClose != gotClose && !s.closed {
		s.c.Errorf("%s: socket closed: %v, want %v", label, gotClose, wantClose)
	}
	if s.closed = s.closed || wantClose; s.closed {
		s.readCompleted = false
		return
	}
	if _, ok := actual["transportReadCancel"]; ok && s.readCompleted {
		delete(actual, "transportReadCancel")
		s.readCompleted = false
	}
	for name, value := range expected {
		if got, ok := actual[name]; !ok && name == "transportReadCancel" && s.result != nil && s.result.body != nil {
			s.readCompleted = true
		} else if !ok {
			s.c.Errorf("%s: no event %s", label, name)
		} else {
			s.compareValue(label+": "+name, event{name, value}, got)
		}
	}
	for name, value := range actual {
		if _, ok := expected[name]; !ok {
			s.c.Errorf("%s: unexpected event %s: %v", label, name, value)
		}
	}
}

func (s *scenario) compareValue(label string, want event, got any) {
	switch got := got.(type) {
	case connectEvent:
		raw := want.value.(*jsonx.Object)
		useTLS, _ := raw.Field("tls").(bool)
		port, _ := jsonx.ReadSafeInteger(raw.Field("port"))
		if host, _ := raw.String("host"); host != got.host || int(port) != got.port || useTLS != got.tls {
			s.c.Errorf("%s: got %+v, want %v", label, got, raw)
		}
	case httpx.TLSOptions:
		s.compareTLSOptions(label, want.value.(*jsonx.Object), got)
	case error:
		s.c.Diff(label, jsonx.NewObject(jsonx.M("$error", want.value)), withFields(got))
	case nil: // events without a value, or with the reason undefined
	default:
		s.c.Diff(label, want.value, got)
	}
}

func (s *scenario) compareTLSOptions(label string, want *jsonx.Object, options httpx.TLSOptions) {
	got := jsonx.NewObject()
	for name := range want.All() {
		var value any = jsonx.Undefined
		switch name {
		case "host":
			value = options.Host
		case "verifyHost":
			if options.VerifyHost != nil {
				value = *options.VerifyHost
			}
		case "alpn":
			if options.ALPN != nil {
				value = testvec.Normalize(options.ALPN)
			}
		case "prefix":
			if options.Prefix != nil {
				value = options.Prefix
			}
		case "insecure":
			if options.Insecure || want.Field("insecure") == false {
				value = options.Insecure
			}
		default:
			s.c.Fatalf("%s: unknown TLS option %s", label, name)
		}
		if value != jsonx.Undefined {
			got.Set(name, value)
		}
	}
	s.c.Diff(label, want, got)
}

func headerPairs(lines []httpx.HeaderLine) *jsonx.Array {
	pairs := jsonx.NewArray()
	for _, line := range lines {
		pairs.Append(jsonx.NewArray(line.Name, line.Value))
	}
	return pairs
}

func withFields(err error) error {
	if rejected, ok := err.(*httpx.UpgradeRejectedError); ok {
		return testvec.WithErrorFields(err, jsonx.M("headers", headerPairs(rejected.Headers)))
	}
	return err
}

// thrown is an expected cause that is not an error.
type thrown struct{ value any }

func (want thrown) Match(got any) string {
	if invalid, ok := got.(*invalidUUIDError); ok {
		return testvec.Diff(want.value, jsonx.NewObject(jsonx.M("uuid", invalid.UUID)))
	}
	return fmt.Sprintf("got %v, want the value %v", got, want.value)
}

var markers = testvec.Markers{
	"$thrown": func(d *testvec.Decoder, marker *jsonx.Object) (any, error) {
		value, err := d.Decode(marker.Field("$thrown"))
		return thrown{value}, err
	},
	"$fill": func(_ *testvec.Decoder, marker *jsonx.Object) (any, error) {
		arguments, _ := marker.Array("$fill")
		value, _ := jsonx.ReadSafeInteger(arguments.At(0))
		count, _ := jsonx.ReadSafeInteger(arguments.At(1))
		return bytes.Repeat([]byte{byte(value)}, int(count)), nil
	},
}

func targetArg(c *testvec.Case, i int) RequestTarget {
	object := testvec.Arg[*jsonx.Object](c, i)
	var target RequestTarget
	target.Host, _ = object.String("host")
	port, _ := jsonx.ReadSafeInteger(object.Field("port"))
	target.Port = int(port)
	target.TLS, _ = object.Field("tls").(bool)
	if sni, ok := object.String("sni"); ok {
		target.SNI = &sni
	}
	if verifyHost, ok := object.String("verifyHost"); ok {
		target.VerifyHost = &verifyHost
	}
	if alpn, ok := object.Array("alpn"); ok {
		target.ALPN = []string{}
		for _, protocol := range alpn.All() {
			target.ALPN = append(target.ALPN, protocol.(string))
		}
	}
	return target
}

// dialScenario replays a file of a single protocol, which is called without a
// deadline.
func dialScenario[C shared.Config](dial func(d *dialer, ctx context.Context, config C, target Target) (*connection, error)) func(*testvec.Case) {
	return streamScenario(func(ctx context.Context, config shared.Config, target Target, options Options) (*connection, error) {
		return dial(newDialer(options), ctx, config.(C), target)
	})
}

func streamScenario(dial func(ctx context.Context, config shared.Config, target Target, options Options) (*connection, error)) func(*testvec.Case) {
	return scenarioHandler(func(ctx context.Context, c *testvec.Case, options Options) (*established, error) {
		conn, err := dial(ctx, proxytest.Config(testvec.Arg[*jsonx.Object](c, 0)), targetArg(c, 1).Target, options)
		if err != nil {
			return nil, err
		}
		value := jsonx.NewObject()
		if conn.prefix != nil {
			value.Set("prefix", conn.prefix)
		}
		return &established{value: value, read: chunkReader(conn.stream), stream: conn.stream}, nil
	})
}

func requestScenario(argument int, run func(ctx context.Context, c *testvec.Case, target RequestTarget, request *httpx.Request, options Options) (*httpx.Response, error)) func(*testvec.Case) {
	return scenarioHandler(func(ctx context.Context, c *testvec.Case, options Options) (*established, error) {
		object := testvec.Arg[*jsonx.Object](c, argument+1)
		request := &httpx.Request{Headers: headerLines(object.Field("headers"))}
		request.Method, _ = object.String("method")
		request.Path, _ = object.String("path")
		if body, ok := object.Field("body").([]byte); ok {
			request.Body = httpx.BytesBody(body)
		}
		response, err := run(ctx, c, targetArg(c, argument), request, options)
		if err != nil {
			return nil, err
		}
		result := &established{value: jsonx.NewObject(
			jsonx.M("status", jsonx.Int(int64(response.Status))), jsonx.M("statusText", response.StatusText),
			jsonx.M("headers", headerPairs(response.Headers.Lines())),
		)}
		if response.Body != nil {
			result.body, result.read = response.Body, chunkReader(response.Body)
		}
		return result, nil
	})
}

func webSocketScenario(argument int, run func(ctx context.Context, c *testvec.Case, target RequestTarget, request *WebSocketRequest, options Options) (httpx.WebSocketConn, error)) func(*testvec.Case) {
	return scenarioHandler(func(ctx context.Context, c *testvec.Case, options Options) (*established, error) {
		object := testvec.Arg[*jsonx.Object](c, argument+1)
		request := &WebSocketRequest{Headers: headerLines(object.Field("headers"))}
		request.Path, _ = object.String("path")
		subprotocols, _ := object.Array("subprotocols")
		for _, name := range subprotocols.All() {
			request.Subprotocols = append(request.Subprotocols, name.(string))
		}
		conn, err := run(ctx, c, targetArg(c, argument), request, options)
		if err != nil {
			return nil, err
		}
		return &established{
			value: jsonx.NewObject(jsonx.M("responseHeaders", headerPairs(conn.ResponseHeaders())), jsonx.M("isOpen", conn.IsOpen())),
			read: func() (any, error) {
				message, err := conn.Read(context.Background())
				if err != nil {
					return nil, err
				}
				return jsonx.NewObject(jsonx.M("kind", "text"), jsonx.M("text", message.Text)), nil
			},
			socket: conn,
		}, nil
	})
}

func headerLines(pairs any) []httpx.HeaderLine {
	array, _ := pairs.(*jsonx.Array)
	var lines []httpx.HeaderLine
	for _, item := range array.All() {
		pair := item.(*jsonx.Array)
		lines = append(lines, httpx.HeaderLine{Name: pair.At(0).(string), Value: pair.At(1).(string)})
	}
	return lines
}
