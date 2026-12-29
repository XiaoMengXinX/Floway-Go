package jsonx

import (
	"context"
	"errors"
	"io"
	"testing"
)

type blobUploadFunc func(context.Context, string, io.Reader) error

func (f blobUploadFunc) PutStream(ctx context.Context, key string, r io.Reader) error {
	return f(ctx, key, r)
}

func TestBlobWriterUploadFailure(t *testing.T) {
	failure := errors.New("R2 boom")
	opened := make(chan string)
	w := OpenBlobWriter(t.Context(), blobUploadFunc(func(_ context.Context, key string, _ io.Reader) error {
		opened <- key
		return failure
	}), "blob")
	if key := <-opened; key != "blob" {
		t.Fatal(key)
	}
	if n, err := w.Write(nil); n != 0 || err != nil {
		t.Fatal(n, err)
	}
	if n, err := w.Write([]byte("x")); n != 0 || err != failure {
		t.Fatal(n, err)
	}
	if err := w.Finish(); err != failure {
		t.Fatal(err)
	}
}

func TestBlobWriterAbort(t *testing.T) {
	reason := errors.New("stopped")
	var received error
	w := OpenBlobWriter(t.Context(), blobUploadFunc(func(_ context.Context, _ string, r io.Reader) error {
		_, received = io.Copy(io.Discard, r)
		return errors.New("store stopped")
	}), "blob")
	w.Abort(reason)
	if received != reason {
		t.Fatal(received)
	}
}
