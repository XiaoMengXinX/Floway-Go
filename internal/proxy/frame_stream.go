package proxy

import (
	"io"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

// frameStream is the plaintext of a Shadowsocks connection. There is no way to
// end only the write half; it ends the connection.
type frameStream struct {
	*relay
	socket     platform.DialedSocket
	send       *aeadSequence
	maxPayload int
}

var _ httpx.DuplexStream = (*frameStream)(nil)

// startStream reads the response header as it arrives.
func (r *frameReader) startStream(socket platform.DialedSocket, send *aeadSequence, maxPayload int, first, next func() ([]byte, error)) *frameStream {
	stream := &frameStream{relay: newRelay(), socket: socket, send: send, maxPayload: maxPayload}
	go func() {
		payload, err := first()
		if err != nil {
			stream.end(asHandshakeFailure(r.label, err))
			return
		}
		for stream.put(payload) {
			payload, err = next()
			if err != nil {
				stream.end(err)
				return
			}
		}
	}()
	return stream
}

func (s *frameStream) Read(p []byte) (int, error) {
	return s.relay.Read(p)
}

func (s *frameStream) Write(p []byte) (int, error) {
	written := 0
	for written < len(p) {
		payload := p[written:min(len(p), written+s.maxPayload)]
		frame := make([]byte, 0, 2+len(payload)+2*aeadTagBytes)
		if _, err := s.socket.Write(s.send.sealFrame(frame, payload)); err != nil {
			return written, err
		}
		written += len(payload)
	}
	return written, nil
}

func (s *frameStream) CancelRead(reason error) {
	s.end(io.EOF)
	s.socket.CancelRead(reason)
}

func (s *frameStream) CloseWrite()      { _ = s.socket.Close() }
func (s *frameStream) AbortWrite(error) { _ = s.socket.Close() }

// frameReader reads the frames that the server sends.
type frameReader struct {
	*exactReader
	aeadSequence
}

// readSealed returns the next n bytes of plaintext.
func (r *frameReader) readSealed(n int) ([]byte, error) {
	ciphertext, err := r.read(n + aeadTagBytes)
	if err != nil {
		return nil, err
	}
	return r.open(ciphertext)
}

func (r *frameReader) readLength() (int, error) {
	length, err := r.readSealed(2)
	if err != nil {
		return 0, err
	}
	return int(length[0])<<8 | int(length[1]), nil
}

// asHandshakeFailure wraps a failure that precedes the first payload, unless it
// describes itself.
func asHandshakeFailure(protocol string, err error) error {
	if _, ok := err.(*DialError); ok {
		return err
	}
	return newDialError(StageProxyHandshake, protocol+" handshake decrypt failed: "+err.Error(), err)
}
