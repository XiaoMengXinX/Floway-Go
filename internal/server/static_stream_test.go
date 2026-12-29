package server

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
)

func TestStaticStreamBackpressure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "asset.js")
	raw := make([]byte, readChunkSize)
	if err := os.WriteFile(path, raw, 0644); err != nil {
		t.Fatal(err)
	}
	for _, encoding := range []string{"br", "gzip"} {
		t.Run(encoding, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancelCause(t.Context())
				defer cancel(nil)
				stream, err := createCompressedFileStream(ctx, path, int64(len(raw)), encoding)
				if err != nil {
					t.Fatal(err)
				}
				defer stream.Close()
				// Leave the encoder blocked on its first pipe write.
				synctest.Wait()
				cause := errors.New("client disconnected")
				cancel(cause)
				synctest.Wait()
				if _, err := stream.Read(make([]byte, 1)); !errors.Is(err, cause) {
					t.Fatalf("read after cancellation: %v", err)
				}
			})
		})
	}
}
