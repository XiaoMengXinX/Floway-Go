// Package bodysource defines the contracts for bytes that a request body is
// read from: bodies that can be opened repeatedly, the error that marks a
// local source failure, and integrity checking of stored blobs.
//
// It is a leaf package so that the JSON, HTTP and platform layers can share
// these types without importing one another.
package bodysource

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"sync"
)

// Replayable is a request body of known length that can be sent more than once.
// Every Open returns an independent stream positioned at the start; the caller
// closes it. ctx bounds the lifetime of the returned stream, not just the call.
type Replayable interface {
	ContentLength() int64
	Open(ctx context.Context) (io.ReadCloser, error)
}

// Error reports that a request body could not be produced locally, as opposed
// to a failure of the connection it was being written to.
type Error struct {
	Message string
	Cause   error
}

func (e *Error) Error() string     { return e.Message }
func (e *Error) Unwrap() error     { return e.Cause }
func (e *Error) ErrorName() string { return "HttpBodySourceError" }

// VerifiedBlobError reports that a stored blob differs from its description.
type VerifiedBlobError struct {
	Message string
}

func (e *VerifiedBlobError) Error() string     { return e.Message }
func (e *VerifiedBlobError) ErrorName() string { return "VerifiedBlobError" }

// BlobIdentity describes the exact content a stored blob must have. SHA256 is
// lowercase hex.
type BlobIdentity struct {
	FileKey    string
	ByteLength int64
	SHA256     string
}

// VerifyBlobStream passes src through while checking it against want. Bytes
// beyond the expected length are never delivered; a short stream or a digest
// mismatch is reported in place of io.EOF. Closing the result closes src and
// may be done concurrently with a Read.
func VerifyBlobStream(src io.ReadCloser, want BlobIdentity) io.ReadCloser {
	return VerifyBlobStreamWithCancel(src, want, nil)
}

// VerifyBlobStreamWithCancel reports an overrun to the source context before
// closing the reader, so the close handler can observe its cancellation cause.
func VerifyBlobStreamWithCancel(src io.ReadCloser, want BlobIdentity, cancel context.CancelCauseFunc) io.ReadCloser {
	return &verifiedStream{src: src, cancel: cancel, close: sync.OnceValue(src.Close), want: want, digest: sha256.New()}
}

type verifiedStream struct {
	src    io.Reader
	cancel context.CancelCauseFunc
	close  func() error
	want   BlobIdentity
	digest hash.Hash
	length int64
	err    error
}

func (s *verifiedStream) Read(p []byte) (int, error) {
	if s.err != nil {
		return 0, s.err
	}
	n, err := s.src.Read(p)
	if s.length += int64(n); s.length > s.want.ByteLength {
		s.err = &VerifiedBlobError{fmt.Sprintf("Blob size mismatch for %s: exceeded expected %d bytes", s.want.FileKey, s.want.ByteLength)}
		if s.cancel != nil {
			s.cancel(s.err)
		}
		_ = s.Close()
		return 0, s.err
	}
	s.digest.Write(p[:n])
	if err == io.EOF {
		err = s.finish()
	}
	s.err = err
	if n > 0 {
		return n, nil
	}
	return 0, err
}

func (s *verifiedStream) finish() error {
	if s.length != s.want.ByteLength {
		return &VerifiedBlobError{fmt.Sprintf("Blob size mismatch for %s: expected %d, got %d", s.want.FileKey, s.want.ByteLength, s.length)}
	}
	if hex.EncodeToString(s.digest.Sum(nil)) != s.want.SHA256 {
		return &VerifiedBlobError{"Blob hash mismatch for " + s.want.FileKey}
	}
	return io.EOF
}

func (s *verifiedStream) Close() error { return s.close() }
