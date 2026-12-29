package server

import (
	"io"

	"github.com/andybalholm/brotli"
)

const (
	brotliStaticQuality = 5
	maxBrotliSizeHint   = 1<<32 - 1
)

type staticBrotliOptions struct {
	quality  int
	sizeHint *uint32
}

func brotliOptions(size int64) staticBrotliOptions {
	opts := staticBrotliOptions{quality: brotliStaticQuality}
	if size <= maxBrotliSizeHint {
		hint := uint32(size)
		opts.sizeHint = &hint
	}
	return opts
}

func newStaticBrotliEncoder(dst io.Writer, size int64) *brotli.Writer {
	// WriterOptions exposes quality but has no size hint.
	return brotli.NewWriterLevel(dst, brotliOptions(size).quality)
}
