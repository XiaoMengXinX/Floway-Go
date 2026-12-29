package proxy

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hmac"
	"errors"
	"hash"
	"strconv"
	"strings"

	"golang.org/x/crypto/cryptobyte"
	"golang.org/x/crypto/cryptobyte/asn1"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
)

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func hmacSum(newHash func() hash.Hash, key []byte, parts ...[]byte) []byte {
	mac := hmac.New(newHash, key)
	for _, part := range parts {
		mac.Write(part)
	}
	return mac.Sum(nil)
}

func hashSum(newHash func() hash.Hash, data []byte) []byte {
	h := newHash()
	h.Write(data)
	return h.Sum(nil)
}

// deriveX25519 combines the key share of the ClientHello with that of the
// server.
func (h *realityHello) deriveX25519(serverShare []byte) ([]byte, error) {
	key, err := ecdh.X25519().NewPublicKey(serverShare)
	if err != nil {
		return nil, err
	}
	return h.keyShare.ECDH(key)
}

// subjectPublicKeyInfo returns the element of that name in a certificate, which
// does not have to be valid otherwise.
func subjectPublicKeyInfo(certificate []byte) ([]byte, error) {
	der := cryptobyte.String(certificate)
	var outer, content, spki cryptobyte.String
	ok := der.ReadASN1(&outer, asn1.SEQUENCE) && outer.ReadASN1(&content, asn1.SEQUENCE) &&
		content.SkipOptionalASN1(asn1.Tag(0).Constructed().ContextSpecific()) &&
		content.SkipASN1(asn1.INTEGER) && // serial number
		content.SkipASN1(asn1.SEQUENCE) && // signature algorithm
		content.SkipASN1(asn1.SEQUENCE) && // issuer
		content.SkipASN1(asn1.SEQUENCE) && // validity
		content.SkipASN1(asn1.SEQUENCE) && // subject
		content.ReadASN1Element(&spki, asn1.SEQUENCE)
	if !ok {
		return nil, errors.New("malformed certificate")
	}
	return spki, nil
}

// decimalBytesLabel formats bytes as JavaScript joins them in the reference's
// signature and curve type error messages.
func decimalBytesLabel(data []byte, limit int) string {
	if len(data) > limit {
		data = data[:limit]
	}
	parts := make([]string, len(data))
	for i, b := range data {
		parts[i] = strconv.Itoa(int(b))
	}
	return strings.Join(parts, ",")
}

type dataError struct{ cause error }

func (e *dataError) Error() string     { return "Invalid keyData" }
func (e *dataError) ErrorName() string { return "DataError" }
func (e *dataError) Unwrap() error     { return e.cause }

func invalidKeyData() error {
	return &dataError{&httpx.SystemError{Name: "TypeError", Code: "ERR_INVALID_ARG_VALUE", Message: "Invalid key data"}}
}
