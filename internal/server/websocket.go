package server

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	gwruntime "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"golang.org/x/net/http/httpguts"
)

func shouldUpgradeNodeHTTPRequest(r *http.Request) bool {
	return r.Method == "GET" && strings.EqualFold(r.Header.Get("Upgrade"), "websocket") && httpguts.HeaderValuesContainsToken(r.Header.Values("Connection"), "upgrade")
}

func UpgradeNodeWebSocket(w http.ResponseWriter, r *http.Request, events gwruntime.WebSocketHandlers, headers []httpx.HeaderLine) error {
	for _, h := range headers {
		w.Header().Add(h.Name, h.Value)
	}
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		return errors.New("Failed to upgrade WebSocket")
	}
	for {
		if dst, ok := w.(*nodeResponse); ok && shouldUpgradeNodeHTTPRequest(r) {
			if r.Context().Err() != nil {
				return errors.New("WebSocket handshake aborted")
			}
			dst.upgrade = &events
			// The context headers are distinct from the response returned by the upgrader.
			dst.header = make(http.Header)
			return nil
		}
		wrapper, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			w.WriteHeader(500)
			return nil
		}
		w = wrapper.Unwrap()
	}
}

var wsKey = regexp.MustCompile(`^[+/0-9A-Za-z]{22}==$`)

func wsHandshakeHeaders(h http.Header) string {
	var lines strings.Builder
	for _, v := range headerLines(h) {
		switch v.Name {
		case "connection", "content-length", "keep-alive", "proxy-authenticate", "proxy-authorization", "te", "trailer", "transfer-encoding", "upgrade", "sec-websocket-accept", "sec-websocket-extensions", "sec-websocket-protocol":
			continue
		}
		fmt.Fprintf(&lines, "%s: %s\r\n", v.Name, v.Value)
	}
	return lines.String()
}

func rejectUpgrade(conn net.Conn, msg string, version bool) {
	extra := ""
	if version {
		extra = "Sec-WebSocket-Version: 13, 8\r\n"
	}
	fmt.Fprintf(conn, "HTTP/1.1 400 Bad Request\r\nConnection: close\r\nContent-Type: text/html\r\nContent-Length: %d\r\n%s\r\n%s", len(msg), extra, msg)
}

func (s *HTTPServer) serveUpgrade(w *nodeResponse, r *bufio.Reader, err error) {
	if w.upgrade == nil || err != nil {
		if err != nil {
			s.log("Error: " + err.Error())
			w.status = 500
			w.header = make(http.Header)
			w.hasBody = true
		}
		if w.status == 0 {
			w.status = 400
		}
		if w.hasBody && w.header.Get("Content-Type") == "" {
			w.header.Set("Content-Type", defaultResponseType)
		}
		fmt.Fprintf(w.conn, "HTTP/1.1 %d %s\r\nConnection: close\r\nContent-Length: 0\r\n%s\r\n", w.status, nodeStatus(w.status), wsHandshakeHeaders(w.header))
		return
	}
	h := w.req.Header
	key := h.Get("Sec-WebSocket-Key")
	if !wsKey.MatchString(key) {
		rejectUpgrade(w.conn, "Missing or invalid Sec-WebSocket-Key header", false)
		return
	}
	if version := h.Get("Sec-WebSocket-Version"); version != "13" && version != "8" {
		rejectUpgrade(w.conn, "Missing or invalid Sec-WebSocket-Version header", true)
		return
	}
	protocol := ""
	if protocols := h.Values("Sec-WebSocket-Protocol"); protocols != nil {
		seen := make(map[string]bool)
		for item := range strings.SplitSeq(protocols[0], ",") {
			p := strings.Trim(item, " \t")
			if !httpguts.ValidHeaderFieldName(p) || seen[p] {
				rejectUpgrade(w.conn, "Invalid Sec-WebSocket-Protocol header", false)
				return
			}
			if protocol == "" {
				protocol = p
			}
			seen[p] = true
		}
	}
	accept := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	response := "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + base64.StdEncoding.EncodeToString(accept[:]) + "\r\n"
	if protocol != "" {
		response += "Sec-WebSocket-Protocol: " + protocol + "\r\n"
	}
	if _, err = io.WriteString(w.conn, response+wsHandshakeHeaders(w.header)+"\r\n"); err != nil {
		return
	}
	socket := &webSocket{Raw: w.conn, URL: w.req.URL.String(), Protocol: protocol, BinaryType: "arraybuffer", events: *w.upgrade, log: s.log}
	socket.run(r)
}

type webSocket struct {
	Raw                       net.Conn
	URL, Protocol, BinaryType string
	events                    gwruntime.WebSocketHandlers
	log                       func(string)
	mu                        sync.Mutex
	state                     atomic.Int32
}

func (ws *webSocket) ReadyState() int { return int(ws.state.Load()) }
func (ws *webSocket) Send(m httpx.Message) error {
	if m.Binary {
		return ws.frame(2, m.Data)
	}
	return ws.frame(1, []byte(m.Text))
}

func (ws *webSocket) Close(code int, reason string) error {
	var body []byte
	if code != 0 {
		if !validCloseCode(code) {
			return errors.New("First argument must be a valid error code number")
		}
		if len(reason) > 123 {
			return errors.New("The message must not be greater than 123 bytes")
		}
		body = append(binary.BigEndian.AppendUint16(nil, uint16(code)), reason...)
	}
	return ws.frame(8, body)
}

func (ws *webSocket) frame(op byte, body []byte) error {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if ws.ReadyState() != 1 {
		return nil
	}
	if op == 8 {
		ws.state.Store(2)
		ws.Raw.SetReadDeadline(time.Now().Add(30 * time.Second))
	}
	head := []byte{0x80 | op}
	switch n := len(body); {
	case n < 126:
		head = append(head, byte(n))
	case n <= 65535:
		head = binary.BigEndian.AppendUint16(append(head, 126), uint16(n))
	default:
		head = binary.BigEndian.AppendUint64(append(head, 127), uint64(n))
	}
	if _, err := ws.Raw.Write(head); err != nil {
		return err
	}
	if len(body) == 0 {
		return nil
	}
	_, err := ws.Raw.Write(body)
	return err
}

func validCloseCode(code int) bool {
	return code >= 1000 && code <= 1014 && code != 1004 && code != 1005 && code != 1006 || code >= 3000 && code <= 4999
}

func (ws *webSocket) invoke(fn func()) {
	defer func() {
		if v := recover(); v != nil {
			ws.log(fmt.Sprintf("[websocket] Error: %v", v))
		}
	}()
	fn()
}

type frameError struct {
	*httpx.SystemError
	status int
}

func invalidFrame(code, msg string) *frameError {
	status := 1002
	if code == "INVALID_UTF8" {
		status = 1007
	}
	return &frameError{&httpx.SystemError{Name: "Error", Code: "WS_ERR_" + code, Message: "Invalid WebSocket frame: " + msg}, status}
}

func readFrame(r *bufio.Reader, fragmented bool, size int) (byte, bool, []byte, error) {
	var h [8]byte
	if _, err := io.ReadFull(r, h[:2]); err != nil {
		return 0, false, nil, err
	}
	op, fin, mask, n := h[0]&15, h[0]&128 != 0, h[1]&128 != 0, uint64(h[1]&127)
	switch {
	case h[0]&48 != 0:
		return 0, false, nil, invalidFrame("UNEXPECTED_RSV_2_3", "RSV2 and RSV3 must be clear")
	case h[0]&64 != 0:
		return 0, false, nil, invalidFrame("UNEXPECTED_RSV_1", "RSV1 must be clear")
	case op == 0 && !fragmented || (op == 1 || op == 2) && fragmented || op > 2 && op < 8 || op > 10:
		return 0, false, nil, invalidFrame("INVALID_OPCODE", fmt.Sprintf("invalid opcode %d", op))
	case op >= 8 && !fin:
		return 0, false, nil, invalidFrame("EXPECTED_FIN", "FIN must be set")
	case op >= 8 && n > 125 || op == 8 && n == 1:
		return 0, false, nil, invalidFrame("INVALID_CONTROL_PAYLOAD_LENGTH", fmt.Sprintf("invalid payload length %d", n))
	case !mask:
		return 0, false, nil, invalidFrame("EXPECTED_MASK", "MASK must be set")
	}
	switch n {
	case 126:
		if _, err := io.ReadFull(r, h[:2]); err != nil {
			return 0, false, nil, err
		}
		n = uint64(binary.BigEndian.Uint16(h[:2]))
	case 127:
		if _, err := io.ReadFull(r, h[:]); err != nil {
			return 0, false, nil, err
		}
		n = binary.BigEndian.Uint64(h[:])
	}
	if op < 8 && n > uint64(100<<20-size) {
		return 0, false, nil, &frameError{&httpx.SystemError{Name: "RangeError", Code: "WS_ERR_UNSUPPORTED_MESSAGE_LENGTH", Message: "Max payload size exceeded"}, 1009}
	}
	if _, err := io.ReadFull(r, h[:4]); err != nil {
		return 0, false, nil, err
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(r, payload); err != nil {
		return 0, false, nil, err
	}
	for i := range payload {
		payload[i] ^= h[i%4]
	}
	return op, fin, payload, nil
}

func (ws *webSocket) run(r *bufio.Reader) {
	ws.state.Store(1)
	if fn := ws.events.OnOpen; fn != nil {
		ws.invoke(func() { fn(ws) })
	}
	closeInfo, err := ws.receive(r)
	if err != nil {
		closeInfo = httpx.CloseInfo{Code: 1006}
		if frame, ok := err.(*frameError); ok {
			ws.Close(frame.status, "")
			if fn := ws.events.OnError; fn != nil {
				ws.invoke(func() { fn(frame.SystemError, ws) })
			}
		}
	}
	ws.state.Store(3)
	if fn := ws.events.OnClose; fn != nil {
		ws.invoke(func() { fn(closeInfo, ws) })
	}
}

func (ws *webSocket) receive(r *bufio.Reader) (info httpx.CloseInfo, err error) {
	var message []byte
	var kind byte
	var fragments int
	for {
		op, fin, data, e := readFrame(r, kind != 0, len(message))
		if e != nil {
			return info, e
		}
		switch op {
		case 8:
			info.Code = 1005
			if len(data) > 0 {
				info.Code = int(binary.BigEndian.Uint16(data))
				if !validCloseCode(info.Code) {
					return info, invalidFrame("INVALID_CLOSE_CODE", fmt.Sprintf("invalid status code %d", info.Code))
				}
				if !utf8.Valid(data[2:]) {
					return info, invalidFrame("INVALID_UTF8", "invalid UTF-8 sequence")
				}
				info.Reason = string(data[2:])
			}
			return info, ws.frame(8, data)
		case 9:
			if err = ws.frame(10, data); err != nil {
				return info, err
			}
			continue
		case 10:
			continue
		case 1, 2:
			kind = op
		}
		fragments++
		if fragments > 16384 {
			return info, &frameError{&httpx.SystemError{Name: "RangeError", Code: "WS_ERR_TOO_MANY_BUFFERED_PARTS", Message: "Too many message fragments"}, 1008}
		}
		if message == nil {
			message = data
		} else {
			message = append(message, data...)
		}
		if !fin {
			continue
		}
		m := httpx.Message{Binary: kind == 2}
		if m.Binary {
			m.Data = message
		} else {
			if !utf8.Valid(message) {
				return info, invalidFrame("INVALID_UTF8", "invalid UTF-8 sequence")
			}
			m.Text = string(message)
		}
		if fn := ws.events.OnMessage; fn != nil {
			ws.invoke(func() { fn(m, ws) })
		}
		kind, message, fragments = 0, nil, 0
	}
}
