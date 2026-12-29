package proxy

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"math"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy/shared"
)

// Options holds what a request needs besides its target.
type Options struct {
	SocketDial platform.SocketDial
	// DialTimeoutMS limits the dial, but nothing after it. It is in
	// milliseconds; nil means [shared.DefaultDialDeadlineMS].
	DialTimeoutMS *int64
	// ContentDecoders extend the content codings that a response may have. They
	// do not matter for WebSockets.
	ContentDecoders httpx.ContentDecoders

	sources *sources // nil means systemSources
}

// sources are the inputs of the protocols that tests replace.
type sources struct {
	rand        io.Reader
	now         func() time.Time
	newKeyShare func() (*ecdh.PrivateKey, error)
}

var systemSources = &sources{
	rand:        rand.Reader,
	now:         time.Now,
	newKeyShare: func() (*ecdh.PrivateKey, error) { return ecdh.X25519().GenerateKey(rand.Reader) },
}

// dialer speaks the proxy protocols.
type dialer struct {
	*sources
	socketDial platform.SocketDial
}

func newDialer(options Options) *dialer {
	if options.sources == nil {
		options.sources = systemSources
	}
	return &dialer{options.sources, options.SocketDial}
}

// connection is a stream to the target of a dial.
type connection struct {
	stream httpx.DuplexStream
	// prefix has to be sent together with the first data.
	prefix []byte
	// socket carries stream.
	socket platform.DialedSocket
}

// connect opens a TCP connection, or TLS if useTLS is set.
func (d *dialer) connect(ctx context.Context, host string, port int, useTLS bool) (platform.DialedSocket, error) {
	socket, err := d.socketDial.Connect(ctx, host, port, useTLS)
	if err != nil {
		return nil, newDialError(StageTCPConnect, fmt.Sprintf("tcp connect to %s:%d failed", host, port), err)
	}
	return socket, nil
}

// negotiate runs the handshake of a protocol and closes the socket if it fails.
func negotiate(socket platform.DialedSocket, handshake func() (httpx.DuplexStream, error)) (*connection, error) {
	stream, err := handshake()
	if err != nil {
		go socket.Close()
		return nil, err
	}
	return &connection{stream: stream, socket: socket}, nil
}

// dial connects to target through the proxy. After it has returned, ctx has no
// influence on the connection any more.
func dial(ctx context.Context, config shared.Config, target Target, options Options) (*connection, error) {
	server := config.Address()
	timeout := func(ms int64) error {
		return newDialError(StageTCPConnect, fmt.Sprintf("%s: dial to %s:%d → %s:%d exceeded deadline of %dms",
			config.Kind(), server.Host, server.Port, target.Host, target.Port, ms), nil)
	}
	return withDialDeadline(ctx, options, timeout, func(ctx context.Context) (*connection, error) {
		return newDialer(options).dispatch(ctx, config, target)
	})
}

func (d *dialer) dispatch(ctx context.Context, config shared.Config, target Target) (*connection, error) {
	switch config := config.(type) {
	case *shared.HTTP:
		return d.dialHTTPConnect(ctx, config, target)
	case *shared.SOCKS5:
		return d.dialSOCKS5(ctx, config, target)
	case *shared.Shadowsocks:
		return d.dialShadowsocks(ctx, config, target)
	case *shared.Shadowsocks2022:
		return d.dialShadowsocks2022(ctx, config, target)
	case *shared.Trojan:
		return d.dialTrojan(ctx, config, target)
	case *shared.VLESSTCP:
		return d.dialVLESSTCP(ctx, config, target)
	case *shared.VLESSWebSocket:
		return d.dialVLESSWebSocket(ctx, config, target)
	case *shared.REALITY:
		return d.dialREALITY(ctx, config, target)
	}
	return nil, errors.New("unknown ProxyConfig kind: " + config.Kind())
}

// dialDirect connects to target without a proxy.
func dialDirect(ctx context.Context, target Target, options Options) (*connection, error) {
	timeout := func(ms int64) error {
		return newDialError(StageTCPConnect, fmt.Sprintf("direct-connect: dial to %s:%d exceeded deadline of %dms", target.Host, target.Port, ms), nil)
	}
	return withDialDeadline(ctx, options, timeout, func(ctx context.Context) (*connection, error) {
		socket, err := newDialer(options).connect(ctx, target.Host, target.Port, false)
		if err != nil {
			return nil, err
		}
		return &connection{stream: socket, socket: socket}, nil
	})
}

// withDialDeadline calls run with a context that ends with ctx or at the
// deadline. That context survives run, as a connection lives as long as the
// context it was opened with. The end of the context does not make a call return
// that is waiting for something else.
func withDialDeadline(ctx context.Context, options Options, timeoutError func(ms int64) error, run func(context.Context) (*connection, error)) (*connection, error) {
	if ctx.Err() != nil {
		return nil, httpx.AbortReason(ctx)
	}
	deadline := int64(shared.DefaultDialDeadlineMS)
	if options.DialTimeoutMS != nil {
		deadline = *options.DialTimeoutMS
	}
	dialCtx, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	stopWatching := context.AfterFunc(ctx, func() { cancel(httpx.AbortReason(ctx)) })
	defer stopWatching()
	timer := time.AfterFunc(timerDelay(deadline), func() { cancel(timeoutError(deadline)) })
	defer timer.Stop()

	conn, err := run(dialCtx)
	if err == nil {
		return conn, nil
	}
	if timeout, ok := context.Cause(dialCtx).(*DialError); ok {
		return nil, timeout
	}
	return nil, err
}

// timerDelay is the delay that setTimeout makes of ms.
func timerDelay(ms int64) time.Duration {
	if ms < 1 || ms > math.MaxInt32 {
		ms = 1
	}
	return time.Duration(ms) * time.Millisecond
}
