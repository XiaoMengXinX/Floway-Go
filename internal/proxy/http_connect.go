package proxy

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy/shared"
)

// maxConnectHeadBytes bounds an answer whose head does not end.
const maxConnectHeadBytes = 65536

// dialHTTPConnect sends a CONNECT request. The answer is checked while the
// caller sends its first data already, which may cross it on the wire.
func (d *dialer) dialHTTPConnect(ctx context.Context, config *shared.HTTP, target Target) (*connection, error) {
	if err := target.validate("CONNECT", 0); err != nil {
		return nil, err
	}
	socket, err := d.connect(ctx, config.Host, config.Port, config.TLS)
	if err != nil {
		return nil, err
	}
	return negotiate(socket, func() (httpx.DuplexStream, error) {
		if _, err := socket.Write(buildConnectRequest(config, target)); err != nil {
			return nil, err
		}
		stream := newSocketRelay(socket)
		go stream.forwardAfterConnect()
		return stream, nil
	})
}

func buildConnectRequest(config *shared.HTTP, target Target) []byte {
	authority := fmt.Sprintf("%s:%d", formatHostForURI(target.Host), target.Port)
	request := "CONNECT " + authority + " HTTP/1.1\r\nHost: " + authority + "\r\nProxy-Connection: keep-alive\r\n"
	if username, password, ok := credentials(config.Username, config.Password); ok {
		request += "Proxy-Authorization: Basic " + base64.StdEncoding.EncodeToString(shared.UTF8Bytes(username+":"+password)) + "\r\n"
	}
	return []byte(request + "\r\n")
}

// credentials reports whether there are any: a password alone does not count.
func credentials(username, password *string) (user, pass string, ok bool) {
	if username == nil {
		return "", "", false
	}
	if password != nil {
		pass = *password
	}
	return *username, pass, true
}

func (s *socketRelay) forwardAfterConnect() {
	early, err := readConnectResponse(s.socket)
	if err != nil {
		s.end(err)
		_ = s.socket.Close()
		return
	}
	if !s.put(early) {
		_ = s.socket.Close()
		return
	}
	s.forward()
}

// readConnectResponse returns what follows the head of a successful response.
func readConnectResponse(src io.Reader) (early []byte, err error) {
	var received []byte
	buf := make([]byte, readBufferBytes)
	for {
		n, err := src.Read(buf)
		searched := max(0, len(received)-3)
		received = append(received, buf[:n]...)
		if end := findDoubleCRLF(received, searched); end >= 0 {
			return received[end+4:], checkConnectHead(received[:end])
		}
		switch {
		case len(received) > maxConnectHeadBytes:
			return nil, handshakeError(fmt.Sprintf("CONNECT response exceeded %d bytes without a header terminator", maxConnectHeadBytes))
		case err == io.EOF:
			return nil, handshakeError(fmt.Sprintf("CONNECT: EOF before status (%d bytes read)", len(received)))
		case err != nil:
			return nil, err
		}
	}
}

// findDoubleCRLF returns the index of the first empty line's preceding line
// break at or after from, or -1.
func findDoubleCRLF(data []byte, from int) int {
	if from > len(data) {
		return -1
	}
	if i := bytes.Index(data[from:], []byte("\r\n\r\n")); i >= 0 {
		return from + i
	}
	return -1
}

func checkConnectHead(head []byte) error {
	text := shared.DecodeUTF8Lossy(bytes.TrimPrefix(head, []byte("\uFEFF")))
	statusLine, _, _ := strings.Cut(text, "\r\n")
	status, reason, ok := httpx.ParseStatusLine(statusLine)
	if !ok {
		return handshakeError("CONNECT bad status line: " + jsonx.Quote(statusLine))
	}
	if status < 200 || status > 299 {
		return handshakeError(strings.TrimRightFunc(fmt.Sprintf("CONNECT replied %03d %s", status, reason), jsonx.IsSpace))
	}
	return nil
}
