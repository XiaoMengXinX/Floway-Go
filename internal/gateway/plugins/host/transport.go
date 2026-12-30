package host

import (
	"context"
	"errors"
	"io"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

type pluginDuplex struct {
	ctx    context.Context
	stream *jsonx.Object
	rest   []byte
}

func (s *pluginDuplex) Read(dst []byte) (int, error) {
	if len(s.rest) == 0 {
		item, err := method(s.ctx, s.stream, "read")
		if err != nil {
			return 0, err
		}
		if item == nil {
			return 0, io.EOF
		}
		s.rest, _ = item.([]byte)
	}
	n := copy(dst, s.rest)
	s.rest = s.rest[n:]
	return n, nil
}
func (s *pluginDuplex) Write(src []byte) (int, error) {
	return s.write(s.ctx, src)
}
func (s *pluginDuplex) write(ctx context.Context, src []byte) (int, error) {
	_, err := method(ctx, s.stream, "write", src)
	if err != nil {
		return 0, err
	}
	return len(src), nil
}
func (s *pluginDuplex) CancelRead(reason error) {
	_, _ = method(context.WithoutCancel(s.ctx), s.stream, "cancel", reason)
}
func (s *pluginDuplex) AbortWrite(reason error) {
	_, _ = method(context.WithoutCancel(s.ctx), s.stream, "abort", reason)
}
func (s *pluginDuplex) CloseWrite() { _, _ = method(context.WithoutCancel(s.ctx), s.stream, "close") }

type pluginWebSocketStream struct {
	*pluginDuplex
	drain context.Context
	abort context.CancelCauseFunc
}

func (s *pluginWebSocketStream) Write(src []byte) (int, error) {
	ctx, cancel := context.WithCancelCause(s.ctx)
	defer cancel(nil)
	defer context.AfterFunc(s.drain, func() { cancel(context.Cause(s.drain)) })()
	n, err := s.write(ctx, src)
	if cause := context.Cause(s.drain); cause != nil {
		return 0, cause
	}
	return n, err
}

func (s *pluginWebSocketStream) CancelRead(reason error) {
	// The source's cancel promise may depend on the sink being aborted.
	_, _ = CallSync(context.WithoutCancel(s.ctx), s.stream.Field("cancel"), s.stream, reason)
}

func (s *pluginWebSocketStream) CloseWrite() {
	_, _ = method(s.drain, s.stream, "close")
}

func (s *pluginWebSocketStream) AbortWrite(reason error) {
	// writer.abort() signals the sink immediately but its promise waits for
	// the in-flight write. Release both Go waits independently of that promise.
	s.abort(reason)
	_, _ = CallSync(context.WithoutCancel(s.ctx), s.stream.Field("abort"), s.stream, reason)
}

func duplex(ctx context.Context, v any) httpx.DuplexStream {
	if handle, ok := v.(goHandle); ok {
		return handle.value.(httpx.DuplexStream)
	}
	return &pluginDuplex{ctx: ctx, stream: asObject(v)}
}
func nativeDuplex(s httpx.DuplexStream) *jsonx.Object {
	return object("stream", goHandle{s},
		"read", asyncCallback(func(context.Context, []any) (any, error) {
			b := make([]byte, 32*1024)
			n, err := s.Read(b)
			if n > 0 {
				return b[:n], nil
			}
			if err == io.EOF {
				return nil, nil
			}
			return b[:n], err
		}),
		"write", asyncCallback(func(_ context.Context, a []any) (any, error) {
			_, err := s.Write(a[0].([]byte))
			return jsonx.Undefined, err
		}),
		"cancel", asyncCallback(func(_ context.Context, a []any) (any, error) { s.CancelRead(reason(a)); return jsonx.Undefined, nil }),
		"abort", asyncCallback(func(_ context.Context, a []any) (any, error) { s.AbortWrite(reason(a)); return jsonx.Undefined, nil }),
		"close", asyncCallback(func(context.Context, []any) (any, error) { s.CloseWrite(); return jsonx.Undefined, nil }),
		"shutdown", asyncCallback(func(context.Context, []any) (any, error) {
			if c, ok := s.(io.Closer); ok {
				return jsonx.Undefined, c.Close()
			}
			s.CancelRead(nil)
			s.CloseWrite()
			return jsonx.Undefined, nil
		}))
}
func reason(a []any) error {
	if len(a) == 0 || a[0] == nil || a[0] == jsonx.Undefined {
		return nil
	}
	return asError(a[0])
}
func headerLines(o *jsonx.Object) []httpx.HeaderLine {
	var lines []httpx.HeaderLine
	for _, v := range array(o, "headers").All() {
		pair := asArray(v)
		lines = append(lines, httpx.HeaderLine{Name: str(pair.At(0)), Value: str(pair.At(1))})
	}
	return lines
}
func linesArray(entries []httpx.HeaderLine) *jsonx.Array {
	list := jsonx.NewArray()
	for _, v := range entries {
		list.Append(jsonx.NewArray(v.Name, v.Value))
	}
	return list
}
func socketTransport(ctx context.Context, a []any) (any, error) {
	op := str(a[0])
	o := asObject(a[2])
	if op == "dial" {
		connection, err := a[1].(goHandle).value.(platform.SocketDial).Connect(ctx, textField(o, "host"), integer(o.Field("port")), o.Field("tls") == true)
		if err != nil {
			return nil, err
		}
		return nativeDuplex(connection), nil
	}
	transport := duplex(ctx, a[1])
	prefix, _ := o.Field("prefix").([]byte)
	switch op {
	case "tls":
		conn, err := httpx.StartTLS(ctx, transport, httpx.TLSOptions{Host: textField(o, "host"), VerifyHost: optional(o, "verifyHost"), ALPN: stringsOf(array(o, "alpn")), Prefix: prefix})
		if err != nil {
			return nil, err
		}
		return nativeDuplex(conn), nil
	case "http":
		request := &httpx.Request{Method: textField(o, "method"), Path: textField(o, "path"), Headers: headerLines(o)}
		if body, ok := o.Field("body").([]byte); ok {
			request.Body = httpx.BytesBody(body)
		}
		result, err := httpx.FetchOnStream(ctx, transport, request, httpx.StreamOptions{Prefix: prefix})
		if err != nil {
			return nil, err
		}
		return fetchResponse(ctx, result), nil
	}
	request := &httpx.UpgradeRequest{Host: textField(o, "host"), Path: textField(o, "path"), Headers: headerLines(o), Prefix: prefix, Subprotocols: stringsOf(array(o, "subprotocols"))}
	if op == "upgrade" {
		stream, err := httpx.UpgradeToFrames(ctx, transport, request)
		if err != nil {
			return nil, err
		}
		return nativeDuplex(stream), nil
	}
	if stream, ok := transport.(*pluginDuplex); ok {
		drain, abort := context.WithCancelCause(context.WithoutCancel(ctx))
		transport = &pluginWebSocketStream{stream, drain, abort}
	}
	ws, err := httpx.ConnectWebSocket(ctx, transport, request)
	if err != nil {
		var rejected *httpx.UpgradeRejectedError
		if errors.As(err, &rejected) {
			return object("rejected", object("status", rejected.Status, "statusText", rejected.StatusText, "headers", linesArray(rejected.Headers), "body", rejected.Body)), nil
		}
		return nil, err
	}
	return socketClient(ws), nil
}
func socketClient(ws httpx.WebSocketConn) *jsonx.Object {
	info := func() any {
		v, ok := ws.CloseInfo()
		if !ok {
			return nil
		}
		return object("code", v.Code, "reason", v.Reason, "wasClean", v.WasClean)
	}
	return object("responseHeaders", linesArray(ws.ResponseHeaders()),
		"isOpen", callback(func(context.Context, []any) (any, error) { return ws.IsOpen(), nil }),
		"info", callback(func(context.Context, []any) (any, error) { return info(), nil }),
		"closed", asyncCallback(func(context.Context, []any) (any, error) { <-ws.Closed(); return info(), nil }),
		"read", asyncCallback(func(ctx context.Context, _ []any) (any, error) {
			message, err := ws.Read(ctx)
			if err == io.EOF {
				return nil, nil
			}
			if err != nil {
				return nil, err
			}
			if message.Binary {
				return object("kind", "binary", "bytes", message.Data), nil
			}
			return object("kind", "text", "text", message.Text), nil
		}),
		"sendText", asyncCallback(func(ctx context.Context, a []any) (any, error) { return jsonx.Undefined, ws.SendText(ctx, str(a[0])) }),
		"sendBinary", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			return jsonx.Undefined, ws.SendBinary(ctx, a[0].([]byte))
		}),
		"close", asyncCallback(func(_ context.Context, a []any) (any, error) {
			ws.Close(integer(a[0]), str(a[1]))
			return jsonx.Undefined, nil
		}),
		"cancel", asyncCallback(func(_ context.Context, a []any) (any, error) { ws.CancelRead(reason(a)); return jsonx.Undefined, nil }),
		"abort", asyncCallback(func(_ context.Context, a []any) (any, error) { ws.Abort(reason(a)); return jsonx.Undefined, nil }))
}
func dialer(context.Context, []any) (any, error) { return goHandle{platform.GetSocketDial()}, nil }
