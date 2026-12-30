package httpx

import (
	"bytes"
	"encoding/hex"
	"errors"
	"io"
	"testing"
)

func TestGzipBufferedTrailer(t *testing.T) {
	data, err := hex.DecodeString("1f8b0800000000000003cb48cdc9c9070086a6103605000000")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name            string
		length, corrupt int
	}{
		{"CRC", len(data), 17},
		{"CRC before size", len(data) - 4, 17},
		{"size", len(data), 21},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := bytes.Clone(data[:tc.length])
			input[tc.corrupt] ^= 1
			r := NewGzipReader(io.NopCloser(bytes.NewReader(input)))
			defer r.Close()
			n, err := r.Read(make([]byte, 32))
			var failure *FetchError
			if n != 0 || !errors.As(err, &failure) || failure.Code != "Z_DATA_ERROR" {
				t.Fatalf("first read returned %d bytes, %v", n, err)
			}
		})
	}
}

func TestGzipPublishesMemberBeforeReadingNext(t *testing.T) {
	data, err := hex.DecodeString("1f8b0800000000000003cb48cdc9c9070086a6103605000000")
	if err != nil {
		t.Fatal(err)
	}
	next := bytes.NewReader(data)
	r, err := fetchContentDecoders.find("gzip").Decode(io.NopCloser(io.MultiReader(bytes.NewReader(data), next)))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	p := make([]byte, 32)
	n, err := r.Read(p)
	if err != nil || string(p[:n]) != "hello" || next.Len() != len(data) {
		t.Fatalf("first read = %q, %v, bytes consumed from next member = %d", p[:n], err, len(data)-next.Len())
	}
	if rest, err := io.ReadAll(r); err != nil || string(rest) != "hello" {
		t.Fatalf("remaining data = %q, %v", rest, err)
	}
}
