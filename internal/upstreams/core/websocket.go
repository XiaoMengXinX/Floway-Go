package core

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

// UpstreamWebSocketService holds at most one connection to an upstream on behalf
// of a client that is itself connected by a WebSocket. It is used for one
// response at a time.
//
// The connection has a generation, which increases with each new connection, and
// a state that belongs to the user of this interface. Methods with a connection
// key do nothing, or return nothing, if the connection has another key.
type UpstreamWebSocketService interface {
	// Acquire returns the present connection if it is open and has the key of
	// the request. Otherwise it replaces it by a new one.
	Acquire(ctx context.Context, request WebSocketRequest) (WebSocketHandle, error)
	// PeekState returns the state of an open connection, nil if none was set.
	PeekState(connectionKey string) any
	// ActiveGeneration returns the generation of an open connection.
	ActiveGeneration(connectionKey string) (generation int64, ok bool)
	// SetState does nothing if generation is not the present one.
	SetState(generation int64, state any)
	ClearState(connectionKey string)
	// DiscardActive is WebSocketHandle.Discard for the present connection.
	DiscardActive(connectionKey string, reason error)
	// IsHTTPFallbackCoolingDown reports whether a time set by
	// MarkHTTPFallbackCooldown has not passed yet.
	IsHTTPFallbackCoolingDown(connectionKey string) bool
	MarkHTTPFallbackCooldown(connectionKey string, duration time.Duration)
}

// WebSocketRequest says where to connect to.
type WebSocketRequest struct {
	Upstream      *shared.UpstreamSnapshot
	Op            ProtocolOp
	ConnectionKey string
	URL           string
	Headers       pipeline.Headers
}

// WebSocketHandle is a connection that is ready for use.
type WebSocketHandle struct {
	Connection httpx.WebSocketConn
	Reused     bool
	// Discard ends the connection if it is still the present one: regularly if
	// reason is a CloseReason or nil, and abruptly for any other error.
	Discard func(reason error)
}

// CloseReason is the text with which a WebSocket is closed.
type CloseReason string

func (r CloseReason) Error() string { return string(r) }

// WebSocketStaleConnectionError reports that a reused connection turned out to be
// broken before the response had begun.
type WebSocketStaleConnectionError struct {
	Message string
	Cause   error // may be nil
}

func (e *WebSocketStaleConnectionError) Error() string     { return e.Message }
func (e *WebSocketStaleConnectionError) Unwrap() error     { return e.Cause }
func (e *WebSocketStaleConnectionError) ErrorName() string { return "WebSocketStaleConnectionError" }

// WebSocketMessageTooLargeError reports a request that exceeds a limit of the
// upstream.
type WebSocketMessageTooLargeError struct {
	BodyByteLength  int64
	MaxMessageBytes int64
}

func (e *WebSocketMessageTooLargeError) Error() string {
	return "WebSocket request payload (" + strconv.FormatInt(e.BodyByteLength, 10) +
		" bytes) exceeds server limit (" + strconv.FormatInt(e.MaxMessageBytes, 10) + " bytes)."
}

func (e *WebSocketMessageTooLargeError) ErrorName() string { return "WebSocketMessageTooLargeError" }

// ToWebSocketURL returns the WebSocket URL that corresponds to an HTTP URL.
func ToWebSocketURL(rawURL string) (string, error) {
	url, err := weburl.Parse(rawURL)
	if err != nil {
		return "", jsonx.TypeErrorf("Invalid URL")
	}
	switch protocol := url.Protocol(); protocol {
	case "https:", "http:":
		return "ws" + strings.TrimPrefix(url.String(), "http"), nil
	case "wss:", "ws:":
		return url.String(), nil
	default:
		return "", errors.New(`Cannot convert URL with protocol "` + protocol + `" to WebSocket URL`)
	}
}
