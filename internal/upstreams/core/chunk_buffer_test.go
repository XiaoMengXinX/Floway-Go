package core

import (
	"bytes"
	"io"
	"testing"
)

func BenchmarkChunkBuffer(b *testing.B) {
	for _, tc := range []struct {
		name string
		size int
	}{
		{"empty", 0},
		{"small", 726},
		{"block", chunkBlockBytes},
		{"large", 8 * chunkBlockBytes},
	} {
		b.Run(tc.name, func(b *testing.B) {
			data := make([]byte, tc.size)
			var source bytes.Reader
			b.ReportAllocs()
			b.SetBytes(int64(tc.size))
			for b.Loop() {
				source.Reset(data)
				var buffer chunkBuffer
				for {
					_, err := buffer.read(&source)
					if err == io.EOF {
						break
					}
					if err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}

type chunkSource struct {
	size  int
	value byte
	err   error
}

func (s chunkSource) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = s.value
	}
	return min(len(p), s.size), s.err
}

func TestChunkBufferRetainedReads(t *testing.T) {
	var buffer chunkBuffer
	reads := []chunkSource{
		{0, 'a', nil},
		{chunkBlockBytes - chunkMinBytes, 'b', nil},
		{chunkBlockBytes, 'c', nil},
		{chunkBlockBytes, 'd', nil},
		{chunkBlockBytes - chunkMinBytes + 1, 'e', nil},
		{chunkBlockBytes, 'f', nil},
		{3, 'g', io.ErrUnexpectedEOF},
	}
	want := []int{0, chunkBlockBytes - chunkMinBytes, chunkMinBytes, chunkBlockBytes, chunkBlockBytes - chunkMinBytes + 1, chunkBlockBytes, 3}
	var retained [][]byte
	for i, source := range reads {
		chunk, err := buffer.read(source)
		if err != source.err || len(chunk) != want[i] || cap(chunk) != len(chunk) {
			t.Fatalf("read %d: len=%d cap=%d err=%v", i, len(chunk), cap(chunk), err)
		}
		retained = append(retained, chunk)
	}
	var next chunkBuffer
	if chunk, err := next.read(chunkSource{4, 'h', io.EOF}); string(chunk) != "hhhh" || err != io.EOF {
		t.Fatalf("final read: %q, %v", chunk, err)
	}
	for i, chunk := range retained {
		if !bytes.Equal(chunk, bytes.Repeat([]byte{reads[i].value}, want[i])) {
			t.Errorf("chunk %d changed after subsequent reads", i)
		}
	}
}
