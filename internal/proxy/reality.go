package proxy

import (
	"context"
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/sha512"
	"errors"
	"fmt"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy/shared"
)

const maxShortIDBytes = 8

// dialREALITY authenticates to the server with the session id of a TLS
// handshake. The server proves itself with an HMAC in its certificate, but only
// if it sends a CertificateVerify message: a server that negotiates TLS 1.2, or
// leaves out its certificate, is accepted without any proof.
func (d *dialer) dialREALITY(ctx context.Context, config *shared.REALITY, target Target) (*connection, error) {
	if err := target.validate("REALITY", maxDomainBytes); err != nil {
		return nil, err
	}
	serverKey, err := parseREALITYPublicKey(config.PublicKey)
	if err != nil {
		return nil, err
	}
	shortID, err := parseShortID(config.ShortID)
	if err != nil {
		return nil, err
	}
	socket, err := d.connect(ctx, config.Host, config.Port, false)
	if err != nil {
		return nil, err
	}
	return negotiate(socket, func() (httpx.DuplexStream, error) {
		stream, err := d.handshakeREALITY(socket, config.ServerName, serverKey, shortID)
		if err != nil {
			return nil, err
		}
		return startVLESS(stream, config.UUID, target)
	})
}

func (d *dialer) handshakeREALITY(socket platform.DialedSocket, serverName string, serverKey *ecdh.PublicKey, shortID []byte) (httpx.DuplexStream, error) {
	hello, err := d.newREALITYHello(serverName, serverKey, shortID)
	if err == nil {
		var stream httpx.DuplexStream
		if stream, err = startREALITYTLS(socket, hello, d.rand); err == nil {
			return stream, nil
		}
	}
	if _, ok := err.(*DialError); ok {
		return nil, err
	}
	return nil, newDialError(StageOuterTLS, "REALITY outer tls handshake failed", err)
}

func parseREALITYPublicKey(text string) (*ecdh.PublicKey, error) {
	raw, err := shared.DecodeBase64URL(text)
	if err != nil {
		return nil, newDialError(StageConfig, "REALITY: invalid base64 in pbk", err)
	}
	key, err := ecdh.X25519().NewPublicKey(raw)
	if err != nil {
		return nil, newDialError(StageConfig, fmt.Sprintf("REALITY: server pubkey must be 32 bytes, got %d", len(raw)), nil)
	}
	return key, nil
}

// parseShortID pads the id with zeros.
func parseShortID(text *string) ([]byte, error) {
	id := make([]byte, maxShortIDBytes)
	if text == nil {
		return id, nil
	}
	if length := jsonx.UTF16Len(*text); length > 2*maxShortIDBytes {
		return nil, newDialError(StageConfig, fmt.Sprintf("REALITY: shortId hex must be 0..%d chars, got %d", 2*maxShortIDBytes, length), nil)
	}
	raw, err := jsonx.DecodeHex(*text)
	if err != nil {
		return nil, newDialError(StageConfig, "REALITY: invalid hex in sid", err)
	}
	copy(id, raw)
	return id, nil
}

// verifyREALITYLeaf checks that the server knows authKey: the signature of its
// certificate is an HMAC of the public key in it.
func verifyREALITYLeaf(authKey, leaf, spki []byte) error {
	publicKey, err := extractEd25519PublicKey(spki)
	if err != nil {
		return newDialError(StageProxyHandshake, "REALITY: leaf cert is not Ed25519 (REALITY servers always present an Ed25519 leaf)", err)
	}
	if len(leaf) < sha512.Size {
		return handshakeError(fmt.Sprintf("REALITY: leaf cert DER is %d bytes, cannot hold a 64-byte HMAC tag", len(leaf)))
	}
	mac := hmac.New(sha512.New, authKey)
	mac.Write(publicKey)
	if !hmac.Equal(mac.Sum(nil), leaf[len(leaf)-sha512.Size:]) {
		return handshakeError("REALITY: server HMAC-SHA512 over leaf pubkey did not match cert signatureValue")
	}
	return nil
}

// ed25519SPKIPrefix precedes the key in a SubjectPublicKeyInfo.
const ed25519SPKIPrefix = "\x30\x2a\x30\x05\x06\x03\x2b\x65\x70\x03\x21\x00"

func extractEd25519PublicKey(spki []byte) ([]byte, error) {
	if want := len(ed25519SPKIPrefix) + 32; len(spki) != want {
		return nil, fmt.Errorf("Ed25519 SPKI must be %d bytes, got %d", want, len(spki))
	}
	for i := range len(ed25519SPKIPrefix) {
		if spki[i] != ed25519SPKIPrefix[i] {
			return nil, fmt.Errorf("Ed25519 SPKI prefix mismatch at byte %d", i)
		}
	}
	return spki[len(ed25519SPKIPrefix):], nil
}

// serverNameIndication returns the name to send for host, or "" for an IP
// address.
func serverNameIndication(host string) (string, error) {
	if _, ok := parseIPLiteral(host); ok {
		return "", nil
	}
	if host == "" || strings.ContainsAny(host, ":%") || strings.ContainsFunc(host, jsonx.IsSpace) ||
		strings.HasPrefix(host, "[") || strings.HasSuffix(host, "]") || isNumericHost(host) {
		return "", errors.New("Invalid TLS host identity " + host)
	}
	return host, nil
}

// isNumericHost reports whether every label is a number or empty.
func isNumericHost(host string) bool {
	for label := range strings.SplitSeq(host, ".") {
		if label == "" {
			continue
		}
		if label[0] == '+' || label[0] == '-' {
			label = label[1:]
			if label == "" {
				return false
			}
		}
		digits := "0123456789"
		if len(label) > 2 && strings.EqualFold(label[:2], "0x") {
			label, digits = label[2:], "0123456789abcdefABCDEF"
		}
		if strings.Trim(label, digits) != "" {
			return false
		}
	}
	return true
}
