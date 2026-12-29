package server

import (
	"compress/gzip"
	"io"
)

func newStaticGzipEncoder(dst io.Writer) *gzip.Writer {
	w := gzip.NewWriter(dst)
	w.OS = 19 // Match the reference gzip header.
	return w
}
