package proxy

import (
	"crypto/cipher"
	"encoding/binary"
	"errors"
)

const (
	recordChangeCipherSpec byte = 20
	recordAlert            byte = 21
	recordHandshake        byte = 22
	recordApplicationData  byte = 23

	recordHeaderBytes = 5
	maxRecordBytes    = recordHeaderBytes + 0xffff
	// maxRecordContent is the most data that is sent in one record.
	maxRecordContent = 16380
)

func appendRecordHeader(dst []byte, contentType byte, length int) []byte {
	return append(dst, contentType, versionTLS12>>8, versionTLS12&0xff, byte(length>>8), byte(length))
}

// recordCipher protects the records of one direction.
type recordCipher interface {
	// seal returns a complete record.
	seal(contentType byte, content []byte) []byte
	// open decrypts payload, whose memory it may use for the result.
	open(contentType byte, payload []byte) (byte, []byte, error)
}

// plainRecords is used until keys have been negotiated.
type plainRecords struct{}

func (plainRecords) seal(contentType byte, content []byte) []byte {
	return append(appendRecordHeader(nil, contentType, len(content)), content...)
}

func (plainRecords) open(contentType byte, payload []byte) (byte, []byte, error) {
	return contentType, payload, nil
}

// errBadDecrypt is how WebCrypto reports a record that was tampered with.
var errBadDecrypt = operationError("ERR_OSSL_BAD_DECRYPT", "error:1C800064:Provider routines::bad decrypt")

// sequenceNonce combines a nonce with the number of a record.
func sequenceNonce(iv []byte, sequence uint64) []byte {
	nonce := append([]byte{}, iv...)
	tail := nonce[len(nonce)-8:]
	binary.BigEndian.PutUint64(tail, binary.BigEndian.Uint64(tail)^sequence)
	return nonce
}

// tls13Records implements RFC 8446, section 5.2.
type tls13Records struct {
	aead     cipher.AEAD
	iv       []byte
	sequence uint64
}

func (r *tls13Records) nonce() []byte {
	nonce := sequenceNonce(r.iv, r.sequence)
	r.sequence++
	return nonce
}

func (r *tls13Records) seal(contentType byte, content []byte) []byte {
	length := len(content) + 1 + r.aead.Overhead()
	record := appendRecordHeader(make([]byte, 0, recordHeaderBytes+length), recordApplicationData, length)
	header := record
	record = append(append(record, content...), contentType)
	return r.aead.Seal(header, r.nonce(), record[recordHeaderBytes:], header)
}

func (r *tls13Records) open(contentType byte, payload []byte) (byte, []byte, error) {
	if contentType != recordApplicationData {
		return contentType, payload, nil
	}
	header := appendRecordHeader(nil, contentType, len(payload))
	content, err := r.aead.Open(payload[:0], r.nonce(), payload, header)
	if err != nil {
		return 0, nil, errBadDecrypt
	}
	for i := len(content) - 1; i >= 0; i-- {
		if content[i] != 0 {
			return content[i], content[:i], nil
		}
	}
	return 0, nil, errors.New("TLS record has no content type")
}
