package proxy

import (
	"context"
	"crypto/hkdf"
	"crypto/md5"
	"crypto/sha1"
	"fmt"
	"io"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy/shared"
)

// cipherMethod is how a Shadowsocks method encrypts.
type cipherMethod struct {
	kind     aeadKind
	keyBytes int // also the length of salts
}

var shadowsocksCiphers = map[string]cipherMethod{
	"aes-128-gcm":            {aesGCM, 16},
	"aes-256-gcm":            {aesGCM, 32},
	"chacha20-ietf-poly1305": {chaCha20Poly1305, 32},
}

const maxShadowsocksPayload = 0x3fff

func (d *dialer) dialShadowsocks(ctx context.Context, config *shared.Shadowsocks, target Target) (*connection, error) {
	if err := target.validate("SS", maxDomainBytes); err != nil {
		return nil, err
	}
	socket, err := d.connect(ctx, config.Host, config.Port, false)
	if err != nil {
		return nil, err
	}
	return negotiate(socket, func() (httpx.DuplexStream, error) { return d.startShadowsocks(socket, config, target) })
}

func (d *dialer) startShadowsocks(socket platform.DialedSocket, config *shared.Shadowsocks, target Target) (httpx.DuplexStream, error) {
	method := shadowsocksCiphers[config.Method]
	masterKey := evpBytesToKey(shared.UTF8Bytes(config.Password), method.keyBytes)
	salt, err := d.randomBytes(method.keyBytes)
	if err != nil {
		return nil, err
	}
	send, err := shadowsocksSequence(method, masterKey, salt)
	if err != nil {
		return nil, err
	}
	address, err := buildShadowsocksAddress(target)
	if err != nil {
		return nil, err
	}
	if _, err := socket.Write(send.sealFrame(salt, address)); err != nil {
		return nil, err
	}

	replies := &frameReader{exactReader: newExactReader(socket, "SS")}
	first := func() ([]byte, error) {
		salt, err := replies.read(method.keyBytes)
		if err != nil {
			return nil, err
		}
		if replies.aeadSequence, err = shadowsocksSequence(method, masterKey, salt); err != nil {
			return nil, err
		}
		return replies.readShadowsocksFrame()
	}
	return replies.startStream(socket, &send, maxShadowsocksPayload, first, replies.readShadowsocksFrame), nil
}

func (r *frameReader) readShadowsocksFrame() ([]byte, error) {
	length, err := r.readLength()
	if err != nil {
		return nil, err
	}
	if length == 0 || length > maxShadowsocksPayload {
		return nil, handshakeError(fmt.Sprintf("SS: bad payload length %d", length))
	}
	return r.readSealed(length)
}

func shadowsocksSequence(method cipherMethod, masterKey, salt []byte) (aeadSequence, error) {
	subkey, err := hkdf.Key(sha1.New, masterKey, salt, "ss-subkey", method.keyBytes)
	if err != nil {
		return aeadSequence{}, err
	}
	return aeadSequence{aead: newAEAD(method.kind, subkey)}, nil
}

// evpBytesToKey is the key derivation of OpenSSL with MD5, one iteration and no
// salt.
func evpBytesToKey(password []byte, keyBytes int) []byte {
	var key, block []byte
	for len(key) < keyBytes {
		digest := md5.Sum(append(block, password...))
		block = digest[:]
		key = append(key, block...)
	}
	return key[:keyBytes]
}

func buildShadowsocksAddress(target Target) ([]byte, error) {
	return target.appendSOCKSAddress(nil, "SS")
}

type quotaExceededError struct{}

func (quotaExceededError) ErrorName() string { return "QuotaExceededError" }
func (quotaExceededError) Error() string     { return "The requested length exceeds 65,536 bytes" }

func (d *dialer) randomBytes(n int) ([]byte, error) {
	if n > 65536 {
		return nil, quotaExceededError{}
	}
	data := make([]byte, n)
	_, err := io.ReadFull(d.rand, data)
	return data, err
}
