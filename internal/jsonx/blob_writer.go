package jsonx

import (
	"context"
	"io"
)

// BlobWriter streams one upload. The caller must finish or abort it.
type BlobWriter struct {
	FileKey   string
	pipe      *io.PipeWriter
	cancel    context.CancelCauseFunc
	done      chan struct{}
	uploadErr error
}

// OpenBlobWriter starts PutStream immediately. Each write waits for the reader.
func OpenBlobWriter(ctx context.Context, store interface {
	PutStream(context.Context, string, io.Reader) error
}, key string) *BlobWriter {
	ctx, cancel := context.WithCancelCause(ctx)
	reader, pipe := io.Pipe()
	w := &BlobWriter{FileKey: key, pipe: pipe, cancel: cancel, done: make(chan struct{})}
	stop := context.AfterFunc(ctx, func() { pipe.CloseWithError(context.Cause(ctx)) })
	go func() {
		w.uploadErr = store.PutStream(ctx, key, reader)
		reader.CloseWithError(w.uploadErr)
		stop()
		cancel(nil)
		close(w.done)
	}()
	return w
}

func (w *BlobWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	n, err := w.pipe.Write(p)
	if err != nil {
		err = w.wait(err)
	}
	return n, err
}

func (w *BlobWriter) wait(err error) error {
	<-w.done
	if w.uploadErr != nil {
		return w.uploadErr
	}
	return err
}

// Finish signals EOF and returns the upload result.
func (w *BlobWriter) Finish() error { return w.wait(w.pipe.Close()) }

// Abort interrupts the stream and waits for PutStream to return.
func (w *BlobWriter) Abort(reason error) {
	w.cancel(reason)
	w.pipe.CloseWithError(reason)
	<-w.done
}
