package proxy

import (
	"context"

	"fmt"
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy/shared"
)

// RequestTarget is the server that a request is for.
type RequestTarget struct {
	Target
	TLS bool
	// SNI replaces Host as the server name if set.
	SNI *string
	// VerifyHost is the identity that the certificate must match. It defaults to
	// the server name.
	VerifyHost *string
	// ALPN lists the protocols to offer. For WebSockets, nil stands for
	// http/1.1.
	ALPN []string
}

// WebSocketRequest is a WebSocket opening handshake. The last Host among the
// headers replaces the one that is derived from the target.
type WebSocketRequest struct {
	Path         string
	Headers      []httpx.HeaderLine
	Subprotocols []string
}

// RunRequest sends request through a proxy. ctx covers the time until the head
// of the response has been received, and with TLS the body as well.
//
// The socket is closed if the request fails. Afterwards its fate depends on the
// proxy protocol: with HTTP CONNECT and SOCKS5, a target without TLS leaves it
// open until the proxy closes it or sends more data.
func RunRequest(ctx context.Context, config shared.Config, target RequestTarget, request *httpx.Request, options Options) (*httpx.Response, error) {
	conn, err := dial(ctx, config, target.Target, options)
	if err != nil {
		return nil, err
	}
	response, err := conn.sendRequest(ctx, target, request, options)
	if err != nil {
		go conn.socket.Close()
		return nil, err
	}
	return response, nil
}

// RunDirectRequest sends request over a socket of its own. ctx covers the
// response body as well. The socket is closed with the body.
func RunDirectRequest(ctx context.Context, target RequestTarget, request *httpx.Request, options Options) (*httpx.Response, error) {
	conn, err := dialDirect(ctx, target.Target, options)
	if err != nil {
		return nil, err
	}
	response, err := conn.sendRequest(ctx, target, request, options)
	if err != nil {
		go conn.socket.Close()
		return nil, err
	}
	return closeSocketWithResponse(ctx, response, conn.socket), nil
}

// ConnectWebSocket opens a WebSocket through a proxy. ctx covers the handshake.
func ConnectWebSocket(ctx context.Context, config shared.Config, target RequestTarget, request *WebSocketRequest, options Options) (httpx.WebSocketConn, error) {
	conn, err := dial(ctx, config, target.Target, options)
	if err != nil {
		return nil, err
	}
	webSocket, err := conn.openWebSocket(ctx, target, request, options)
	if err != nil {
		return nil, err
	}
	return webSocket, nil
}

// ConnectWebSocketDirect opens a WebSocket over a socket of its own, which is
// closed with it. ctx covers the handshake.
func ConnectWebSocketDirect(ctx context.Context, target RequestTarget, request *WebSocketRequest, options Options) (httpx.WebSocketConn, error) {
	conn, err := dialDirect(ctx, target.Target, options)
	if err != nil {
		return nil, err
	}
	webSocket, err := conn.openWebSocket(ctx, target, request, options)
	if err != nil {
		_ = conn.socket.Close()
		return nil, err
	}
	return closeSocketWithWebSocket(webSocket, conn.socket), nil
}

// defaultHostHeader returns the Host field for target.
func (t *RequestTarget) defaultHostHeader() string {
	defaultPort := 80
	if t.TLS {
		defaultPort = 443
	}
	host := formatHostForURI(t.Host)
	if t.Port != defaultPort {
		host = fmt.Sprintf("%s:%d", host, t.Port)
	}
	return host
}

// openUpstream adds TLS if target requires it. Otherwise the prefix remains for
// the caller to send.
func (c *connection) openUpstream(ctx context.Context, target RequestTarget, options Options) (stream httpx.DuplexStream, prefix []byte, err error) {
	if !target.TLS {
		return c.stream, c.prefix, nil
	}
	tlsOptions := httpx.TLSOptions{Host: target.Host, ALPN: target.ALPN, Prefix: c.prefix}
	if target.SNI != nil {
		tlsOptions.Host = *target.SNI
	}
	verifyHost := tlsOptions.Host
	if target.VerifyHost != nil {
		verifyHost = *target.VerifyHost
	}
	tlsOptions.VerifyHost = &verifyHost
	stream, err = options.SocketDial.StartTLS(ctx, c.stream, tlsOptions)
	if err == nil {
		return stream, nil, nil
	}
	// Only a direct proxy refusal keeps its original stage.
	if refusal, ok := err.(*DialError); ok {
		return nil, nil, refusal
	}
	return nil, nil, newDialError(StageInnerTLS, "inner tls handshake to upstream failed", err)
}

func isHost(line httpx.HeaderLine) bool { return strings.EqualFold(line.Name, "host") }

func (c *connection) sendRequest(ctx context.Context, target RequestTarget, request *httpx.Request, options Options) (*httpx.Response, error) {
	stream, prefix, err := c.openUpstream(ctx, target, options)
	if err != nil {
		c.stream.CancelRead(err)
		return nil, err
	}
	sent := *request
	if !slices.ContainsFunc(sent.Headers, isHost) {
		sent.Headers = append([]httpx.HeaderLine{{Name: "Host", Value: target.defaultHostHeader()}}, sent.Headers...)
	}
	response, err := httpx.FetchOnStream(ctx, stream, &sent, httpx.StreamOptions{Prefix: prefix, ContentDecoders: options.ContentDecoders})
	if err != nil {
		stream.CancelRead(err)
		return nil, err
	}
	return response, nil
}

func (c *connection) openWebSocket(ctx context.Context, target RequestTarget, request *WebSocketRequest, options Options) (*httpx.WebSocket, error) {
	if ctx.Err() != nil {
		reason := httpx.AbortReason(ctx)
		c.stream.CancelRead(reason)
		return nil, reason
	}
	// The TLS connection lives as long as its context, which therefore must not
	// be ctx.
	handshakeCtx, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	defer context.AfterFunc(ctx, func() { cancel(httpx.AbortReason(ctx)) })()

	if target.ALPN == nil {
		target.ALPN = []string{"http/1.1"}
	}
	stream, prefix, err := c.openUpstream(handshakeCtx, target, options)
	if err != nil {
		c.stream.CancelRead(err)
		return nil, err
	}
	upgrade := &httpx.UpgradeRequest{
		Host: target.defaultHostHeader(), Path: request.Path, Subprotocols: request.Subprotocols,
		Prefix: prefix, Rand: newDialer(options).rand,
	}
	for _, line := range request.Headers {
		if isHost(line) {
			upgrade.Host = line.Value
		} else {
			upgrade.Headers = append(upgrade.Headers, line)
		}
	}
	webSocket, err := httpx.ConnectWebSocket(handshakeCtx, stream, upgrade)
	if err != nil {
		stream.CancelRead(err)
		return nil, err
	}
	return webSocket, nil
}
