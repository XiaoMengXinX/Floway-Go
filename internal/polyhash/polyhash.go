// Package polyhash implements a keyed polynomial hash whose digests can be
// concatenated: the digest of a followed by b follows from the digests of a and
// b without the original bytes.
//
// The hash of b[0..n) is the sum of b[i]*r^(n-1-i) modulo 2^130 - 5, where r is
// derived from a secret. A [Digest] reveals r and must stay internal; expose
// only [Key.FinalizeHex]. Digests are meaningful only with the key that made
// them, which is not checked.
package polyhash

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"math/big"
	"math/bits"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

const (
	// blockBytes is how much input is absorbed per multiplication. The limb sums
	// of a block, below 1024 * 2^8 * 2^44, fit into 64 bits.
	blockBytes = 1024

	maxByteLength = 1<<53 - 1

	multiplierTag = "floway:poly130:r:v1"
	finalizeTag   = "floway:poly130:f:v1"
)

// Key is an immutable hash key, safe for concurrent use.
type Key struct {
	powers     [blockBytes + 1]element // r^k
	pow2Powers [53]element             // r^(2^k), one per bit of a byte length
	finalize   [sha256.Size]byte
}

// DeriveKey derives a key from a non-empty secret, separated by domain.
func DeriveKey(secret []byte, domain string) (*Key, error) {
	if len(secret) == 0 {
		return nil, jsonx.RangeErrorf("PolyHash secret must not be empty")
	}
	domain = jsonx.ToWellFormed(domain)
	seed := deriveSubkey(multiplierTag, domain, secret)
	r := new(big.Int).SetBytes(seed[:])
	r.Mod(r, primeMinusOne).Add(r, big.NewInt(1))

	key := &Key{finalize: deriveSubkey(finalizeTag, domain, secret)}
	key.powers[0] = element{1}
	key.powers[1] = elementFromInt(r)
	for k := 2; k < len(key.powers); k++ {
		key.powers[k] = mul(key.powers[k-1], key.powers[1]).canonical()
	}
	key.pow2Powers[0] = key.powers[1]
	for k := 1; k < len(key.pow2Powers); k++ {
		key.pow2Powers[k] = mul(key.pow2Powers[k-1], key.pow2Powers[k-1]).canonical()
	}
	return key, nil
}

func deriveSubkey(tag, domain string, secret []byte) [sha256.Size]byte {
	message := []byte(tag)
	message = binary.BigEndian.AppendUint32(message, uint32(len(domain)))
	message = append(message, domain...)
	message = binary.BigEndian.AppendUint32(message, uint32(len(secret)))
	message = append(message, secret...)
	return sha256.Sum256(message)
}

// power returns r^n.
func (k *Key) power(n int64) element {
	if n <= blockBytes {
		return k.powers[n]
	}
	result := element{1}
	for rest := uint64(n); rest != 0; rest &= rest - 1 {
		result = mul(result, k.pow2Powers[bits.TrailingZeros64(rest)])
	}
	return result
}

// Digest is the hash and length of a byte sequence. The zero value is that of
// the empty sequence. Digests are comparable with ==.
type Digest struct {
	hash       element // canonical
	byteLength int64
}

// NewDigest builds a digest from its parts, which must be consistent. A nil
// hash is a TypeError.
func NewDigest(hash *big.Int, byteLength int64) (Digest, error) {
	switch {
	case hash == nil:
		return Digest{}, jsonx.TypeErrorf("PolyHashDigest.hash must be a bigint")
	case hash.Sign() < 0 || hash.Cmp(prime) >= 0:
		return Digest{}, jsonx.RangeErrorf("PolyHashDigest.hash must be in [0, 2^130 - 6]")
	case byteLength < 0 || byteLength > maxByteLength:
		return Digest{}, jsonx.RangeErrorf("PolyHashDigest.byteLength must be a non-negative safe integer")
	case byteLength == 0 && hash.Sign() != 0:
		return Digest{}, jsonx.RangeErrorf("PolyHashDigest with byteLength 0 must have hash 0n")
	}
	return Digest{elementFromInt(hash), byteLength}, nil
}

// ParseDigestHex is the inverse of [Digest.HashHex], given the length as well.
func ParseDigestHex(text string, byteLength int64) (Digest, error) {
	if len(text) == 0 || len(text) > 33 || strings.Trim(text, "0123456789abcdef") != "" {
		return Digest{}, jsonx.RangeErrorf("PolyHash digest hex must be 1 to 33 lowercase hex characters")
	}
	hash, _ := new(big.Int).SetString(text, 16)
	return NewDigest(hash, byteLength)
}

// Hash returns the hash value.
func (d Digest) Hash() *big.Int {
	data := d.hash.bytes()
	return new(big.Int).SetBytes(data[:])
}

// ByteLength returns the number of bytes hashed.
func (d Digest) ByteLength() int64 { return d.byteLength }

// HashHex returns the hash value, without the length, as lowercase hex without
// leading zeros.
func (d Digest) HashHex() string { return d.Hash().Text(16) }

// HashBytes returns the digest of data.
func (k *Key) HashBytes(data []byte) Digest {
	return Digest{absorb(k, element{}, data).canonical(), int64(len(data))}
}

// HashString returns the digest of text as UTF-8, with every lone surrogate
// replaced by U+FFFD.
func (k *Key) HashString(text string) Digest {
	return Digest{absorb(k, element{}, jsonx.ToWellFormed(text)).canonical(), int64(len(text))}
}

// Combine returns the digest of the concatenation of what left and right are
// digests of.
func (k *Key) Combine(left, right Digest) (Digest, error) {
	if err := checkLength(left.byteLength, right.byteLength); err != nil {
		return Digest{}, err
	}
	hash := mulAdd(left.hash, k.power(right.byteLength), right.hash).canonical()
	return Digest{hash, left.byteLength + right.byteLength}, nil
}

// FinalizeHex returns the publishable form of a digest: an HMAC-SHA-256 over
// its hash and length, as lowercase hex.
func (k *Key) FinalizeHex(d Digest) string {
	hash := d.hash.bytes()
	mac := hmac.New(sha256.New, k.finalize[:])
	mac.Write(binary.BigEndian.AppendUint64(hash[:], uint64(d.byteLength)))
	return hex.EncodeToString(mac.Sum(nil))
}

func checkLength(current, added int64) error {
	if added > maxByteLength-current {
		return jsonx.RangeErrorf("PolyHash byteLength exceeds Number.MAX_SAFE_INTEGER")
	}
	return nil
}

// absorb continues hash with the bytes of data.
func absorb[T string | []byte](k *Key, hash element, data T) element {
	for len(data) > 0 {
		n := min(len(data), blockBytes)
		var s0, s1, s2 uint64
		powers := k.powers[:n]
		for i := range n {
			b, power := uint64(data[i]), &powers[n-1-i]
			s0 += b * power[0]
			s1 += b * power[1]
			s2 += b * power[2]
		}
		hash = mulAdd(hash, k.powers[n], element{s0, s1, s2})
		data = data[n:]
	}
	return hash
}

// Hasher hashes a sequence of writes. It must not be used concurrently. An
// update that fails leaves it unchanged.
type Hasher struct {
	key        *Key
	hash       element
	byteLength int64
}

// NewHasher returns a hasher that continues from initial; pass Digest{} to
// start afresh.
func (k *Key) NewHasher(initial Digest) *Hasher {
	return &Hasher{k, initial.hash, initial.byteLength}
}

// UpdateBytes appends data.
func (h *Hasher) UpdateBytes(data []byte) error { return update(h, data) }

// UpdateString appends text as [Key.HashString] encodes it. A surrogate pair
// split between two calls becomes two replacement characters.
func (h *Hasher) UpdateString(text string) error { return update(h, jsonx.ToWellFormed(text)) }

func update[T string | []byte](h *Hasher, data T) error {
	if err := checkLength(h.byteLength, int64(len(data))); err != nil {
		return err
	}
	h.hash = absorb(h.key, h.hash, data)
	h.byteLength += int64(len(data))
	return nil
}

// UpdateDigest appends the bytes that d is the digest of.
func (h *Hasher) UpdateDigest(d Digest) error {
	combined, err := h.key.Combine(h.Digest(), d)
	if err != nil {
		return err
	}
	h.hash, h.byteLength = combined.hash, combined.byteLength
	return nil
}

// Digest returns the digest so far. The hasher can be used further.
func (h *Hasher) Digest() Digest { return Digest{h.hash.canonical(), h.byteLength} }
