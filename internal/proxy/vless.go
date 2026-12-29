package proxy

import (
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"strings"
	"sync/atomic"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy/shared"
)

const (
	vlessVersion    = 0
	vlessCommandTCP = 1
)

var vlessAddressTypes = addressTypes{v4: 1, domain: 2, v6: 3}

func (d *dialer) dialVLESSTCP(ctx context.Context, config *shared.VLESSTCP, target Target) (*connection, error) {
	if err := target.validate("VLESS", maxDomainBytes); err != nil {
		return nil, err
	}
	socket, err := d.connect(ctx, config.Host, config.Port, true)
	if err != nil {
		return nil, err
	}
	return negotiate(socket, func() (httpx.DuplexStream, error) { return startVLESS(socket, config.UUID, target) })
}

func (d *dialer) dialVLESSWebSocket(ctx context.Context, config *shared.VLESSWebSocket, target Target) (*connection, error) {
	if err := target.validate("VLESS", maxDomainBytes); err != nil {
		return nil, err
	}
	socket, err := d.connect(ctx, config.Host, config.Port, true)
	if err != nil {
		return nil, err
	}
	return negotiate(socket, func() (httpx.DuplexStream, error) {
		request := &httpx.UpgradeRequest{Host: config.Host, Path: config.Path, Rand: d.rand}
		if config.WSHost != nil {
			request.Host = *config.WSHost
		}
		frames, err := httpx.UpgradeToFrames(ctx, socket, request)
		if err != nil {
			if ctx.Err() != nil {
				// Whether the upgrade notices the cancellation or the broken
				// connection first is a matter of chance.
				return nil, httpx.AbortReason(ctx)
			}
			return nil, err
		}
		return startVLESS(frames, config.UUID, target)
	})
}

// startVLESS sends the request for target over transport. The answer is checked
// when the first data is read.
func startVLESS(transport httpx.DuplexStream, uuid string, target Target) (httpx.DuplexStream, error) {
	id, err := parseUUID(uuid)
	if err != nil {
		return nil, err
	}
	if _, err := transport.Write(buildVLESSHeader(id, target)); err != nil {
		return nil, err
	}
	return &vlessStream{DuplexStream: transport}, nil
}

func buildVLESSHeader(id []byte, target Target) []byte {
	header := append([]byte{vlessVersion}, id...)
	header = append(header, 0 /* length of addons */, vlessCommandTCP)
	return appendAddress(appendPort(header, target.Port), target.Host, vlessAddressTypes)
}

// parseUUID ignores where the dashes are.
func parseUUID(uuid string) ([]byte, error) {
	id, err := hex.DecodeString(strings.ReplaceAll(uuid, "-", ""))
	if err != nil || len(id) != 16 {
		return nil, newDialError(StageProxyHandshake, "VLESS: malformed UUID", &invalidUUIDError{uuid})
	}
	return id, nil
}

// invalidUUIDError keeps a UUID for inspection but out of messages, since it is
// a credential.
type invalidUUIDError struct{ UUID string }

func (*invalidUUIDError) Error() string { return "[object Object]" }

// vlessStream removes the header in front of the data that is received.
type vlessStream struct {
	httpx.DuplexStream
	established bool
	unread      []byte // received along with the header
	err         error
	cancelled   atomic.Bool
}

func (s *vlessStream) Read(p []byte) (int, error) {
	if !s.established && s.err == nil {
		s.unread, s.err = readVLESSReply(s.DuplexStream)
		s.established = s.err == nil
	}
	if s.cancelled.Load() {
		return 0, io.EOF
	}
	if s.err != nil {
		return 0, s.err
	}
	if len(s.unread) > 0 {
		n := copy(p, s.unread)
		s.unread = s.unread[n:]
		return n, nil
	}
	return s.DuplexStream.Read(p)
}

func (s *vlessStream) CancelRead(reason error) {
	s.cancelled.Store(true)
	s.DuplexStream.CancelRead(reason)
}

// readVLESSReply returns the data that follows the header, as far as it has been
// received with it.
func readVLESSReply(src io.Reader) (early []byte, err error) {
	var received []byte
	buf := make([]byte, readBufferBytes)
	for {
		n, readErr := src.Read(buf)
		received = append(received, buf[:n]...)
		if len(received) >= 2 {
			if received[0] != vlessVersion {
				return nil, handshakeError(fmt.Sprintf("VLESS reply: bad version 0x%x", received[0]))
			}
			if header := 2 + int(received[1]); len(received) >= header {
				return received[header:], nil
			}
		}
		switch {
		case readErr == nil:
		case readErr != io.EOF:
			return nil, readErr
		case len(received) < 2:
			return nil, handshakeError("VLESS reply: EOF before prefix")
		default:
			return nil, handshakeError("VLESS reply: EOF in addons")
		}
	}
}
