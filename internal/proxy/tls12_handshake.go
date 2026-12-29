package proxy

import (
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"io"
	"slices"

	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/cryptobyte"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// tls12SignatureAlgorithm is a signature scheme of TLS 1.2 and how to verify
// it with the public key of the server certificate.
type tls12SignatureAlgorithm struct {
	name   string
	hash   crypto.Hash
	verify func(publicKey any, hash crypto.Hash, signed, signature []byte) bool
}

var tls12SignatureAlgorithms = map[uint16]tls12SignatureAlgorithm{
	0x0403: {"ECDSA_SECP256R1_SHA256", crypto.SHA256, verifyECDSASignature},
	0x0503: {"ECDSA_SECP384R1_SHA384", crypto.SHA384, verifyECDSASignature},
	0x0804: {"RSA_PSS_RSAE_SHA256", crypto.SHA256, verifyRSAPSSSignature},
	0x0401: {"RSA_PKCS1_SHA256", crypto.SHA256, verifyRSAPKCS1Signature},
	0x0501: {"RSA_PKCS1_SHA384", crypto.SHA384, verifyRSAPKCS1Signature},
	0x0601: {"RSA_PKCS1_SHA512", crypto.SHA512, verifyRSAPKCS1Signature},
}

func signatureDigest(hash crypto.Hash, signed []byte) []byte {
	h := hash.New()
	h.Write(signed)
	return h.Sum(nil)
}

func verifyECDSASignature(publicKey any, hash crypto.Hash, signed, signature []byte) bool {
	key, ok := publicKey.(*ecdsa.PublicKey)
	if !ok {
		return false
	}
	return ecdsa.VerifyASN1(key, signatureDigest(hash, signed), signature)
}

func verifyRSAPKCS1Signature(publicKey any, hash crypto.Hash, signed, signature []byte) bool {
	key, ok := publicKey.(*rsa.PublicKey)
	if !ok {
		return false
	}
	return rsa.VerifyPKCS1v15(key, hash, signatureDigest(hash, signed), signature) == nil
}

func verifyRSAPSSSignature(publicKey any, hash crypto.Hash, signed, signature []byte) bool {
	key, ok := publicKey.(*rsa.PublicKey)
	if !ok {
		return false
	}
	options := &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: hash}
	return rsa.VerifyPSS(key, hash, signatureDigest(hash, signed), signature, options) == nil
}

type tls12Suite struct {
	keyBytes, macBytes, ivBytes int
	// rsaKeyExchange encrypts the secret with the key in the certificate,
	// instead of X25519.
	rsaKeyExchange bool
	newHash        func() hash.Hash
	newRecords     func(key, mac, iv []byte, rand io.Reader) (recordCipher, error)
}

var tls12Suites = map[uint16]tls12Suite{
	0xc02f: {16, 0, 4, false, sha256.New, newTLS12GCM},
	0xc02b: {16, 0, 4, false, sha256.New, newTLS12GCM},
	0xc030: {32, 0, 4, false, sha512.New384, newTLS12GCM},
	0xc02c: {32, 0, 4, false, sha512.New384, newTLS12GCM},
	0xcca8: {32, 0, 12, false, sha256.New, newTLS12ChaCha20},
	0xcca9: {32, 0, 12, false, sha256.New, newTLS12ChaCha20},
	0xc013: {16, sha1.Size, 0, false, sha256.New, newTLS12CBC},
	0xc009: {16, sha1.Size, 0, false, sha256.New, newTLS12CBC},
	0x009c: {16, 0, 4, true, sha256.New, newTLS12GCM},
}

// tls12Handshake is the client side of RFC 5246. It checks that the server
// proves possession of the certificate key in ServerKeyExchange.
type tls12Handshake struct {
	*tlsClient
	suite        tls12Suite
	serverRandom []byte
	leaf         []byte
	serverShare  []byte

	masterSecret []byte
	pendingIn    recordCipher // used after the server's ChangeCipherSpec
}

func (c *tlsClient) newTLS12Handshake(suiteID uint16, serverRandom []byte) (tlsHandshake, error) {
	suite, ok := tls12Suites[suiteID]
	if !ok {
		return nil, fmt.Errorf("unsupported TLS 1.2 cipher suite 0x%04x", suiteID)
	}
	return &tls12Handshake{tlsClient: c, suite: suite, serverRandom: serverRandom}, nil
}

func (h *tls12Handshake) handle(messageType byte, message []byte) error {
	body := cryptobyte.String(message[messageHeaderBytes:])
	ok := true
	switch messageType {
	case messageCertificate:
		var list cryptobyte.String
		if ok = body.ReadUint24LengthPrefixed(&list); ok {
			h.leaf, ok = readLeaf(list)
		}
		if ok && h.leaf != nil {
			if _, err := x509.ParseCertificate(h.leaf); err != nil {
				return fmt.Errorf("Unsupported certificate: %v", err)
			}
		}
	case messageServerKeyExchange:
		if err := h.handleServerKeyExchange(message); err != nil {
			return err
		}
	case messageCertificateRequest:
	case messageServerHelloDone, messageNewSessionTicket:
	case messageFinished:
		if h.pendingIn != nil || h.masterSecret == nil {
			return unexpectedMessage(messageType) // not encrypted
		}
		if !hmac.Equal(body, h.verifyData("server finished")) {
			return errInvalidFinished
		}
		h.done = true
	default:
		return unexpectedMessage(messageType)
	}
	if !ok {
		return malformedMessage(messageType)
	}
	h.transcript = append(h.transcript, message...)
	if messageType == messageServerHelloDone {
		return h.answer()
	}
	return nil
}

func (h *tls12Handshake) handleServerKeyExchange(message []byte) error {
	if h.leaf == nil {
		return errors.New("No certificates received")
	}
	body := message[messageHeaderBytes:]
	if len(body) == 0 || body[0] != 3 {
		return errors.New(`expected "named_group" key share`)
	}
	if len(body) < 3 {
		return fmt.Errorf("unsupported curve type: %s", decimalBytesLabel(body[1:], 2))
	}
	group := binary.BigEndian.Uint16(body[1:3])
	if !supportedTLS12Group(group) {
		return fmt.Errorf("unsupported curve type: %s", decimalBytesLabel(body[1:3], 2))
	}
	data := body[3:]
	if len(data) < 1 {
		return jsonx.RangeErrorf("Offset is outside the bounds of the DataView")
	}
	shareLen := int(data[0])
	if len(data) < 1+shareLen {
		return fmt.Errorf("Expected packet to have at least %d bytes, got %d", len(data)+1, len(data))
	}
	share := append([]byte(nil), data[1:1+shareLen]...)
	if err := validateTLS12GroupKey(group, share); err != nil {
		return err
	}
	rest := data[1+shareLen:]
	if len(rest) < 2 {
		return fmt.Errorf("unsupported signature type: %s", decimalBytesLabel(rest, 2))
	}
	scheme := binary.BigEndian.Uint16(rest[:2])
	algorithm, ok := tls12SignatureAlgorithms[scheme]
	if !ok {
		return fmt.Errorf("unsupported signature type: %s", decimalBytesLabel(rest[:2], 2))
	}
	signatureData := rest[2:]
	if len(signatureData) < 2 {
		return jsonx.RangeErrorf("Offset is outside the bounds of the DataView")
	}
	signatureLen := int(binary.BigEndian.Uint16(signatureData[:2]))
	if len(signatureData) < 2+signatureLen {
		return fmt.Errorf("Expected packet to have at least %d bytes, got %d", len(signatureData)+2, len(signatureData))
	}
	signature := signatureData[2 : 2+signatureLen]
	h.serverShare = share

	certificate, err := x509.ParseCertificate(h.leaf)
	if err != nil {
		return fmt.Errorf("Unsupported certificate: %v", err)
	}
	signed := make([]byte, 0, len(h.hello.random)+len(h.serverRandom)+3+shareLen)
	signed = append(signed, h.hello.random...)
	signed = append(signed, h.serverRandom...)
	signed = append(signed, body[:4+shareLen]...)
	if len(signature) == 0 {
		return errors.New("Input buffer has zero length")
	}
	if len(signature) == 1 && signature[0] == 0 {
		return errors.New("Zero buffer length")
	}
	if !algorithm.verify(certificate.PublicKey, algorithm.hash, signed, signature) {
		return errors.New(algorithm.name + " signature verification failed")
	}
	return nil
}

func supportedTLS12Group(group uint16) bool {
	switch group {
	case 0x0017, 0x0018, 0x0019, 0x001d, 0x001e:
		return true
	}
	return false
}

func validateTLS12GroupKey(group uint16, share []byte) error {
	var curve ecdh.Curve
	switch group {
	case 0x0017:
		curve = ecdh.P256()
	case 0x0018:
		curve = ecdh.P384()
	case 0x0019:
		curve = ecdh.P521()
	case 0x001d:
		if len(share) != 32 {
			return invalidKeyData()
		}
		return nil
	case 0x001e:
		if len(share) != 56 {
			return invalidKeyData()
		}
		return nil
	}
	if _, err := curve.NewPublicKey(share); err != nil {
		return invalidKeyData()
	}
	return nil
}

func (h *tls12Handshake) handleLater(byte, []byte) error { return nil }

func (h *tls12Handshake) changeCipherSpec() error {
	if h.pendingIn == nil {
		return errors.New("unexpected TLS ChangeCipherSpec")
	}
	h.in, h.pendingIn = h.pendingIn, nil
	return nil
}

// answer sends the flight that follows the ServerHelloDone.
func (h *tls12Handshake) answer() error {
	preMaster, keyExchange, err := h.exchangeKeys()
	if err != nil {
		return err
	}
	if err := h.send(messageClientKeyExchange, func(b *cryptobyte.Builder) { b.AddBytes(keyExchange) }); err != nil {
		return err
	}
	h.masterSecret = h.prf(preMaster, "master secret", slices.Concat(h.hello.random, h.serverRandom), 48)
	out, err := h.deriveRecords()
	if err != nil {
		return err
	}
	if _, err := h.transport.Write(h.out.seal(recordChangeCipherSpec, []byte{1})); err != nil {
		return err
	}
	h.out = out
	verifyData := h.verifyData("client finished")
	return h.send(messageFinished, func(b *cryptobyte.Builder) { b.AddBytes(verifyData) })
}

func (h *tls12Handshake) exchangeKeys() (preMaster, message []byte, err error) {
	if h.suite.rsaKeyExchange {
		return h.encryptPreMaster()
	}
	if h.serverShare == nil {
		return nil, nil, errors.New("Key exchange without key-type not supported")
	}
	if h.leaf == nil {
		return nil, nil, errors.New("No certificates received")
	}
	if preMaster, err = h.hello.deriveX25519(h.serverShare); err != nil {
		return nil, nil, err
	}
	share := h.hello.keyShare.PublicKey().Bytes()
	return preMaster, append([]byte{byte(len(share))}, share...), nil
}

func (h *tls12Handshake) encryptPreMaster() (preMaster, message []byte, err error) {
	if h.leaf == nil {
		return nil, nil, jsonx.TypeErrorf("Cannot read properties of undefined (reading '0')")
	}
	spki, err := subjectPublicKeyInfo(h.leaf)
	if err != nil {
		return nil, nil, err
	}
	key, err := x509.ParsePKIXPublicKey(spki)
	if err != nil {
		return nil, nil, err
	}
	rsaKey, ok := key.(*rsa.PublicKey)
	if !ok {
		if _, isECDSA := key.(*ecdsa.PublicKey); isECDSA {
			return nil, nil, errors.New("expected RSASSA-PKCS1-v1_5 cert, got ECDSA")
		}
		return nil, nil, errors.New("TLS server certificate has no RSA key")
	}
	preMaster = make([]byte, 48)
	if _, err := io.ReadFull(h.rand, preMaster); err != nil {
		return nil, nil, err
	}
	binary.BigEndian.PutUint16(preMaster, versionTLS12)
	encrypted, err := rsa.EncryptPKCS1v15(rand.Reader, rsaKey, preMaster)
	if err != nil {
		return nil, nil, err
	}
	return preMaster, append(binary.BigEndian.AppendUint16(nil, uint16(len(encrypted))), encrypted...), nil
}

// deriveRecords returns the protection of what the client sends, and keeps that
// of the server until it is announced.
func (h *tls12Handshake) deriveRecords() (out recordCipher, err error) {
	s := h.suite
	block := h.prf(h.masterSecret, "key expansion", slices.Concat(h.serverRandom, h.hello.random), 2*(s.macBytes+s.keyBytes+s.ivBytes))
	next := func(n int) []byte {
		part := block[:n:n]
		block = block[n:]
		return part
	}
	clientMAC, serverMAC := next(s.macBytes), next(s.macBytes)
	clientKey, serverKey := next(s.keyBytes), next(s.keyBytes)
	clientIV, serverIV := next(s.ivBytes), next(s.ivBytes)
	if h.pendingIn, err = s.newRecords(serverKey, serverMAC, serverIV, h.rand); err != nil {
		return nil, err
	}
	return s.newRecords(clientKey, clientMAC, clientIV, h.rand)
}

// prf is the pseudorandom function of RFC 5246, section 5.
func (h *tls12Handshake) prf(secret []byte, label string, seed []byte, length int) []byte {
	seed = append([]byte(label), seed...)
	var output []byte
	for a := seed; len(output) < length; {
		a = hmacSum(h.suite.newHash, secret, a)
		output = append(output, hmacSum(h.suite.newHash, secret, a, seed)...)
	}
	return output[:length]
}

func (h *tls12Handshake) verifyData(label string) []byte {
	return h.prf(h.masterSecret, label, hashSum(h.suite.newHash, h.transcript), 12)
}

// tls12AdditionalData returns what is authenticated besides the content of a
// record.
func tls12AdditionalData(sequence uint64, contentType byte, length int) []byte {
	return appendRecordHeader(binary.BigEndian.AppendUint64(nil, sequence), contentType, length)
}

// tls12AEADRecords protects records with an AEAD (RFC 5288 and RFC 7905).
type tls12AEADRecords struct {
	aead cipher.AEAD
	iv   []byte
	// explicitNonce sends the variable part of the nonce with every record.
	explicitNonce bool
	sequence      uint64
}

const explicitNonceBytes = 8

func newTLS12GCM(key, _, iv []byte, _ io.Reader) (recordCipher, error) {
	aead, err := newGCM(key)
	return &tls12AEADRecords{aead: aead, iv: iv, explicitNonce: true}, err
}

func newTLS12ChaCha20(key, _, iv []byte, _ io.Reader) (recordCipher, error) {
	aead, err := chacha20poly1305.New(key)
	return &tls12AEADRecords{aead: aead, iv: iv}, err
}

func (r *tls12AEADRecords) seal(contentType byte, content []byte) []byte {
	additional := tls12AdditionalData(r.sequence, contentType, len(content))
	var explicit, nonce []byte
	if r.explicitNonce {
		explicit = binary.BigEndian.AppendUint64(nil, r.sequence)
		nonce = slices.Concat(r.iv, explicit)
	} else {
		nonce = sequenceNonce(r.iv, r.sequence)
	}
	r.sequence++
	record := appendRecordHeader(nil, contentType, len(explicit)+len(content)+r.aead.Overhead())
	return r.aead.Seal(append(record, explicit...), nonce, content, additional)
}

func (r *tls12AEADRecords) open(contentType byte, payload []byte) (byte, []byte, error) {
	var nonce []byte
	if r.explicitNonce {
		if len(payload) < explicitNonceBytes {
			return 0, nil, errBadDecrypt
		}
		nonce = slices.Concat(r.iv, payload[:explicitNonceBytes])
		payload = payload[explicitNonceBytes:]
	} else {
		nonce = sequenceNonce(r.iv, r.sequence)
	}
	additional := tls12AdditionalData(r.sequence, contentType, len(payload)-r.aead.Overhead())
	r.sequence++
	content, err := r.aead.Open(payload[:0], nonce, payload, additional)
	if err != nil {
		return 0, nil, errBadDecrypt
	}
	return contentType, content, nil
}

// tls12CBCRecords protects records with AES-CBC and HMAC-SHA1.
type tls12CBCRecords struct {
	block    cipher.Block
	mac      []byte
	rand     io.Reader // for initialization vectors
	sequence uint64
}

func newTLS12CBC(key, mac, _ []byte, rand io.Reader) (recordCipher, error) {
	block, err := aes.NewCipher(key)
	return &tls12CBCRecords{block: block, mac: mac, rand: rand}, err
}

func (r *tls12CBCRecords) sum(contentType byte, content []byte) []byte {
	additional := tls12AdditionalData(r.sequence, contentType, len(content))
	r.sequence++
	return hmacSum(sha1.New, r.mac, additional, content)
}

func (r *tls12CBCRecords) seal(contentType byte, content []byte) []byte {
	mac := r.sum(contentType, content)
	padding := aes.BlockSize - (len(content)+len(mac))%aes.BlockSize
	length := aes.BlockSize + len(content) + len(mac) + padding
	record := appendRecordHeader(make([]byte, 0, recordHeaderBytes+length), contentType, length)
	iv := record[recordHeaderBytes : recordHeaderBytes+aes.BlockSize]
	if _, err := io.ReadFull(r.rand, iv); err != nil {
		panic(err) // the system's source of randomness does not fail
	}
	record = append(append(record[:recordHeaderBytes+aes.BlockSize], content...), mac...)
	for range padding {
		record = append(record, byte(padding-1))
	}
	encrypted := record[recordHeaderBytes+aes.BlockSize:]
	cipher.NewCBCEncrypter(r.block, iv).CryptBlocks(encrypted, encrypted)
	return record
}

func (r *tls12CBCRecords) open(contentType byte, payload []byte) (byte, []byte, error) {
	if len(payload) < 2*aes.BlockSize || len(payload)%aes.BlockSize != 0 {
		return 0, nil, errBadDecrypt
	}
	iv, data := payload[:aes.BlockSize], payload[aes.BlockSize:]
	cipher.NewCBCDecrypter(r.block, iv).CryptBlocks(data, data)
	padding := int(data[len(data)-1]) + 1
	valid := len(data) >= padding+sha1.Size
	if valid {
		for _, b := range data[len(data)-padding:] {
			valid = valid && int(b) == padding-1
		}
	}
	if !valid {
		return 0, nil, errBadDecrypt
	}
	data = data[:len(data)-padding]
	content, mac := data[:len(data)-sha1.Size], data[len(data)-sha1.Size:]
	if !hmac.Equal(mac, r.sum(contentType, content)) {
		return 0, nil, errBadDecrypt
	}
	return contentType, content, nil
}
