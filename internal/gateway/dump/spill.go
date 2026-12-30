package dump

import (
	"bytes"
	"context"
	"io"
	"slices"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

const DefaultSpillThresholdBytes = 524288

type SpillSession interface {
	NewRequestWriter(string) SpillWriter
	NewBlobWriter(string) SpillWriter
	CaptureBlob(context.Context, string, []byte) (contracts.DumpBlobBody, error)
	CaptureBlobStream(context.Context, string, io.ReadCloser) (contracts.DumpBlobBody, error)
	Discard(context.Context) error
}

// SpillWriter accepts serial writes. Finish and Abort settle the upload.
type SpillWriter interface {
	Write(context.Context, []byte) error
	Finish(context.Context) (contracts.DumpBlobBody, error)
	Abort()
}

type encodingTracker struct {
	invalid bool
	tail    [utf8.UTFMax]byte
	n       int
}

func newEncodingTracker(contentType string) encodingTracker {
	return encodingTracker{invalid: !common.IsTextualMediaType(contentType)}
}

func (t *encodingTracker) Invalid() bool { return t.invalid }

func (t *encodingTracker) Write(p []byte) {
	if t.invalid {
		return
	}
	if t.n != 0 {
		for len(p) > 0 && !utf8.FullRune(t.tail[:t.n]) {
			t.tail[t.n] = p[0]
			t.n++
			p = p[1:]
		}
		if !utf8.FullRune(t.tail[:t.n]) {
			return
		}
		if !utf8.Valid(t.tail[:t.n]) {
			t.invalid = true
			return
		}
		t.n = 0
	}
	end := len(p)
	for end > 0 && !utf8.RuneStart(p[end-1]) && len(p)-end < utf8.UTFMax {
		end--
	}
	if end > 0 && !utf8.FullRune(p[end-1:]) {
		end--
		t.n = copy(t.tail[:], p[end:])
		p = p[:end]
	}
	t.invalid = !utf8.Valid(p)
}

func (t *encodingTracker) Finish() string {
	if t.invalid || t.n != 0 {
		return "base64"
	}
	return "utf8"
}

type spillSession struct {
	threshold int64
	allocate  func(context.Context, bool, int) (string, error)
	upload    func(context.Context, string, io.Reader) error
	discard   func(context.Context) error
	next      atomic.Int64
}

func newSpillSession(threshold int64,
	allocate func(context.Context, bool, int) (string, error),
	upload func(context.Context, string, io.Reader) error,
	discard func(context.Context) error,
) SpillSession {
	return &spillSession{threshold: threshold, allocate: allocate, upload: upload, discard: discard}
}

func NewMemorySpillSession() SpillSession { return &spillSession{} }

func (s *spillSession) Discard(ctx context.Context) error {
	if s.discard == nil {
		return nil
	}
	return s.discard(ctx)
}

func (s *spillSession) keepsInMemory(size int64) bool {
	return s.allocate == nil || size < s.threshold
}

func (s *spillSession) NewRequestWriter(ct string) SpillWriter {
	return &spillWriter{session: s, tracker: newEncodingTracker(ct)}
}

func (s *spillSession) NewBlobWriter(ct string) SpillWriter {
	return &spillWriter{session: s, tracker: newEncodingTracker(ct), blob: true}
}

type spillWriter struct {
	session      *spillSession
	tracker      encodingTracker
	blob, closed bool
	ownsInput    bool // HTTP capture transfers its snapshots to the writer.
	size         int64
	chunks       [][]byte
	result       contracts.DumpBlobBody
	pipe         *io.PipeWriter
	done         chan error
	cancel       context.CancelFunc
}

func (w *spillWriter) Write(ctx context.Context, p []byte) error {
	if len(p) == 0 || w.closed {
		return nil
	}
	w.size += int64(len(p))
	w.tracker.Write(p)
	s := w.session
	if w.pipe == nil {
		if s.keepsInMemory(w.size) {
			if !w.ownsInput {
				p = bytes.Clone(p)
			}
			w.chunks = append(w.chunks, p)
			return nil
		}
		if w.blob {
			w.result.BlobIndex = int(s.next.Add(1) - 1)
		}
		key, err := s.allocate(ctx, w.blob, w.result.BlobIndex)
		if err != nil {
			return err
		}
		w.result.FileKey = key
		reader, pipe := io.Pipe()
		w.pipe = pipe
		w.done = make(chan error, 1)
		uploadCtx, cancel := context.WithCancel(ctx)
		w.cancel = cancel
		go func() {
			stop := context.AfterFunc(uploadCtx, func() { reader.CloseWithError(context.Cause(uploadCtx)) })
			err := s.upload(uploadCtx, key, reader)
			stop()
			reader.CloseWithError(err)
			w.done <- err
		}()
		chunks := w.chunks
		w.chunks = nil
		for i, chunk := range chunks {
			chunks[i] = nil
			if _, err := pipe.Write(chunk); err != nil {
				return err
			}
		}
	}
	_, err := w.pipe.Write(p)
	return err
}

func (w *spillWriter) Finish(ctx context.Context) (contracts.DumpBlobBody, error) {
	if w.closed {
		return w.result, nil
	}
	w.closed = true
	w.result.Encoding = w.tracker.Finish()
	if w.pipe == nil {
		w.result.Kind = "bytes"
		if len(w.chunks) == 1 {
			w.result.Bytes = w.chunks[0]
		} else {
			w.result.Bytes = bytes.Join(w.chunks, nil)
		}
		w.chunks = nil
	} else {
		defer w.cancel()
		w.pipe.Close()
		stop := context.AfterFunc(ctx, w.cancel)
		defer stop()
		if err := <-w.done; err != nil {
			return contracts.DumpBlobBody{}, err
		}
		w.result.Kind = "spilled"
		w.result.ByteLength = w.size
	}
	return w.result, nil
}

func (w *spillWriter) Abort() {
	if w.closed {
		return
	}
	w.closed = true
	w.chunks = nil
	if w.pipe != nil {
		w.cancel()
		w.pipe.CloseWithError(context.Canceled)
		<-w.done
	}
	w.result = memoryBlob(nil, w.tracker.Finish())
}

func memoryBlob(data []byte, encoding string) contracts.DumpBlobBody {
	return contracts.DumpBlobBody{DumpRequestBody: contracts.DumpRequestBody{Kind: "bytes", Bytes: data, Encoding: encoding}}
}

func captureBytes(ctx context.Context, w SpillWriter, p []byte) (contracts.DumpBlobBody, error) {
	for chunk := range slices.Chunk(p, streamChunkSize) {
		if err := w.Write(ctx, chunk); err != nil {
			w.Abort()
			return contracts.DumpBlobBody{}, err
		}
	}
	return w.Finish(ctx)
}

func snapshotWriter(s SpillSession, ct string) SpillWriter {
	w := s.NewBlobWriter(ct)
	if sw, ok := w.(*spillWriter); ok {
		sw.ownsInput = true
	}
	return w
}

func captureSnapshot(ctx context.Context, s SpillSession, ct string, data []byte) (contracts.DumpBlobBody, error) {
	session, ok := s.(*spillSession)
	if !ok {
		return s.CaptureBlob(ctx, ct, data)
	}
	if session.keepsInMemory(int64(len(data))) {
		tracker := newEncodingTracker(ct)
		for chunk := range slices.Chunk(data, streamChunkSize) {
			tracker.Write(chunk)
		}
		return memoryBlob(data, tracker.Finish()), nil
	}
	return captureBytes(ctx, snapshotWriter(session, ct), data)
}

func (s *spillSession) CaptureBlob(ctx context.Context, ct string, data []byte) (contracts.DumpBlobBody, error) {
	return captureBytes(ctx, s.NewBlobWriter(ct), data)
}

func (s *spillSession) CaptureBlobStream(ctx context.Context, ct string, stream io.ReadCloser) (contracts.DumpBlobBody, error) {
	closeStream := sync.OnceFunc(func() { stream.Close() })
	defer closeStream()
	stop := context.AfterFunc(ctx, closeStream)
	defer stop()
	w := s.NewBlobWriter(ct)
	buf := make([]byte, streamChunkSize)
	for {
		n, err := stream.Read(buf)
		if cause := context.Cause(ctx); cause != nil {
			w.Abort()
			return contracts.DumpBlobBody{}, cause
		}
		if n > 0 {
			if e := w.Write(ctx, buf[:n]); e != nil {
				w.Abort()
				return contracts.DumpBlobBody{}, e
			}
		}
		if err == io.EOF {
			return w.Finish(ctx)
		}
		if err != nil {
			w.Abort()
			return contracts.DumpBlobBody{}, err
		}
	}
}
