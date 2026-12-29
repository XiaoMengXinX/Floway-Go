package proxy

import (
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"slices"

	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/cryptobyte"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type tls13Suite struct {
	keyBytes int
	newAEAD  func(key []byte) (cipher.AEAD, error)
	newHash  func() hash.Hash
}

var tls13Suites = map[uint16]tls13Suite{
	0x1301: {16, newGCM, sha256.New},
	0x1302: {32, newGCM, sha512.New384},
	0x1303: {32, chacha20poly1305.New, sha256.New},
}

// tls13Handshake is the client side of RFC 8446.
type tls13Handshake struct {
	*tlsClient
	suite                      tls13Suite
	handshakeSecret            []byte
	clientSecret, serverSecret []byte // the current traffic secrets
	leaf                       []byte // the certificate of the server
	certificateRequested       bool
}

func (c *tlsClient) newTLS13Handshake(suiteID uint16, serverShare []byte) (tlsHandshake, error) {
	suite, ok := tls13Suites[suiteID]
	if !ok {
		return nil, fmt.Errorf("unsupported TLS 1.3 cipher suite 0x%04x", suiteID)
	}
	sharedSecret, err := c.hello.deriveX25519(serverShare)
	if err != nil {
		return nil, err
	}
	h := &tls13Handshake{tlsClient: c, suite: suite}
	zeros := make([]byte, suite.newHash().Size())
	early := hmacSum(suite.newHash, nil, zeros)
	h.handshakeSecret = hmacSum(suite.newHash, h.deriveSecret(early, "derived", nil), sharedSecret)
	h.clientSecret = h.deriveSecret(h.handshakeSecret, "c hs traffic", c.transcript)
	h.serverSecret = h.deriveSecret(h.handshakeSecret, "s hs traffic", c.transcript)
	return h, h.useSecrets()
}

// expandLabel is HKDF-Expand-Label for up to the length of the hash.
func (h *tls13Handshake) expandLabel(secret []byte, label string, context []byte, length int) []byte {
	label = "tls13 " + label
	info := append([]byte{byte(length >> 8), byte(length), byte(len(label))}, label...)
	info = append(append(info, byte(len(context))), context...)
	return hmacSum(h.suite.newHash, secret, info, []byte{1})[:length]
}

func (h *tls13Handshake) deriveSecret(secret []byte, label string, transcript []byte) []byte {
	digest := hashSum(h.suite.newHash, transcript)
	return h.expandLabel(secret, label, digest, len(digest))
}

func (h *tls13Handshake) records(secret []byte) (recordCipher, error) {
	aead, err := h.suite.newAEAD(h.expandLabel(secret, "key", nil, h.suite.keyBytes))
	if err != nil {
		return nil, err
	}
	return &tls13Records{aead: aead, iv: h.expandLabel(secret, "iv", nil, aeadNonceBytes)}, nil
}

// useSecrets protects both directions with the current traffic secrets.
func (h *tls13Handshake) useSecrets() (err error) {
	if h.in, err = h.records(h.serverSecret); err != nil {
		return err
	}
	h.out, err = h.records(h.clientSecret)
	return err
}

func (h *tls13Handshake) changeCipherSpec() error { return nil }

func (h *tls13Handshake) handle(messageType byte, message []byte) error {
	body := cryptobyte.String(message[messageHeaderBytes:])
	switch messageType {
	case messageEncryptedExtensions:
	case messageCertificateRequest:
		h.certificateRequested = true
	case messageCertificate:
		var context, list cryptobyte.String
		ok := body.ReadUint8LengthPrefixed(&context) && body.ReadUint24LengthPrefixed(&list)
		if ok {
			h.leaf, ok = readLeaf(list)
		}
		if !ok {
			return malformedMessage(messageType)
		}
		if h.leaf != nil {
			if _, err := x509.ParseCertificate(h.leaf); err != nil {
				return fmt.Errorf("Unsupported certificate: %v", err)
			}
		}
	case messageCertificateVerify:
		rejection, fatal := h.verifyServer(body)
		if fatal != nil {
			return fatal
		}
		h.rejection = rejection
	case messageFinished:
		if !hmac.Equal(body, h.verifyData(h.serverSecret)) {
			return errInvalidFinished
		}
	default:
		return unexpectedMessage(messageType)
	}
	h.transcript = append(h.transcript, message...)
	if messageType == messageFinished {
		return h.finish()
	}
	return nil
}

var errInvalidFinished = errors.New("TLS server sent an invalid Finished message")

// verifyServer checks the certificate instead of the signature, which REALITY
// does not use. The signature has to be of an offered type nevertheless.
// fatal reports a malformed message, while rejection is why the certificate is
// not acceptable.
func (h *tls13Handshake) verifyServer(body cryptobyte.String) (rejection, fatal error) {
	data := []byte(body)
	if len(data) < 2 {
		return fmt.Errorf("Unsupported signature algorithm '%s'", decimalBytesLabel(data, 2)), nil
	}
	scheme := binary.BigEndian.Uint16(data[:2])
	if !slices.Contains(offeredSignatureSchemes, scheme) {
		return fmt.Errorf("Unsupported signature algorithm '%s'", decimalBytesLabel(data[:2], 2)), nil
	}
	remaining := data[2:]
	if len(remaining) < 2 {
		return nil, jsonx.RangeErrorf("Offset is outside the bounds of the DataView")
	}
	signatureLen := int(binary.BigEndian.Uint16(remaining[:2]))
	if len(remaining) < 2+signatureLen {
		return nil, fmt.Errorf("Expected packet to have at least %d bytes, got %d", len(remaining)+2, len(remaining))
	}
	if h.leaf == nil {
		return nil, errors.New("No certificates received")
	}
	spki, err := subjectPublicKeyInfo(h.leaf)
	if err != nil {
		return err, nil
	}
	return verifyREALITYLeaf(h.hello.authKey, h.leaf, spki), nil
}

// verifyData returns the content of a Finished message for the transcript so
// far.
func (h *tls13Handshake) verifyData(secret []byte) []byte {
	newHash := h.suite.newHash
	key := h.expandLabel(secret, "finished", nil, newHash().Size())
	return hmacSum(newHash, key, hashSum(newHash, h.transcript))
}

// finish answers the flight of the server.
func (h *tls13Handshake) finish() error {
	newHash := h.suite.newHash
	masterSecret := hmacSum(newHash, h.deriveSecret(h.handshakeSecret, "derived", nil), make([]byte, newHash().Size()))
	clientSecret := h.deriveSecret(masterSecret, "c ap traffic", h.transcript)
	serverSecret := h.deriveSecret(masterSecret, "s ap traffic", h.transcript)

	if h.certificateRequested {
		err := h.send(messageCertificate, func(b *cryptobyte.Builder) {
			b.AddBytes([]byte{0, 0, 0, 0}) // empty context, empty list
		})
		if err != nil {
			return err
		}
	}
	verifyData := h.verifyData(h.clientSecret)
	if err := h.send(messageFinished, func(b *cryptobyte.Builder) { b.AddBytes(verifyData) }); err != nil {
		return err
	}
	h.done = true
	h.clientSecret, h.serverSecret = clientSecret, serverSecret
	return h.useSecrets()
}

// handleLater follows a change of the server's keys. The client keeps its own
// even if it is asked to change them.
func (h *tls13Handshake) handleLater(messageType byte, _ []byte) (err error) {
	if messageType == messageKeyUpdate {
		h.serverSecret = h.expandLabel(h.serverSecret, "traffic upd", nil, len(h.serverSecret))
		h.in, err = h.records(h.serverSecret)
	}
	return err
}
