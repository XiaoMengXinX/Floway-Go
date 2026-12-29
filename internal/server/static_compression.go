package server

import (
	"bytes"
	"context"
	"io"
	"io/fs"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

func toCompactBytes(buffer []byte, backingSize int) []byte {
	if len(buffer) == backingSize {
		return buffer
	}
	data := make([]byte, len(buffer))
	copy(data, buffer)
	return data
}

func newStaticEncoder(dst io.Writer, size int64, encoding string) io.WriteCloser {
	if encoding == "br" {
		return newStaticBrotliEncoder(dst, size)
	}
	return newStaticGzipEncoder(dst)
}

func compressBuffer(raw []byte, encoding string) ([]byte, error) {
	if encoding == "gzip" {
		data := platform.GzipBytes(raw)
		return toCompactBytes(data, cap(data)), nil
	}
	var buf bytes.Buffer
	enc := newStaticBrotliEncoder(&buf, int64(len(raw)))
	if _, err := enc.Write(raw); err != nil {
		enc.Close()
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return toCompactBytes(buf.Bytes(), buf.Cap()), nil
}

type compressedFileReader struct {
	*io.PipeReader
	ctx         context.Context
	closeSource func()
}

func (r *compressedFileReader) Read(p []byte) (int, error) {
	// AfterFunc interrupts a blocked read, but may not have run yet when
	// cancellation precedes the first read.
	if err := context.Cause(r.ctx); err != nil {
		return 0, err
	}
	return r.PipeReader.Read(p)
}

func (r *compressedFileReader) Close() error {
	r.closeSource()
	return r.PipeReader.Close()
}

type lazyFileReader struct {
	assetSource
	path string
	file fs.File
}

func (r *lazyFileReader) Read(p []byte) (int, error) {
	if r.file == nil {
		f, err := r.open(r.path)
		if err != nil {
			return 0, fileError(err)
		}
		r.file = f
	}
	n, err := r.file.Read(p)
	if err != nil && err != io.EOF {
		return n, fileError(err)
	}
	return n, err
}

func (r *lazyFileReader) Close() error {
	if r.file != nil {
		return r.file.Close()
	}
	return nil
}

func createCompressedFileStream(ctx context.Context, path string, size int64, encoding string) (io.ReadCloser, error) {
	return assetSource{}.compressedStream(ctx, path, size, encoding)
}

func (s assetSource) compressedStream(ctx context.Context, path string, size int64, encoding string) (io.ReadCloser, error) {
	reader, writer := io.Pipe()
	var file fs.File
	var fileMu sync.Mutex
	var closed bool
	closeSource := func() {
		fileMu.Lock()
		defer fileMu.Unlock()
		closed = true
		if file != nil {
			file.Close()
			file = nil
		}
	}
	stop := context.AfterFunc(ctx, func() {
		writer.CloseWithError(context.Cause(ctx))
		closeSource()
	})
	go func() {
		defer stop()
		defer closeSource()
		f, err := s.open(path)
		if err != nil {
			writer.CloseWithError(fileError(err))
			return
		}
		fileMu.Lock()
		if closed {
			fileMu.Unlock()
			f.Close()
			writer.Close()
			return
		}
		file = f
		fileMu.Unlock()
		enc := newStaticEncoder(writer, size, encoding)
		if _, err := io.Copy(enc, f); err != nil {
			// Discard any buffered output and preserve the copy error.
			writer.CloseWithError(fileError(err))
			enc.Close()
			return
		}
		writer.CloseWithError(enc.Close())
	}()
	return &compressedFileReader{reader, ctx, closeSource}, nil
}
