package proxy

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/binary"
	"fmt"

	"golang.org/x/crypto/cryptobyte"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// xrayVersion is the client version that servers check against their limits.
var xrayVersion = [3]int{25, 4, 30}

// Where a ClientHello message has its session id.
const (
	sessionIDOffset = 39
	sessionIDBytes  = 32
)

// realityHello is a ClientHello and the secrets behind it.
type realityHello struct {
	message  []byte
	random   []byte
	keyShare *ecdh.PrivateKey
	authKey  []byte // shared with the server
}

// newREALITYHello builds a ClientHello whose session id proves to the owner of
// serverKey that the client knows shortID.
func (d *dialer) newREALITYHello(serverName string, serverKey *ecdh.PublicKey, shortID []byte) (*realityHello, error) {
	sessionID, err := buildREALITYSessionID(xrayVersion, d.now().Unix(), shortID)
	if err != nil {
		return nil, err
	}
	hello := &realityHello{}
	if hello.random, err = d.randomBytes(32); err != nil {
		return nil, err
	}
	if hello.keyShare, err = d.newKeyShare(); err != nil {
		return nil, err
	}
	if hello.message, err = buildClientHello(hello.random, sessionID, hello.keyShare.PublicKey(), serverName); err != nil {
		return nil, err
	}
	sharedSecret, err := hello.keyShare.ECDH(serverKey)
	if err != nil {
		return nil, newDialError(StageConfig, "REALITY: pbk failed X25519 derive — public key is invalid or off-curve", errDeriveFailed)
	}
	if hello.authKey, err = hkdf.Key(sha256.New, sharedSecret, hello.random[:20], "REALITY", 32); err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(hello.authKey)
	if err != nil {
		return nil, err
	}
	sealer, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	sealed := sealer.Seal(nil, hello.random[20:], sessionID[:16], buildREALITYAdditionalData(hello.message))
	copy(hello.message[sessionIDOffset:], sealed)
	return hello, nil
}

// errDeriveFailed is how WebCrypto reports an all-zero shared secret.
var errDeriveFailed = operationError("ERR_OSSL_FAILED_DURING_DERIVATION", "error:1C8000A4:Provider routines::failed during derivation")

func operationError(code, message string) error {
	return &httpx.SystemError{
		Name: "OperationError", Message: "The operation failed for an operation-specific reason",
		Cause: &httpx.SystemError{Name: "Error", Code: code, Message: message},
	}
}

// buildREALITYSessionID returns the plaintext, whose second half is zero to make
// room for the tag.
func buildREALITYSessionID(version [3]int, unixSeconds int64, shortID []byte) ([]byte, error) {
	if len(shortID) != maxShortIDBytes {
		return nil, fmt.Errorf("REALITY: shortId must be %d bytes, got %d", maxShortIDBytes, len(shortID))
	}
	id := make([]byte, sessionIDBytes)
	for i, part := range version {
		id[i] = byte(part)
	}
	binary.BigEndian.PutUint32(id[4:], uint32(unixSeconds))
	copy(id[8:], shortID)
	return id, nil
}

// buildREALITYAdditionalData returns message without its session id.
func buildREALITYAdditionalData(message []byte) []byte {
	data := append([]byte{}, message...)
	clear(data[min(len(data), sessionIDOffset):min(len(data), sessionIDOffset+sessionIDBytes)])
	return data
}

// offeredSuites are in the order of preference.
var offeredSuites = []uint16{
	0x1303, 0x1302, 0x1301, 0xcca8, 0xcca9, 0xc02f, 0xc02b, 0x009c, 0xc030, 0xc02c, 0xc013, 0xc009,
}

var offeredSignatureSchemes = []uint16{0x0403, 0x0503, 0x0804, 0x0401, 0x0501, 0x0601}

const (
	extensionServerName          = 0x0000
	extensionSupportedGroups     = 0x000a
	extensionSignatureAlgorithms = 0x000d
	extensionSessionTicket       = 0x0023
	extensionSupportedVersions   = 0x002b
	extensionPSKModes            = 0x002d
	extensionKeyShare            = 0x0033
	extensionRenegotiationInfo   = 0xff01

	versionTLS12 = 0x0303
	versionTLS13 = 0x0304
	groupX25519  = 0x001d
)

// latin1Bytes encodes each character as one byte, the representation used for
// server names. Characters outside Latin-1 cannot be encoded.
func latin1Bytes(text string) ([]byte, error) {
	bytes := make([]byte, 0, len(text))
	for index, unit := range jsonx.UTF16Units(text) {
		if unit > 0xff {
			return nil, fmt.Errorf("Invalid ASCII character at index %d: %s", index, jsonx.FromUTF16([]uint16{unit}))
		}
		bytes = append(bytes, byte(unit))
	}
	return bytes, nil
}

func buildClientHello(random, sessionID []byte, keyShare *ecdh.PublicKey, serverName string) ([]byte, error) {
	name, err := serverNameIndication(serverName)
	if err != nil {
		return nil, err
	}
	serverNameBytes, err := latin1Bytes(name)
	if err != nil {
		return nil, err
	}
	prefixed := func(b *cryptobyte.Builder, data []byte) {
		b.AddUint16LengthPrefixed(func(b *cryptobyte.Builder) { b.AddBytes(data) })
	}
	values := func(b *cryptobyte.Builder, list []uint16) {
		b.AddUint16LengthPrefixed(func(b *cryptobyte.Builder) {
			for _, value := range list {
				b.AddUint16(value)
			}
		})
	}
	return buildMessage(messageClientHello, func(b *cryptobyte.Builder) {
		b.AddUint16(versionTLS12)
		b.AddBytes(random)
		b.AddUint8LengthPrefixed(func(b *cryptobyte.Builder) { b.AddBytes(sessionID) })
		values(b, offeredSuites)
		b.AddBytes([]byte{1, 0}) // compression methods
		b.AddUint16LengthPrefixed(func(b *cryptobyte.Builder) {
			extension := func(id uint16, content func(b *cryptobyte.Builder)) {
				b.AddUint16(id)
				b.AddUint16LengthPrefixed(content)
			}
			extension(extensionRenegotiationInfo, func(b *cryptobyte.Builder) { b.AddUint8(0) })
			if name != "" {
				extension(extensionServerName, func(b *cryptobyte.Builder) {
					b.AddUint16LengthPrefixed(func(b *cryptobyte.Builder) {
						b.AddUint8(0) // host_name
						prefixed(b, serverNameBytes)
					})
				})
			}
			extension(extensionSupportedGroups, func(b *cryptobyte.Builder) { values(b, []uint16{groupX25519}) })
			extension(extensionSessionTicket, func(*cryptobyte.Builder) {})
			extension(extensionSupportedVersions, func(b *cryptobyte.Builder) {
				b.AddUint8LengthPrefixed(func(b *cryptobyte.Builder) {
					b.AddUint16(versionTLS13)
					b.AddUint16(versionTLS12)
				})
			})
			extension(extensionSignatureAlgorithms, func(b *cryptobyte.Builder) { values(b, offeredSignatureSchemes) })
			extension(extensionPSKModes, func(b *cryptobyte.Builder) { b.AddBytes([]byte{2, 0, 1}) })
			extension(extensionKeyShare, func(b *cryptobyte.Builder) {
				b.AddUint16LengthPrefixed(func(b *cryptobyte.Builder) {
					b.AddUint16(groupX25519)
					prefixed(b, keyShare.Bytes())
				})
			})
		})
	})
}
