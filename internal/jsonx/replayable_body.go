package jsonx

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"sync"
	"unicode/utf8"

	"github.com/XiaoMengXinX/Floway-Go/internal/bodysource"
)

const (
	// prefetchWindow limits how many blob streams are open at once, including
	// the one being read.
	prefetchWindow = 4
	// blobBlockBytes is a multiple of 3, so a full block encodes to Base64
	// without a remainder.
	blobBlockBytes = 49152
)

// NewReplayableBody returns the JSON encoding of v as a request body, writing
// each LazyText as the string it represents. The value is captured now; blobs
// are streamed from store on every Open and never held in memory as a whole.
// store may be nil if v contains no LazyText.
//
// Read errors are *bodysource.Error, or the cancellation cause of the context
// given to Open. Reading after Close yields io.EOF.
func NewReplayableBody(v Value, store BlobStore) (bodysource.Replayable, error) {
	plan, err := compileBody(v)
	if err != nil {
		return nil, err
	}
	if len(plan.blobs) > 0 && store == nil {
		return nil, errors.New("Cannot serialize LazyText JSON body without a fileStore")
	}
	return &replayableBody{plan, store}, nil
}

type replayableBody struct {
	bodyPlan
	store BlobStore
}

func (b *replayableBody) ContentLength() int64 { return b.contentLength }

func (b *replayableBody) Open(ctx context.Context) (io.ReadCloser, error) {
	s := &bodyStream{plan: &b.bodyPlan, store: b.store}
	s.ctx, s.cancel = context.WithCancelCause(ctx)
	context.AfterFunc(s.ctx, func() { s.stop(context.Cause(s.ctx)) })
	return s, nil
}

// bodyPlan is a body broken into segments in document order.
type bodyPlan struct {
	segments      []bodySegment
	blobs         []*BlobRef // the blob segments; repeated references repeat
	contentLength int64
}

// bodySegment holds exactly one of encoded JSON, unescaped string content, or
// a blob supplying string content.
type bodySegment struct {
	encoded []byte
	text    string
	blob    *BlobRef
}

func compileBody(v Value) (bodyPlan, error) {
	var plan bodyPlan
	add := func(segment bodySegment, length int64) error {
		if length > maxSafeInteger-plan.contentLength {
			return RangeErrorf("JSON body exceeds safe content length")
		}
		plan.contentLength += length
		plan.segments = append(plan.segments, segment)
		return nil
	}
	e := encoder{
		flushParts: true,
		flush: func(buf []byte) ([]byte, error) {
			// Reuse a full buffer across segments. At most three UTF-8 bytes
			// per UTF-16 unit fit before the piece that triggers the flush.
			// Let the plan own oversized pieces and small standalone buffers.
			if cap(buf) >= flushUnits && cap(buf) <= 3*flushUnits {
				if len(buf) >= flushUnits {
					return buf[:0], add(bodySegment{encoded: bytes.Clone(buf)}, int64(len(buf)))
				}
				// A short tail or a prefix before a blob can pin the full buffer.
				if len(buf) < cap(buf)/2 {
					buf = bytes.Clone(buf)
				}
			}
			return nil, add(bodySegment{encoded: buf}, int64(len(buf)))
		},
		large: func(text string) error {
			return add(bodySegment{text: text}, EscapedLen(text))
		},
	}
	e.lazy = func(text LazyText) error {
		if err := e.part(`"`); err != nil {
			return err
		}
		for _, chunk := range text.chunkList() {
			if chunk.Blob == nil {
				if err := e.stringContent(chunk.Text); err != nil {
					return err
				}
				continue
			}
			if err := validateBlobLengths(chunk.Blob); err != nil {
				return err
			}
			if err := e.flushAll(); err != nil {
				return err
			}
			if err := add(bodySegment{blob: chunk.Blob}, chunk.Blob.JSONEscapedByteLength); err != nil {
				return err
			}
			plan.blobs = append(plan.blobs, chunk.Blob)
		}
		e.buf = append(e.buf, '"')
		return e.flushIfFull()
	}
	if err := e.encode(v); err != nil {
		return bodyPlan{}, err
	}
	return plan, e.flushAll()
}

func validateBlobLengths(blob *BlobRef) error {
	for _, field := range []struct {
		name  string
		value int64
	}{
		{"rawByteLength", blob.RawByteLength},
		{"textByteLength", blob.TextByteLength},
		{"jsonEscapedByteLength", blob.JSONEscapedByteLength},
	} {
		if field.value < 0 || field.value > maxSafeInteger {
			return RangeErrorf("Invalid ExternalBlobRef %s for %s: %d", field.name, blob.FileKey, field.value)
		}
	}
	return nil
}

// bodyStream produces a planned body. Nothing happens before the first Read.
type bodyStream struct {
	plan   *bodyPlan
	store  BlobStore
	ctx    context.Context // done once the stream has ended for any reason
	cancel context.CancelCauseFunc

	// Owned by Read.
	pending []byte // produced but not yet delivered
	segment int    // next segment to start
	text    string // rest of the text segment in progress
	blob    *blobReader
	out     []byte // backing storage for pending

	mu       sync.Mutex
	end      error       // result of every further Read once set
	opened   []*blobOpen // parallel to plan.blobs, as far as prefetched
	finished int         // leading blobs that have been read completely
}

// blobOpen is a GetStream call in progress or completed. stream and err are set
// before done is closed.
type blobOpen struct {
	done   chan struct{}
	stream io.ReadCloser
	err    error
}

func (s *bodyStream) Read(p []byte) (int, error) {
	if err := s.ended(); err != nil {
		return 0, err
	}
	if len(p) == 0 {
		return 0, nil
	}
	if len(s.pending) == 0 {
		var err error
		if s.pending, err = s.produce(); err != nil {
			// A failure provoked by cancellation is reported as the cancellation.
			if ended := s.ended(); ended != nil {
				return 0, ended
			}
			return 0, s.stop(err)
		}
	}
	n := copy(p, s.pending)
	s.pending = s.pending[n:]
	return n, nil
}

func (s *bodyStream) Close() error {
	s.stop(io.EOF)
	return nil
}

// ended returns the error the stream ended with, or nil while it is live.
func (s *bodyStream) ended() error {
	if s.ctx.Err() != nil {
		return s.stop(context.Cause(s.ctx))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.end
}

// stop ends the stream with err unless it has already ended, and returns the
// error it ended with. Open blob streams are closed; one still being opened is
// closed by its own goroutine.
func (s *bodyStream) stop(err error) error {
	s.mu.Lock()
	if s.end != nil {
		defer s.mu.Unlock()
		return s.end
	}
	s.end = err
	var streams []io.Closer
	for _, open := range s.opened[s.finished:] {
		if open.stream != nil {
			streams = append(streams, open.stream)
		}
	}
	s.mu.Unlock()
	s.cancel(err)
	var closing sync.WaitGroup
	for _, stream := range streams {
		closing.Go(func() { stream.Close() })
	}
	closing.Wait()
	return err
}

// produce returns the next non-empty chunk, or io.EOF after the last segment.
func (s *bodyStream) produce() ([]byte, error) {
	s.prefetch()
	for {
		// prefetch opens nothing once the stream has ended, so s.opened covers
		// the next blob only while it is live.
		if err := s.ended(); err != nil {
			return nil, err
		}
		switch {
		case s.text != "":
			var head string
			head, s.text = CutUTF16(s.text, largeStringUnits)
			s.out = AppendEscaped(s.out[:0], head)
			return s.out, nil
		case s.blob != nil:
			chunk, err := s.blob.next(s.out[:0])
			if ended := s.ended(); ended != nil {
				return nil, ended
			}
			if err == io.EOF {
				s.finishBlob()
			} else if err != nil {
				return nil, err
			}
			if len(chunk) > 0 {
				s.out = chunk
				return chunk, nil
			}
		case s.segment == len(s.plan.segments):
			return nil, io.EOF
		default:
			segment := s.plan.segments[s.segment]
			s.segment++
			if segment.encoded != nil {
				return segment.encoded, nil
			}
			s.text = segment.text
			if segment.blob != nil {
				var err error
				if s.blob, err = s.awaitBlob(segment.blob); err != nil {
					return nil, err
				}
			}
		}
	}
}

// prefetch starts opening blobs in document order until the window is full.
func (s *bodyStream) prefetch() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for s.end == nil && len(s.opened) < len(s.plan.blobs) && len(s.opened) < s.finished+prefetchWindow {
		open := &blobOpen{done: make(chan struct{})}
		key := s.plan.blobs[len(s.opened)].FileKey
		s.opened = append(s.opened, open)
		started := make(chan struct{})
		go func() {
			defer close(open.done)
			close(started)
			stream, err := s.store.GetStream(s.ctx, key)
			s.mu.Lock()
			open.stream, open.err = stream, err
			abandoned := s.end != nil
			s.mu.Unlock()
			if abandoned && stream != nil {
				stream.Close()
			}
		}()
		<-started
	}
}

func (s *bodyStream) awaitBlob(ref *BlobRef) (*blobReader, error) {
	s.mu.Lock()
	open := s.opened[s.finished]
	s.mu.Unlock()
	select {
	case <-open.done:
	case <-s.ctx.Done():
	}
	if err := s.ended(); err != nil {
		return nil, err
	}
	if open.err != nil {
		return nil, &bodysource.Error{Message: "Failed to open external lazy-text blob stream " + ref.FileKey, Cause: open.err}
	}
	if open.stream == nil {
		return nil, &bodysource.Error{Message: "External lazy-text blob missing: " + ref.FileKey}
	}
	return &blobReader{ref: ref, source: open.stream}, nil
}

// finishBlob closes the blob that was read to its end, unless stop has already
// taken over closing it.
func (s *bodyStream) finishBlob() {
	source := s.blob.source
	s.blob = nil
	s.mu.Lock()
	stopped := s.end != nil
	if !stopped {
		s.opened[s.finished] = nil
		s.finished++
	}
	s.mu.Unlock()
	if stopped {
		return
	}
	source.Close()
	s.prefetch()
}

// blobReader converts a stored blob to JSON string content.
type blobReader struct {
	ref     *BlobRef
	source  io.ReadCloser
	readEnd error // terminal result returned alongside data
	buf     []byte
	carried int    // leading bytes of buf left over from the previous read
	text    []byte // valid UTF-8 at the start of buf, not yet produced
	tail    []byte // follows text in buf: the start of an incomplete character
	written int64  // content bytes produced so far
}

// next appends the next piece of content to dst. The result may be empty.
// io.EOF accompanies the final content, once everything has been verified.
func (r *blobReader) next(dst []byte) ([]byte, error) {
	if len(r.text) > 0 {
		return r.nextText(dst)
	}
	if r.readEnd != nil {
		if r.readEnd == io.EOF {
			return r.finish(dst)
		}
		return nil, &bodysource.Error{Message: "Failed reading external lazy-text blob stream " + r.ref.FileKey, Cause: r.readEnd}
	}
	if r.buf == nil {
		r.buf = make([]byte, 3+blobBlockBytes)
	}
	// Left over bytes are completed to a triplet in addition to a full block.
	limit := blobBlockBytes
	if r.carried > 0 {
		limit += 3
	}
	n, err := r.source.Read(r.buf[r.carried:limit])
	r.readEnd = err
	if n == 0 {
		return nil, nil
	}
	block := r.buf[:r.carried+n]
	if r.ref.Encoding != BlobUTF8 && r.ref.Encoding != BlobBase64Binary {
		return nil, invalidUTF8BlobError(r.ref)
	}
	if r.ref.Encoding == BlobUTF8 {
		end := len(block) - incompleteRuneLen(block)
		if !utf8.Valid(block[:end]) {
			return nil, invalidUTF8BlobError(r.ref)
		}
		r.text, r.tail = block[:end], block[end:]
		return r.nextText(dst)
	}
	end := len(block) - len(block)%3
	dst = base64.StdEncoding.AppendEncode(dst, block[:end])
	r.carried = copy(r.buf, block[end:])
	r.written += int64(len(dst))
	if r.written > r.ref.TextByteLength || r.written > r.ref.JSONEscapedByteLength {
		return nil, r.lengthError("base64", "exceeded declared length (%d/%d)", r.ref.TextByteLength, r.ref.JSONEscapedByteLength)
	}
	return dst, nil
}

// nextText appends the next slice of the decoded text to dst.
func (r *blobReader) nextText(dst []byte) ([]byte, error) {
	size, _ := cutUTF16(r.text, largeStringUnits)
	dst = AppendEscaped(dst, r.text[:size])
	if r.text = r.text[size:]; len(r.text) == 0 {
		r.carried = copy(r.buf, r.tail)
	}
	r.written += int64(len(dst))
	if r.written > r.ref.JSONEscapedByteLength {
		return nil, r.lengthError("JSON-escaped", "exceeded declared length (%d)", r.ref.JSONEscapedByteLength)
	}
	return dst, nil
}

func (r *blobReader) finish(dst []byte) ([]byte, error) {
	if r.ref.Encoding != BlobUTF8 && r.ref.Encoding != BlobBase64Binary {
		return nil, invalidUTF8BlobError(r.ref)
	}
	if r.ref.Encoding == BlobUTF8 {
		if r.carried > 0 {
			return nil, &bodysource.Error{Message: "External lazy-text blob contains invalid UTF-8 at EOF: " + r.ref.FileKey, Cause: errInvalidUTF8()}
		}
		if r.written != r.ref.JSONEscapedByteLength {
			return nil, r.lengthError("JSON-escaped", "expected %d, got %d", r.ref.JSONEscapedByteLength, r.written)
		}
		return dst, io.EOF
	}
	dst = base64.StdEncoding.AppendEncode(dst, r.buf[:r.carried])
	r.written += int64(len(dst))
	if r.written != r.ref.TextByteLength || r.written != r.ref.JSONEscapedByteLength {
		return nil, r.lengthError("base64", "expected %d/%d, got %d", r.ref.TextByteLength, r.ref.JSONEscapedByteLength, r.written)
	}
	return dst, io.EOF
}

func invalidUTF8BlobError(ref *BlobRef) error {
	return &bodysource.Error{Message: "External lazy-text blob contains invalid UTF-8: " + ref.FileKey, Cause: errInvalidUTF8()}
}

func (r *blobReader) lengthError(kind, format string, args ...any) error {
	args = append([]any{kind, r.ref.FileKey}, args...)
	return &bodysource.Error{Message: fmt.Sprintf("External lazy-text %s length mismatch for %s: "+format, args...)}
}

// incompleteRuneLen returns the length of a trailing UTF-8 sequence that more
// input could complete.
func incompleteRuneLen(data []byte) int {
	for n := 1; n < utf8.UTFMax && n <= len(data); n++ {
		if tail := data[len(data)-n:]; utf8.RuneStart(tail[0]) {
			if utf8.FullRune(tail) {
				return 0
			}
			return n
		}
	}
	return 0
}
