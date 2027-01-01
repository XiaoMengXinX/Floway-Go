package proxy

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"sync"

	"golang.org/x/crypto/cryptobyte"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
)

const (
	messageClientHello         byte = 1
	messageServerHello         byte = 2
	messageNewSessionTicket    byte = 4
	messageEncryptedExtensions byte = 8
	messageCertificate         byte = 11
	messageCertificateRequest  byte = 13
	messageCertificateVerify   byte = 15
	messageFinished            byte = 20
	messageKeyUpdate           byte = 24

	messageHeaderBytes = 4
)

func buildMessage(messageType byte, body func(b *cryptobyte.Builder)) ([]byte, error) {
	var b cryptobyte.Builder
	b.AddUint8(messageType)
	b.AddUint24LengthPrefixed(body)
	return b.Bytes()
}

// tlsClient is a TLS client for a ClientHello of the caller's making. It leaves
// the authentication of the server to REALITY.
type tlsClient struct {
	transport httpx.DuplexStream
	hello     *realityHello

	storage []byte
	input   []byte // the part of storage that is not processed yet
	partial []byte // handshake messages, the last one possibly incomplete
	in, out recordCipher

	transcript []byte       // the messages of the handshake
	protocol   tlsHandshake // nil until the version is known
	// done is set when the handshake is complete.
	done bool
}

// tlsHandshake is the part of the handshake that depends on the version.
type tlsHandshake interface {
	// handle processes a message that follows the ServerHello.
	handle(messageType byte, message []byte) error
	// handleLater processes a message that follows the handshake.
	handleLater(messageType byte, message []byte) error
}

var errClosedByPeer = errors.New("TLS ended before handshake")
var errTLSConnectionClosed = errors.New("TLS connection closed")

// startREALITYTLS authenticates the server before sending the client Finished.
func startREALITYTLS(transport httpx.DuplexStream, hello *realityHello) (httpx.DuplexStream, error) {
	c := &tlsClient{transport: transport, hello: hello, in: plainRecords{}, out: plainRecords{}}
	if err := c.sendMessage(hello.message); err != nil {
		return nil, err
	}
	for !c.done {
		if err := c.receive(); err == io.EOF {
			return nil, errClosedByPeer
		} else if err != nil {
			return nil, err
		}
		err := c.processFlight()
		if err == io.EOF {
			return nil, errClosedByPeer
		}
		if err != nil {
			return nil, err
		}
	}
	c.transcript, c.partial = nil, nil
	stream := &tlsStream{relay: newRelay(), client: c}
	go stream.forward()
	return stream, nil
}

// receive appends the result of one read to input. Nothing may refer to records
// that nextRecord has returned.
func (c *tlsClient) receive() error {
	if c.storage == nil {
		c.storage = make([]byte, maxRecordBytes+readBufferBytes)
	}
	buffered := copy(c.storage, c.input)
	n, err := c.transport.Read(c.storage[buffered : buffered+readBufferBytes])
	c.input = c.storage[:buffered+n]
	if err == io.EOF && n > 0 {
		return nil
	}
	return err
}

// nextRecord returns the next record in input, decrypted. ok is false if it is
// not complete yet.
func (c *tlsClient) nextRecord() (contentType byte, content []byte, ok bool, err error) {
	if len(c.input) < recordHeaderBytes {
		return 0, nil, false, nil
	}
	end := recordHeaderBytes + int(c.input[3])<<8 + int(c.input[4])
	if len(c.input) < end {
		return 0, nil, false, nil
	}
	record := c.input[:end]
	c.input = c.input[end:]
	contentType, content, err = c.in.open(record[0], record[recordHeaderBytes:])
	return contentType, content, err == nil, err
}

// processFlight handles the complete records in input, up to the end of the
// handshake.
func (c *tlsClient) processFlight() error {
	for !c.done {
		contentType, content, ok, err := c.nextRecord()
		if !ok {
			return err
		}
		switch contentType {
		case recordHandshake:
			err = c.eachMessage(content, c.handleMessage)
		case recordChangeCipherSpec: // Dummy compatibility record.
		case recordAlert:
			err = alertError(content)
		default:
			err = fmt.Errorf("unexpected TLS record of type %d", contentType)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// eachMessage passes on the messages that content completes. handle gets them
// including the header.
func (c *tlsClient) eachMessage(content []byte, handle func(messageType byte, message []byte) error) error {
	c.partial = append(c.partial, content...)
	for len(c.partial) >= messageHeaderBytes {
		end := messageHeaderBytes + int(c.partial[1])<<16 + int(c.partial[2])<<8 + int(c.partial[3])
		if len(c.partial) < end {
			break
		}
		message := bytes.Clone(c.partial[:end])
		c.partial = c.partial[end:]
		if err := handle(message[0], message); err != nil {
			return err
		}
	}
	return nil
}

func (c *tlsClient) handleMessage(messageType byte, message []byte) error {
	switch {
	case c.done:
		return nil
	case c.protocol != nil:
		return c.protocol.handle(messageType, message)
	case messageType == messageServerHello:
		return c.handleServerHello(message)
	}
	return unexpectedMessage(messageType)
}

func unexpectedMessage(messageType byte) error {
	return fmt.Errorf("unexpected TLS handshake message of type %d", messageType)
}

func malformedMessage(messageType byte) error {
	return fmt.Errorf("malformed TLS handshake message of type %d", messageType)
}

// helloRetryRandom marks a ServerHello as a HelloRetryRequest.
const helloRetryRandom = "\xcf\x21\xad\x74\xe5\x9a\x61\x11\xbe\x1d\x8c\x02\x1e\x65\xb8\x91" +
	"\xc2\xa2\x11\x16\x7a\xbb\x8c\x5e\x07\x9e\x09\xe2\xc8\xa8\x33\x9c"

func (c *tlsClient) handleServerHello(message []byte) error {
	var (
		body                 = cryptobyte.String(message[messageHeaderBytes:])
		random               []byte
		sessionID, extension cryptobyte.String
		extensions           cryptobyte.String
		suite                uint16
		version              uint16
		keyShare             []byte
	)
	if !body.ReadUint16(&version) || !body.ReadBytes(&random, 32) || !body.ReadUint8LengthPrefixed(&sessionID) ||
		!body.ReadUint16(&suite) || !body.Skip(1) || (!body.Empty() && !body.ReadUint16LengthPrefixed(&extensions)) {
		return malformedMessage(messageServerHello)
	}
	if string(random) == helloRetryRandom {
		return errors.New("Hello retry not supported. Please re-establish connection")
	}
	for !extensions.Empty() {
		var id uint16
		if !extensions.ReadUint16(&id) || !extensions.ReadUint16LengthPrefixed(&extension) {
			return malformedMessage(messageServerHello)
		}
		var ok bool
		switch id {
		case extensionSupportedVersions:
			ok = extension.ReadUint16(&version)
		case extensionKeyShare:
			var group uint16
			var share cryptobyte.String
			ok = extension.ReadUint16(&group) && extension.ReadUint16LengthPrefixed(&share) && group == groupX25519
			keyShare = share
		default:
			ok = true
		}
		if !ok {
			return malformedMessage(messageServerHello)
		}
	}
	c.transcript = append(bytes.Clone(c.hello.message), message...)
	if version != versionTLS13 {
		return errors.New("Server selected an unsupported TLS version")
	}
	var err error
	c.protocol, err = c.newTLS13Handshake(suite, keyShare)
	return err
}

// sendMessage sends a handshake message in a record of its own.
func (c *tlsClient) sendMessage(message []byte) error {
	_, err := c.transport.Write(c.out.seal(recordHandshake, message))
	return err
}

// send adds a message to the transcript as well.
func (c *tlsClient) send(messageType byte, body func(b *cryptobyte.Builder)) error {
	message, err := buildMessage(messageType, body)
	if err != nil {
		return err
	}
	c.transcript = append(c.transcript, message...)
	return c.sendMessage(message)
}

// readLeaf returns the first certificate of list, which has no more than that
// in common between versions, or nil if there is none.
func readLeaf(list cryptobyte.String) (leaf []byte, ok bool) {
	if list.Empty() {
		return nil, true
	}
	var certificate cryptobyte.String
	ok = list.ReadUint24LengthPrefixed(&certificate)
	return certificate, ok
}

var alertNames = map[byte]string{
	0: "CLOSE_NOTIFY", 10: "UNEXPECTED_MESSAGE", 20: "BAD_RECORD_MAC", 21: "DECRYPTION_FAILED", 22: "RECORD_OVERFLOW",
	30: "DECOMPRESSION_FAILURE", 40: "HANDSHAKE_FAILURE", 41: "NO_CERTIFICATE", 42: "BAD_CERTIFICATE",
	43: "UNSUPPORTED_CERTIFICATE", 44: "CERTIFICATE_REVOKED", 45: "CERTIFICATE_EXPIRED", 46: "CERTIFICATE_UNKNOWN",
	47: "ILLEGAL_PARAMETER", 48: "UNKNOWN_CA", 49: "ACCESS_DENIED", 50: "DECODE_ERROR", 51: "DECRYPT_ERROR",
	60: "EXPORT_RESTRICTION", 70: "PROTOCOL_VERSION", 71: "INSUFFICIENT_SECURITY", 80: "INTERNAL_ERROR",
	86: "INAPPROPRIATE_FALLBACK", 90: "USER_CANCELED", 100: "NO_RENEGOTIATION", 109: "MISSING_EXTENSION",
	110: "UNSUPPORTED_EXTENSION", 111: "CERTIFICATE_UNOBTAINABLE", 112: "UNRECOGNIZED_NAME",
	113: "BAD_CERTIFICATE_STATUS_RESPONSE", 115: "UNKNOWN_PSK_IDENTITY", 116: "CERTIFICATE_REQUIRED",
	120: "NO_APPLICATION_PROTOCOL",
}

// alertError returns io.EOF for the regular end of the connection, and nil for
// an alert that does not end it.
func alertError(content []byte) error {
	const levelFatal, closeNotify = 2, 0
	if len(content) != 2 {
		return malformedMessage(recordAlert)
	}
	level, description := content[0], content[1]
	switch {
	case level == levelFatal:
		name, ok := alertNames[description]
		if !ok {
			name = fmt.Sprint(description)
		}
		return errors.New("Fatal alert: " + name)
	case description == closeNotify:
		return io.EOF
	}
	return nil
}

// tlsStream is the plaintext of a connection whose handshake is complete.
type tlsStream struct {
	*relay
	client       *tlsClient
	writeMu      sync.Mutex // serializes use of outbound record keys
	writeErr     error      // first terminal write error; guarded by relay.mu
	writeAborted bool       // transport abort has been requested; guarded by relay.mu
}

var _ httpx.DuplexStream = (*tlsStream)(nil)

// forward relays the received data. The end of the connection reaches the
// transport as soon as it is received, whether or not anyone reads.
func (s *tlsStream) forward() {
	if err := s.client.receiveData(s.put); err != nil {
		s.fail(err)
	}
}

// fail ends both halves unless the reader has given up before. A connection that
// breaks off without a close_notify alert has ended regularly.
func (s *tlsStream) fail(err error) {
	if !s.end(err) {
		return
	}
	if err == io.EOF {
		s.CloseWrite()
	} else {
		s.AbortWrite(err)
	}
}

// receiveData passes on data until the connection ends, which is an error, or
// put returns false.
func (c *tlsClient) receiveData(put func([]byte) bool) error {
	for {
		contentType, content, ok, err := c.nextRecord()
		if err != nil {
			return err
		}
		if !ok {
			if err := c.receive(); err != nil {
				return err
			}
			continue
		}
		switch contentType {
		case recordApplicationData:
			if !put(content) {
				return nil
			}
		case recordAlert:
			err = alertError(content)
		case recordHandshake:
			err = c.eachMessage(content, c.protocol.handleLater)
		}
		if err != nil {
			return err
		}
	}
}

// writeFailure prefers the first receive failure to the latched write error.
func (s *tlsStream) writeFailure() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil && s.err != io.EOF {
		return s.err
	}
	if s.writeErr != nil {
		return s.writeErr
	}
	if s.err != nil {
		return errTLSConnectionClosed
	}
	return nil
}

// stopWrite latches the first write error, while allowing a graceful close
// to escalate to a transport abort if the receive half later fails.
func (s *tlsStream) stopWrite(reason error, abort bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	wasOpen := s.writeErr == nil
	if wasOpen {
		s.writeErr = reason
	}
	if abort && !s.writeAborted {
		s.writeAborted = true
		return true
	}
	return wasOpen
}

func (s *tlsStream) Write(p []byte) (int, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := s.writeFailure(); err != nil {
		return 0, err
	}
	written := 0
	for written < len(p) {
		if err := s.writeFailure(); err != nil {
			return written, err
		}
		content := p[written:min(len(p), written+maxRecordContent)]
		record := s.client.out.seal(recordApplicationData, content)
		if err := s.writeFailure(); err != nil {
			return written, err
		}
		n, err := s.client.transport.Write(record)
		if stopped := s.writeFailure(); stopped != nil {
			if n == len(record) {
				written += len(content)
			}
			return written, stopped
		}
		if err == nil && n != len(record) {
			err = io.ErrShortWrite
		}
		if err != nil {
			s.AbortWrite(err)
			return written, err
		}
		written += len(content)
	}
	return written, nil
}

func (s *tlsStream) CancelRead(reason error) {
	if !s.end(io.EOF) {
		return
	}
	s.client.transport.CancelRead(reason)
	if reason == nil {
		s.CloseWrite()
	} else {
		s.AbortWrite(reason)
	}
}

func (s *tlsStream) CloseWrite() {
	if s.stopWrite(errTLSConnectionClosed, false) {
		s.client.transport.CloseWrite()
	}
}

func (s *tlsStream) AbortWrite(reason error) {
	if reason == nil {
		reason = errTLSConnectionClosed
	}
	if s.stopWrite(reason, true) {
		s.client.transport.AbortWrite(reason)
	}
}
