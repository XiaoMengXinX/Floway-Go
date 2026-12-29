package platform

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"encoding/binary"
	"hash/crc32"
	"math/bits"
	"slices"
)

const gzipOS = 19

// GzipBytes compresses data in a single gzip member.
func GzipBytes(data []byte) []byte {
	// At most 32 bytes keeps distances within four extra bits and all
	// length symbols in the seven-bit range of the fixed tree.
	if len(data) <= 32 {
		return gzipShort(data)
	}
	var out bytes.Buffer
	w := gzip.NewWriter(&out)
	w.OS = gzipOS
	for chunk := range slices.Chunk(data, 64<<10) {
		w.Write(chunk)
	}
	w.Close()
	return out.Bytes()
}

// gzipShort emits one final stored or fixed Huffman block (RFC 1951 §3.2.4–6).
func gzipShort(data []byte) []byte {
	out := make([]byte, 0, 10+(3+len(data)*9+7+7)/8+8)
	out = append(out, 0x1f, 0x8b, 8, 0, 0, 0, 0, 0, 0, gzipOS)
	start := len(out)
	pending, n := 3, 3 // BFINAL=1, BTYPE=01
	put := func(value, width int) {
		pending |= value << n
		n += width
		for n >= 8 {
			out = append(out, byte(pending))
			pending >>= 8
			n -= 8
		}
	}
	code := func(value, width int) {
		put(int(bits.Reverse16(uint16(value)))>>(16-width), width)
	}
	// Extra bits increase by one for each group of four length codes
	// or two distance codes after the first two groups.
	emit := func(value int, bases []int, group, first, width int) {
		k := len(bases) - 1
		for bases[k] > value {
			k--
		}
		code(first+k, width)
		put(value-bases[k], max(0, k/group-1))
	}
	lengths := [...]int{3, 4, 5, 6, 7, 8, 9, 10, 11, 13, 15, 17, 19, 23, 27, 31}
	distances := [...]int{1, 2, 3, 4, 5, 7, 9, 13, 17, 25}
	for i := 0; i < len(data); {
		length, distance := shortMatch(data, i)
		if length >= 3 {
			next, _ := shortMatch(data, i+1)
			if next <= length {
				emit(length, lengths[:], 4, 1, 7)
				emit(distance, distances[:], 2, 0, 5)
				i += length
				continue
			}
		}
		if b := int(data[i]); b < 144 {
			code(0x30+b, 8)
		} else {
			code(0x190+b-144, 9)
		}
		i++
	}
	put(0, 7) // End of block.
	if n > 0 {
		out = append(out, byte(pending))
	}
	// zlib compares the fixed block size with the input plus LEN and NLEN.
	if len(out)-start >= len(data)+4 {
		size := uint16(len(data))
		out = append(out[:start], 1)
		out = binary.LittleEndian.AppendUint16(out, size)
		out = binary.LittleEndian.AppendUint16(out, ^size)
		out = append(out, data...)
	}
	out = binary.LittleEndian.AppendUint32(out, crc32.ChecksumIEEE(data))
	return binary.LittleEndian.AppendUint32(out, uint32(len(data)))
}

func shortMatch(data []byte, i int) (length, distance int) {
	// zlib uses position zero as the end of its match chain.
	for j := i - 1; j > 0; j-- {
		n := 0
		for i+n < len(data) && data[j+n] == data[i+n] {
			n++
		}
		if n > length {
			length, distance = n, i-j
		}
	}
	return
}

func deflateBytes(data []byte) []byte {
	var out bytes.Buffer
	w := zlib.NewWriter(&out)
	w.Write(data)
	w.Close()
	return out.Bytes()
}
