package httpx

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"math/bits"
	"unicode/utf8"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

const (
	opContinuation = 0x0
	opText         = 0x1
	opBinary       = 0x2
	opClose        = 0x8
	opPing         = 0x9
	opPong         = 0xA
)

// WebSocket close codes.
const (
	CloseNormal          = 1000
	closeProtocolError   = 1002
	closeNoStatus        = 1005
	CloseAbnormal        = 1006
	closeInvalidPayload  = 1007
	closeMessageTooLarge = 1009
	CloseInternalError   = 1011
)

const (
	maxShortLength      = 125
	max16BitLength      = 65535
	maxWebSocketMessage = 64 << 20
	maxControlPayload   = 125
)

func frameError(message, section string) error {
	return &ProtocolError{message, CodeBadHeaders, "RFC 6455 " + section, nil}
}

type frameHeader struct {
	opcode byte
	fin    bool
	masked bool
	size   int // bytes of the header itself
	length int64
}

// parseFrameHeader returns ok=false if more bytes are needed.
func parseFrameHeader(buf []byte) (header frameHeader, ok bool, err error) {
	if len(buf) < 2 {
		return header, false, nil
	}
	if reserved := buf[0] & 0x70; reserved != 0 {
		return header, false, frameError(fmt.Sprintf("WS frame: non-zero reserved bits 0x%x", reserved), "§5.2")
	}
	header = frameHeader{opcode: buf[0] & 0x0F, fin: buf[0]&0x80 != 0, masked: buf[1]&0x80 != 0, size: 2, length: int64(buf[1] & 0x7F)}
	switch header.length {
	case 126:
		header.size = 4
		if len(buf) < header.size {
			return header, false, nil
		}
		header.length = int64(binary.BigEndian.Uint16(buf[2:]))
	case 127:
		header.size = 10
		if len(buf) < header.size {
			return header, false, nil
		}
		length := binary.BigEndian.Uint64(buf[2:])
		if bits.LeadingZeros64(length) == 0 {
			return header, false, frameError("WS frame: 64-bit length with MSB set", "§5.2")
		}
		if length > maxSafeInteger {
			return header, false, frameError(fmt.Sprintf("WS frame: 64-bit length %s is not a safe integer", jsonx.FormatFloat(float64(length))), "§5.2")
		}
		header.length = int64(length)
	}
	if header.opcode >= opClose {
		if header.length > maxControlPayload {
			return header, false, frameError(fmt.Sprintf("WS frame: control frame opcode 0x%x with payload length %d", header.opcode, header.length), "§5.5")
		}
		if !header.fin {
			return header, false, frameError(fmt.Sprintf("WS frame: control frame opcode 0x%x with FIN=0", header.opcode), "§5.5")
		}
	}
	return header, true, nil
}

// frameWriter writes whole client frames, one at a time.
type frameWriter struct {
	turn chan struct{}
	w    io.Writer
	rand io.Reader
}

func newFrameWriter(w io.Writer, random io.Reader) frameWriter {
	return frameWriter{turn: make(chan struct{}, 1), w: w, rand: random}
}

func (w *frameWriter) lock()   { w.turn <- struct{}{} }
func (w *frameWriter) unlock() { <-w.turn }

func (w *frameWriter) write(opcode byte, payload []byte, fin bool) error {
	w.lock()
	defer w.unlock()
	return w.writeLocked(opcode, payload, fin)
}

func (w *frameWriter) writeLocked(opcode byte, payload []byte, fin bool) error {
	frame := make([]byte, 0, 14+len(payload))
	if fin {
		opcode |= 0x80
	}
	frame = append(frame, opcode)
	switch length := len(payload); {
	case length <= maxShortLength:
		frame = append(frame, 0x80|byte(length))
	case length <= max16BitLength:
		frame = binary.BigEndian.AppendUint16(append(frame, 0x80|126), uint16(length))
	default:
		frame = binary.BigEndian.AppendUint64(append(frame, 0x80|127), uint64(length))
	}
	mask := frame[len(frame) : len(frame)+4]
	if _, err := io.ReadFull(w.rand, mask); err != nil {
		return err
	}
	frame = append(frame[:len(frame)+4], payload...)
	masked := frame[len(frame)-len(payload):]
	for i := range masked {
		masked[i] ^= mask[i&3]
	}
	_, err := w.w.Write(frame)
	return err
}

func encodeClosePayload(code int, reason string) []byte {
	payload := binary.BigEndian.AppendUint16(nil, uint16(code))
	return append(payload, truncateUTF8(reason, maxControlPayload-2)...)
}

// truncateUTF8 returns the longest prefix of text, encoded as UTF-8, that has at
// most maxBytes bytes and does not split a character.
func truncateUTF8(text string, maxBytes int) string {
	return cutUTF8(jsonx.ToWellFormed(text), maxBytes)
}

// cutUTF8 is truncateUTF8 for text that is valid UTF-8.
func cutUTF8(text string, maxBytes int) string {
	if len(text) <= maxBytes {
		return text
	}
	for maxBytes > 0 && !utf8.RuneStart(text[maxBytes]) {
		maxBytes--
	}
	return text[:maxBytes]
}

func isWireCloseCode(code int) bool {
	return code >= 1000 && code <= 1003 || code >= 1007 && code <= 1014 || code >= 3000 && code <= 4999
}

// parseClosePayload returns what a close frame says. If the payload is invalid,
// code is the one to answer with.
func parseClosePayload(payload []byte) (code int, reason string, err error) {
	if len(payload) == 0 {
		return closeNoStatus, "", nil
	}
	if len(payload) == 1 {
		return closeProtocolError, "", frameError("WS close frame payload MUST be 0 or ≥ 2 bytes (RFC 6455 §5.5.1)", "§5.5.1")
	}
	code = int(binary.BigEndian.Uint16(payload))
	if !isWireCloseCode(code) {
		return closeProtocolError, "", frameError(fmt.Sprintf("WS close frame has invalid status code %d", code), "§7.4.1")
	}
	reason, decodeErr := jsonx.DecodeUTF8(bytes.TrimPrefix(payload[2:], []byte("\uFEFF")))
	if decodeErr != nil {
		return closeInvalidPayload, "", &ProtocolError{
			Message: "WS close frame reason contains invalid UTF-8",
			Code:    CodeBadHeaders,
			RFC:     "RFC 6455 §5.5.1",
			Cause:   decodeErr,
		}
	}
	return code, reason, nil
}

// textHandler receives a piece of a text message, which may be empty at the end
// of the message. The piece is only valid during the call.
type textHandler func(piece []byte, last bool) error

// frameHandler receives what a framePump reads.
type frameHandler interface {
	// ready blocks until the next frame may be processed. An error ends the pump.
	ready() error
	// message takes ownership of a complete message. An empty one may be nil.
	message(data []byte)
	ping(payload []byte)
	closeFrame(payload []byte)
}

// pumpFrames reads frames until a close frame, which it returns nil for, or
// until an error. io.EOF means that the stream ended between two frames. Text
// messages go to text as they arrive or, if that is nil, to handler.message.
func pumpFrames(src *buffered, handler frameHandler, text textHandler) error {
	p := framePump{src: src, handler: handler, text: text}
	for {
		if err := handler.ready(); err != nil {
			return err
		}
		header, err := p.nextHeader()
		if err != nil {
			return err
		}
		if text != nil && (header.opcode == opText || header.opcode == opContinuation && p.message == opText) {
			err = p.textFrame(header)
		} else {
			err = p.bufferedFrame(header)
		}
		if err != nil || header.opcode == opClose {
			return err
		}
	}
}

type framePump struct {
	src     *buffered
	handler frameHandler
	text    textHandler
	message byte  // opcode of the message in progress, or 0
	length  int64 // of its frames so far
	data    []byte
}

func (p *framePump) nextHeader() (frameHeader, error) {
	for {
		header, ok, err := parseFrameHeader(p.src.buf)
		if err != nil {
			return header, err
		}
		if ok {
			return header, p.checkHeader(header)
		}
		if err := p.src.more(); err != nil {
			return header, err
		}
	}
}

func (p *framePump) checkHeader(header frameHeader) error {
	if header.masked {
		return frameError("WS frame: server-to-client frame is masked (RFC 6455 §5.1)", "§5.1")
	}
	switch header.opcode {
	case opClose, opPing, opPong:
		return nil
	case opContinuation:
		if p.message == 0 {
			return frameError("WS frame: continuation frame with no message in progress", "§5.4")
		}
	case opText, opBinary:
		if p.message != 0 {
			return frameError(fmt.Sprintf("WS frame: new message (opcode %d) started while a previous message was in progress", header.opcode), "§5.4")
		}
	default:
		return frameError(fmt.Sprintf("WS frame: reserved opcode 0x%x", header.opcode), "§5.2")
	}
	if p.length+header.length > maxWebSocketMessage {
		return &ProtocolError{
			Message: fmt.Sprintf("WS message exceeded %d bytes across continuation frames", maxWebSocketMessage),
			Code:    CodeWSMessageTooLarge,
		}
	}
	return nil
}

// advance accounts for a data frame and reports whether it ends its message.
func (p *framePump) advance(header frameHeader) (last bool) {
	if header.fin {
		p.message, p.length = 0, 0
		return true
	}
	if header.opcode != opContinuation {
		p.message = header.opcode
	}
	p.length += header.length
	return false
}

func (p *framePump) textFrame(header frameHeader) error {
	p.src.discard(header.size)
	last := p.advance(header)
	remaining := header.length
	for {
		piece := p.src.buf[:min(int64(len(p.src.buf)), remaining)]
		if remaining -= int64(len(piece)); len(piece) > 0 || remaining == 0 && last {
			if err := p.text(piece, last && remaining == 0); err != nil {
				return err
			}
		}
		p.src.discard(len(piece))
		if remaining == 0 {
			return nil
		}
		if err := p.src.more(); isEOF(err) {
			return &ProtocolError{Message: fmt.Sprintf("WS frame: unexpected EOF with %d payload bytes remaining", remaining), Code: CodeEOF}
		} else if err != nil {
			return err
		}
	}
}

func (p *framePump) bufferedFrame(header frameHeader) error {
	switch header.opcode {
	case opClose, opPing, opPong:
		payload, err := p.appendPayload(nil, header)
		if err != nil {
			return err
		}
		switch header.opcode {
		case opClose:
			p.handler.closeFrame(payload)
		case opPing:
			p.handler.ping(payload)
		}
		return nil
	}
	var err error
	if p.data, err = p.appendPayload(p.data, header); err != nil || !p.advance(header) {
		return err
	}
	p.handler.message(p.data)
	p.data = nil
	return nil
}

// appendPayload consumes a frame and appends its payload to dst.
func (p *framePump) appendPayload(dst []byte, header frameHeader) ([]byte, error) {
	p.src.discard(header.size)
	for remaining := header.length; ; {
		piece := p.src.buf[:min(int64(len(p.src.buf)), remaining)]
		dst = append(dst, piece...)
		p.src.discard(len(piece))
		if remaining -= int64(len(piece)); remaining == 0 {
			return dst, nil
		}
		if err := p.src.more(); isEOF(err) {
			size := int64(header.size) + header.length
			return dst, &ProtocolError{Message: fmt.Sprintf("WS frame: unexpected EOF after %d/%d bytes", size-remaining, size), Code: CodeEOF}
		} else if err != nil {
			return dst, err
		}
	}
}
