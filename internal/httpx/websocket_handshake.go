package httpx

import (
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

const (
	webSocketGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
	// MaxRejectionBody limits the body kept in an [UpgradeRejectedError].
	MaxRejectionBody = 65536
)

// UpgradeRequest is a WebSocket opening handshake.
type UpgradeRequest struct {
	Host string
	// Path is the request target, including the query.
	Path string
	// Headers are sent in order after the fields of the handshake, which they
	// must not repeat.
	Headers []HeaderLine
	// Subprotocols are offered by preference.
	Subprotocols []string
	// Prefix is written together with the request.
	Prefix []byte
	// Rand supplies the key and the frame masks; nil means crypto/rand.
	Rand io.Reader
}

// upgraded is an open WebSocket right after the handshake.
type upgraded struct {
	lines []HeaderLine
	src   *buffered
	rand  io.Reader
}

// upgradeResponse is the head of any answer to an upgrade request.
type upgradeResponse struct {
	status int
	reason string
	lines  []string
}

// upgrade performs the handshake. Every failure after the initial check of ctx
// gives up the read half of stream. A cancellation while the response is
// awaited does the same, and shows as an unexpected end of the stream. rejected
// turns a response other than 101 into an error.
func upgrade(ctx context.Context, stream DuplexStream, request *UpgradeRequest, rejected func(*upgradeResponse, *buffered) error) (*upgraded, error) {
	if ctx.Err() != nil {
		return nil, AbortReason(ctx)
	}
	stop := context.AfterFunc(ctx, func() { stream.CancelRead(AbortReason(ctx)) })
	result, err := request.perform(ctx, stream, rejected)
	if !stop() {
		// The abort callback owns CancelRead. Preserve any handshake error.
		if err == nil {
			return nil, AbortReason(ctx)
		}
	} else if err != nil {
		stream.CancelRead(err)
	}
	return result, err
}

func (r *UpgradeRequest) perform(ctx context.Context, stream DuplexStream, rejected func(*upgradeResponse, *buffered) error) (*upgraded, error) {
	random := r.Rand
	if random == nil {
		random = rand.Reader
	}
	var nonce [16]byte
	if _, err := io.ReadFull(random, nonce[:]); err != nil {
		return nil, err
	}
	key := base64.StdEncoding.EncodeToString(nonce[:])
	head, err := r.head(key)
	if err != nil {
		return nil, err
	}
	if _, err := RunAbortable(ctx, func(error) {}, func() (int, error) { return stream.Write(head) }); err != nil {
		return nil, err
	}
	src := &buffered{r: stream}
	response, err := readUpgradeHead(src)
	if err != nil {
		return nil, err
	}
	if response.status != 101 {
		return nil, rejected(response, src)
	}
	lines, err := response.fields()
	if err != nil {
		return nil, err
	}
	if err := r.validate(lines, key); err != nil {
		return nil, err
	}
	return &upgraded{lines, src, random}, nil
}

func (r *UpgradeRequest) head(key string) ([]byte, error) {
	if err := checkTarget(r.Path, "caller-supplied WS upgrade path"); err != nil {
		return nil, err
	}
	if c, found := forbiddenFieldByte(r.Host); found {
		return nil, &ProtocolError{fmt.Sprintf("caller-supplied WS upgrade Host contains a forbidden control byte 0x%02x", c), CodeBadHeaders, "RFC 9110 §7.2", nil}
	}
	head := []byte("GET " + r.Path + " HTTP/1.1\r\n")
	head = appendField(head, "Host", r.Host)
	head = appendField(head, "Upgrade", "websocket")
	head = appendField(head, "Connection", "Upgrade")
	head = appendField(head, "Sec-WebSocket-Key", key)
	head = appendField(head, "Sec-WebSocket-Version", "13")
	if len(r.Subprotocols) > 0 {
		head = appendField(head, "Sec-WebSocket-Protocol", strings.Join(r.Subprotocols, ", "))
	}
	for _, line := range r.Headers {
		if err := checkReservedUpgradeField(line.Name); err != nil {
			return nil, err
		}
		if err := checkRequestField(line, "caller-supplied WS upgrade header"); err != nil {
			return nil, err
		}
		head = appendField(head, line.Name, line.Value)
	}
	head = append(head, crlf...)
	return slices.Concat(r.Prefix, []byte(jsonx.ToWellFormed(string(head)))), nil
}

// checkReservedUpgradeField rejects the fields that the handshake itself sets.
func checkReservedUpgradeField(name string) error {
	switch strings.ToLower(name) {
	case "host", "upgrade", "connection", "sec-websocket-version", "sec-websocket-key", "sec-websocket-protocol":
		return &ProtocolError{Message: "caller cannot override reserved WebSocket upgrade header " + jsonx.Quote(name), Code: CodeBadHeaders}
	}
	return nil
}

func readUpgradeHead(src *buffered) (*upgradeResponse, error) {
	lines, err := headSection{
		context:  "WS upgrade response head",
		maxBytes: 65536,
		eof:      "WS upgrade: unexpected EOF before response head; got %d bytes",
		overflow: "WS upgrade response head exceeded %d bytes without a terminator",
	}.read(src)
	if err != nil {
		return nil, err
	}
	status, reason, ok := ParseStatusLine(lines[0])
	if !ok {
		return nil, &ProtocolError{"WS upgrade: bad status line " + jsonx.Quote(lines[0]), CodeBadStatusLine, "RFC 9112 §4", nil}
	}
	return &upgradeResponse{status, reason, lines[1:]}, nil
}

func (r *upgradeResponse) fields() ([]HeaderLine, error) {
	lines := make([]HeaderLine, 0, len(r.lines))
	for _, line := range r.lines {
		name, value, ok := strings.Cut(line, ":")
		if !ok {
			return nil, &ProtocolError{"WS upgrade: header line missing colon: " + jsonx.Quote(line), CodeBadHeaders, "RFC 9112 §5", nil}
		}
		lines = append(lines, HeaderLine{name, trimOWS(value)})
	}
	return lines, nil
}

func (r *UpgradeRequest) validate(lines []HeaderLine, key string) error {
	merged := func(name string) string { return strings.Join(lineValues(lines, name), ", ") }
	invalid := func(message string) error { return &ProtocolError{message, CodeBadHeaders, "RFC 6455 §4.1", nil} }

	if value := merged("upgrade"); strings.ToLower(value) != "websocket" {
		return invalid("WS upgrade: missing or wrong Upgrade header: " + jsonx.Quote(value))
	}
	if !slices.Contains(listTokens(lineValues(lines, "connection")), "upgrade") {
		return invalid("WS upgrade: Connection header missing Upgrade token: " + jsonx.Quote(merged("connection")))
	}
	digest := sha1.Sum([]byte(key + webSocketGUID))
	expected := base64.StdEncoding.EncodeToString(digest[:])
	if value := merged("sec-websocket-accept"); value != expected {
		return invalid(fmt.Sprintf("WS upgrade: Sec-WebSocket-Accept mismatch (got %s, expected %s)", jsonx.Quote(value), jsonx.Quote(expected)))
	}
	if value := merged("sec-websocket-protocol"); len(lineValues(lines, "sec-websocket-protocol")) > 0 && !slices.Contains(r.Subprotocols, value) {
		return invalid(fmt.Sprintf("WS upgrade: server selected subprotocol %s not offered by client", jsonx.Quote(value)))
	}
	return nil
}

// rejection reads the bounded body of a response that is not 101.
func rejection(response *upgradeResponse, src *buffered) error {
	lines, err := response.fields()
	if err != nil {
		return err
	}
	return &UpgradeRejectedError{response.status, response.reason, lines, readRejectionBody(lines, src)}
}

func readRejectionBody(lines []HeaderLine, src *buffered) []byte {
	encodings, lengths := lineValues(lines, "transfer-encoding"), lineValues(lines, "content-length")
	chunked := false
	if len(encodings) > 0 {
		tokens := strings.Split(strings.Join(encodings, ", "), ",")
		chunked = strings.ToLower(jsonx.Trim(tokens[len(tokens)-1])) == "chunked"
	}
	switch {
	case chunked:
		return readRejectedContent(&chunkedReader{src: src}, MaxRejectionBody)
	case len(lengths) > 0:
		length, _ := parseContentLength(strings.Join(lengths, ", "))
		return readRejectedContent(src, min(length, MaxRejectionBody))
	}
	return src.buf[:min(len(src.buf), MaxRejectionBody)]
}

// readRejectedContent reads up to limit bytes. A rejection is worth reporting
// even if its body breaks off.
func readRejectedContent(body io.Reader, limit int64) []byte {
	data, _ := io.ReadAll(io.LimitReader(body, limit))
	return data
}
