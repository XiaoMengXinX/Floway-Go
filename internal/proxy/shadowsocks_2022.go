package proxy

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"slices"
	"strconv"

	"lukechampine.com/blake3"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy/shared"
)

var shadowsocks2022Ciphers = map[string]cipherMethod{
	"2022-blake3-aes-128-gcm":       {aesGCM, 16},
	"2022-blake3-aes-256-gcm":       {aesGCM, 32},
	"2022-blake3-chacha20-poly1305": {chaCha20Poly1305, 32},
}

const (
	maxShadowsocks2022Payload = 0xffff

	subkeyContext      = "shadowsocks 2022 session subkey"
	requestHeaderType  = 0
	responseHeaderType = 1
	paddingBytes       = 16
	maxClockSkew       = 30 // seconds
)

func (d *dialer) dialShadowsocks2022(ctx context.Context, config *shared.Shadowsocks2022, target Target) (*connection, error) {
	if err := target.validate("SS2022", maxDomainBytes); err != nil {
		return nil, err
	}
	method, known := shadowsocks2022Ciphers[config.Method]
	key, err := shared.DecodeBase64(config.PasswordBase64)
	if err != nil {
		return nil, newDialError(StageConfig, "SS2022: invalid base64 in PSK", err)
	}
	expected := "undefined"
	if known {
		expected = strconv.Itoa(method.keyBytes)
	}
	if !known || len(key) != method.keyBytes {
		return nil, newDialError(StageConfig, fmt.Sprintf("SS2022: PSK is %d bytes, expected %s", len(key), expected), nil)
	}
	socket, err := d.connect(ctx, config.Host, config.Port, false)
	if err != nil {
		return nil, err
	}
	return negotiate(socket, func() (httpx.DuplexStream, error) {
		return d.startShadowsocks2022(socket, method, key, target)
	})
}

func (d *dialer) startShadowsocks2022(socket platform.DialedSocket, method cipherMethod, key []byte, target Target) (httpx.DuplexStream, error) {
	salt, err := d.randomBytes(method.keyBytes)
	if err != nil {
		return nil, err
	}
	address, err := d.buildShadowsocks2022Header(target)
	if err != nil {
		return nil, err
	}
	send := shadowsocks2022Sequence(method, key, salt)
	header := binary.BigEndian.AppendUint64([]byte{requestHeaderType}, uint64(d.now().Unix()))
	header = binary.BigEndian.AppendUint16(header, uint16(len(address)))
	if _, err := socket.Write(send.seal(send.seal(slices.Clone(salt), header), address)); err != nil {
		return nil, err
	}

	replies := &frameReader{exactReader: newExactReader(socket, "SS2022")}
	first := func() ([]byte, error) {
		return d.readShadowsocks2022Response(replies, method, key, salt)
	}
	return replies.startStream(socket, &send, maxShadowsocks2022Payload, first, replies.readShadowsocks2022Frame), nil
}

func validateShadowsocks2022ResponseHeader(header []byte, d *dialer, requestSalt []byte) error {
	if header[0] != responseHeaderType {
		return handshakeError(fmt.Sprintf("SS2022: bad response type %d", header[0]))
	}
	if skew, ok := clockSkew(uint64(d.now().Unix()), binary.BigEndian.Uint64(header[1:])); !ok {
		return handshakeError("SS2022: response timestamp skew " + skew + "s outside ±" + strconv.Itoa(maxClockSkew) + "s window")
	}
	if !bytes.Equal(header[9:9+len(requestSalt)], requestSalt) {
		return handshakeError("SS2022: salt-echo mismatch")
	}
	return nil
}

// buildShadowsocks2022Header returns the variable part of the request header.
// The payload that it may have is left to the frames that follow.
func (d *dialer) buildShadowsocks2022Header(target Target) ([]byte, error) {
	header, err := target.appendSOCKSAddress(nil, "SS2022")
	if err != nil {
		return nil, err
	}
	padding, err := d.randomBytes(paddingBytes)
	if err != nil {
		return nil, err
	}
	return append(append(header, 0, paddingBytes), padding...), nil
}

// readShadowsocks2022Response reads the response header with its payload, which
// may be empty.
func (d *dialer) readShadowsocks2022Response(r *frameReader, method cipherMethod, key, requestSalt []byte) ([]byte, error) {
	salt, err := r.read(method.keyBytes)
	if err != nil {
		return nil, err
	}
	r.aeadSequence = shadowsocks2022Sequence(method, key, salt)
	header, err := r.readSealed(1 + 8 + len(requestSalt) + 2)
	if err != nil {
		return nil, err
	}
	if err := validateShadowsocks2022ResponseHeader(header, d, requestSalt); err != nil {
		return nil, err
	}
	return r.readSealed(int(binary.BigEndian.Uint16(header[9+len(requestSalt):])))
}

// clockSkew returns now minus timestamp in decimal, and whether it is tolerable.
func clockSkew(now, timestamp uint64) (skew string, ok bool) {
	if timestamp > now {
		return "-" + strconv.FormatUint(timestamp-now, 10), timestamp-now <= maxClockSkew
	}
	return strconv.FormatUint(now-timestamp, 10), now-timestamp <= maxClockSkew
}

func (r *frameReader) readShadowsocks2022Frame() ([]byte, error) {
	length, err := r.readLength()
	if err != nil {
		return nil, err
	}
	if length == 0 {
		return nil, handshakeError("SS2022: zero-length payload")
	}
	return r.readSealed(length)
}

func shadowsocks2022Sequence(method cipherMethod, key, salt []byte) aeadSequence {
	subkey := make([]byte, method.keyBytes)
	blake3.DeriveKey(subkey, subkeyContext, slices.Concat(key, salt))
	return aeadSequence{aead: newAEAD(method.kind, subkey)}
}
