package proxy

import (
	"context"
	"fmt"
	"io"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy/shared"
)

const (
	socksVersion        = 5
	socksAuthVersion    = 1
	socksNoAuth         = 0
	socksPasswordAuth   = 2
	socksNoneAcceptable = 0xff
	socksCommandConnect = 1
	socksMaxCredential  = 255
)

func (d *dialer) dialSOCKS5(ctx context.Context, config *shared.SOCKS5, target Target) (*connection, error) {
	if err := target.validate("SOCKS5", maxDomainBytes); err != nil {
		return nil, err
	}
	socket, err := d.connect(ctx, config.Host, config.Port, false)
	if err != nil {
		return nil, err
	}
	return negotiate(socket, func() (httpx.DuplexStream, error) { return negotiateSOCKS5(socket, config, target) })
}

func negotiateSOCKS5(socket platform.DialedSocket, config *shared.SOCKS5, target Target) (httpx.DuplexStream, error) {
	replies := &socksReader{src: socket}
	if err := selectSOCKS5Method(socket, replies, config); err != nil {
		return nil, err
	}
	request, err := buildSOCKS5ConnectRequest(target)
	if err != nil {
		return nil, err
	}
	if _, err := socket.Write(request); err != nil {
		return nil, err
	}
	if err := readSOCKS5ConnectReply(replies); err != nil {
		return nil, err
	}
	stream := newSocketRelay(socket)
	if len(replies.buf) > 0 {
		// What came along with the reply is handed over before the dial returns,
		// so this waits for a reader that cannot exist yet.
		stream.put(replies.buf)
	}
	go stream.forward()
	return stream, nil
}

func selectSOCKS5Method(w io.Writer, replies *socksReader, config *shared.SOCKS5) error {
	username, password, haveCredentials := credentials(config.Username, config.Password)
	offer := []byte{socksVersion, 1, socksNoAuth}
	if haveCredentials {
		offer = []byte{socksVersion, 2, socksNoAuth, socksPasswordAuth}
	}
	if _, err := w.Write(offer); err != nil {
		return err
	}
	reply, err := replies.read(2)
	if err != nil {
		return err
	}
	switch method := reply[1]; {
	case reply[0] != socksVersion:
		return handshakeError(fmt.Sprintf("SOCKS5 bad version in method-select: %d", reply[0]))
	case method == socksNoneAcceptable:
		return handshakeError("SOCKS5 no acceptable methods")
	case method == socksNoAuth:
		return nil
	case method != socksPasswordAuth:
		return handshakeError(fmt.Sprintf("SOCKS5 unexpected method: %d", method))
	case !haveCredentials:
		return handshakeError("SOCKS5 server demanded user/pass but no creds")
	}
	return authenticateSOCKS5(w, replies, shared.UTF8Bytes(username), shared.UTF8Bytes(password))
}

func authenticateSOCKS5(w io.Writer, replies *socksReader, username, password []byte) error {
	if len(username) > socksMaxCredential || len(password) > socksMaxCredential {
		return handshakeError("SOCKS5 cred too long")
	}
	message := append([]byte{socksAuthVersion, byte(len(username))}, username...)
	message = append(append(message, byte(len(password))), password...)
	if _, err := w.Write(message); err != nil {
		return err
	}
	reply, err := replies.read(2)
	switch {
	case err != nil:
		return err
	case reply[0] != socksAuthVersion:
		return handshakeError(fmt.Sprintf("SOCKS5 auth bad version: %d", reply[0]))
	case reply[1] != 0:
		return handshakeError(fmt.Sprintf("SOCKS5 auth failed status=%d", reply[1]))
	}
	return nil
}

func buildSOCKS5ConnectRequest(target Target) ([]byte, error) {
	return target.appendSOCKSAddress([]byte{socksVersion, socksCommandConnect, 0}, "SOCKS5")
}

// readSOCKS5ConnectReply reads the reply including the address the proxy is
// bound to, which is of no interest.
func readSOCKS5ConnectReply(replies *socksReader) error {
	reply, err := replies.read(4)
	switch {
	case err != nil:
		return err
	case reply[0] != socksVersion:
		return handshakeError(fmt.Sprintf("SOCKS5 reply bad version: %d", reply[0]))
	case reply[1] != 0:
		return handshakeError(fmt.Sprintf("SOCKS5 connect failed status=%d", reply[1]))
	case reply[2] != 0:
		return handshakeError(fmt.Sprintf("SOCKS5 reply RSV byte non-zero (got 0x%02x)", reply[2]))
	}
	var length int
	switch reply[3] {
	case socksAddressTypes.v4:
		length = 4
	case socksAddressTypes.v6:
		length = 16
	case socksAddressTypes.domain:
		prefix, err := replies.read(1)
		if err != nil {
			return err
		}
		length = int(prefix[0])
	default:
		return handshakeError(fmt.Sprintf("SOCKS5 reply unknown ATYP: %d", reply[3]))
	}
	_, err = replies.read(length + 2)
	return err
}

// socksReader reads replies and keeps what follows them.
type socksReader struct {
	src io.Reader
	buf []byte
}

func (r *socksReader) read(n int) ([]byte, error) {
	for len(r.buf) < n {
		chunk := make([]byte, readBufferBytes)
		got, err := r.src.Read(chunk)
		r.buf = append(r.buf, chunk[:got]...)
		if len(r.buf) >= n {
			break
		}
		if err == io.EOF {
			return nil, handshakeError(fmt.Sprintf("SOCKS5: unexpected EOF, want %d got %d", n, len(r.buf)))
		}
		if err != nil {
			return nil, err
		}
	}
	data := r.buf[:n]
	r.buf = r.buf[n:]
	return data, nil
}
