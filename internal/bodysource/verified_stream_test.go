package bodysource

import (
	"io"
	"strings"
	"testing"
)

type countedSource struct {
	io.Reader
	closed int
}

func (s *countedSource) Close() error { s.closed++; return nil }
func TestVerifiedBlobOverflowClosesSource(t *testing.T) {
	src := &countedSource{Reader: strings.NewReader("abc")}
	r := VerifyBlobStream(src, BlobIdentity{FileKey: "k", ByteLength: 2})
	if _, err := io.ReadAll(r); err == nil || src.closed != 1 {
		t.Fatal(err, src.closed)
	}
	r.Close()
	if src.closed != 1 {
		t.Fatal(src.closed)
	}
}
