package platform

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"io"
	"testing"
)

func TestPortableCompression(t *testing.T) {
	for _, data := range [][]byte{nil, bytes.Repeat([]byte("abc123"), 1<<14)} {
		compressed := GzipBytes(data)
		if !bytes.HasPrefix(compressed, []byte{0x1f, 0x8b, 8, 0, 0, 0, 0, 0, 0, 19}) {
			t.Fatalf("unexpected gzip header: %.10x", compressed)
		}
		if got, err := GunzipBytes(compressed); err != nil || !bytes.Equal(got, data) {
			t.Fatalf("gzip round trip: got %d bytes, want %d, err %v", len(got), len(data), err)
		}
		r, err := zlib.NewReader(bytes.NewReader(deflateBytes(data)))
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(r)
		r.Close()
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("deflate round trip: got %d bytes, want %d, err %v", len(got), len(data), err)
		}
	}
}

func TestGzipShortRoundTrip(t *testing.T) {
	for _, pattern := range [][]byte{
		{0xff},
		{0x91, 0x92, 0x93, 0x94, 0x95, 0x96, 0x97, 0x98, 0x99, 0x9a, 0x9b, 0x9c, 0x9d, 0x9e, 0x9f, 0xa0},
		{0, 143, 144, 255},
		[]byte("abcabcabca"),
		[]byte("abcdefghijklmnopqrstuvwxyz"),
	} {
		data := bytes.Repeat(pattern, 33)
		for size := 0; size <= 33; size++ {
			input := data[:size]
			r, err := gzip.NewReader(bytes.NewReader(GzipBytes(input)))
			if err != nil {
				t.Fatalf("gzip header for %x: %v", input, err)
			}
			got, err := io.ReadAll(r)
			r.Close()
			if err != nil || !bytes.Equal(got, input) {
				t.Fatalf("gzip round trip for %x: got %x, err %v", input, got, err)
			}
		}
	}
}
