package polyhash

import (
	"encoding/binary"
	"math/big"
	"math/bits"
)

// element is an integer modulo p = 2^130 - 5 in limbs of 44, 44 and 42 bits.
// Between operations the limbs may be slightly wider than that; canonical
// reduces fully.
type element [3]uint64

const (
	mask44 = 1<<44 - 1
	mask42 = 1<<42 - 1
)

var (
	prime         = new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 130), big.NewInt(5))
	primeMinusOne = new(big.Int).Sub(prime, big.NewInt(1))
)

// mulAdd returns a*b + sum, where the limbs of sum are below 2^63.
func mulAdd(a, b, sum element) element {
	// Limb 3 has weight 2^132 = 4 * 2^130, which is congruent to 20.
	b1, b2 := b[1]*20, b[2]*20
	hi0, lo0 := dot(a[0], b[0], a[1], b2, a[2], b1, sum[0])
	hi1, lo1 := dot(a[0], b[1], a[1], b[0], a[2], b2, sum[1])
	hi2, lo2 := dot(a[0], b[2], a[1], b[1], a[2], b[0], sum[2])

	var r element
	var carry uint64
	r[0] = lo0 & mask44
	lo1, carry = bits.Add64(lo1, hi0<<20|lo0>>44, 0)
	hi1 += carry
	r[1] = lo1 & mask44
	lo2, carry = bits.Add64(lo2, hi1<<20|lo1>>44, 0)
	hi2 += carry
	r[2] = lo2 & mask42
	r[0] += (hi2<<22 | lo2>>42) * 5
	r[1] += r[0] >> 44
	r[0] &= mask44
	return r
}

// dot returns a*b + c*d + e*f + sum in 128 bits.
func dot(a, b, c, d, e, f, sum uint64) (hi, lo uint64) {
	hi, lo = bits.Mul64(a, b)
	for _, pair := range [2][2]uint64{{c, d}, {e, f}} {
		h, l := bits.Mul64(pair[0], pair[1])
		var carry uint64
		lo, carry = bits.Add64(lo, l, 0)
		hi, _ = bits.Add64(hi, h, carry)
	}
	lo, carry := bits.Add64(lo, sum, 0)
	return hi + carry, lo
}

func mul(a, b element) element { return mulAdd(a, b, element{}) }

// canonical returns the representative below p.
func (e element) canonical() element {
	for range 2 {
		e[1] += e[0] >> 44
		e[0] &= mask44
		e[2] += e[1] >> 44
		e[1] &= mask44
		e[0] += e[2] >> 42 * 5
		e[2] &= mask42
	}
	e[1] += e[0] >> 44
	e[0] &= mask44
	if e[0] >= mask44-4 && e[1] == mask44 && e[2] == mask42 {
		return element{e[0] - (mask44 - 4)}
	}
	return e
}

// bytes returns a canonical element as 17 big-endian bytes.
func (e element) bytes() (out [17]byte) {
	out[0] = byte(e[2] >> 40)
	binary.BigEndian.PutUint64(out[1:], e[1]>>20|e[2]<<24)
	binary.BigEndian.PutUint64(out[9:], e[0]|e[1]<<44)
	return out
}

// elementFromInt converts an integer in [0, p).
func elementFromInt(i *big.Int) element {
	var data [17]byte
	i.FillBytes(data[:])
	mid, low := binary.BigEndian.Uint64(data[1:]), binary.BigEndian.Uint64(data[9:])
	return element{low & mask44, (low>>44 | mid<<20) & mask44, mid>>24 | uint64(data[0])<<40}
}
