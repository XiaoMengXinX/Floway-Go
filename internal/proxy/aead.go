package proxy

import (
	"crypto/aes"
	"crypto/cipher"
	"errors"
	"fmt"

	"golang.org/x/crypto/chacha20poly1305"
)

const (
	aeadNonceBytes = 12
	aeadTagBytes   = 16
)

// nonce is a little-endian counter that wraps around.
type nonce [aeadNonceBytes]byte

func (n *nonce) advance() {
	for i := range n {
		if n[i]++; n[i] != 0 {
			return
		}
	}
}

type aeadKind int

const (
	aesGCM aeadKind = iota // AES-128 or AES-256, depending on the key
	chaCha20Poly1305
)

// aead encrypts without additional data and appends the tag to the ciphertext.
type aead struct {
	cipher.AEAD
	invalidTag string // error message
}

// newAEAD needs a key of a length that kind supports.
func newAEAD(kind aeadKind, key []byte) aead {
	var (
		sealer  cipher.AEAD
		message = "invalid tag"
		err     error
	)
	if kind == chaCha20Poly1305 {
		sealer, err = chacha20poly1305.New(key)
	} else {
		message = "aes-gcm: invalid tag"
		var block cipher.Block
		if block, err = aes.NewCipher(key); err == nil {
			sealer, err = cipher.NewGCM(block)
		}
	}
	if err != nil {
		panic(err) // the length of the key is fixed by the method
	}
	return aead{sealer, message}
}

func (a aead) decrypt(at nonce, ciphertext []byte) ([]byte, error) {
	if len(ciphertext) < aeadTagBytes {
		return nil, fmt.Errorf(`"ciphertext" expected length >= tagLength=%d`, aeadTagBytes)
	}
	plaintext, err := a.Open(ciphertext[:0], at[:], ciphertext, nil)
	if err != nil {
		return nil, errors.New(a.invalidTag)
	}
	return plaintext, nil
}

// aeadSequence is one direction of a connection: every operation uses the next
// nonce.
type aeadSequence struct {
	aead
	next nonce
}

// seal appends the encrypted plaintext to dst.
func (s *aeadSequence) seal(dst, plaintext []byte) []byte {
	dst = s.Seal(dst, s.next[:], plaintext, nil)
	s.next.advance()
	return dst
}

// open decrypts in place.
func (s *aeadSequence) open(ciphertext []byte) ([]byte, error) {
	plaintext, err := s.decrypt(s.next, ciphertext)
	s.next.advance()
	return plaintext, err
}

// sealFrame appends payload as Shadowsocks frames it: its length, then itself,
// each encrypted.
func (s *aeadSequence) sealFrame(dst, payload []byte) []byte {
	return s.seal(s.seal(dst, []byte{byte(len(payload) >> 8), byte(len(payload))}), payload)
}
