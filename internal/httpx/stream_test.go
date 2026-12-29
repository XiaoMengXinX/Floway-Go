package httpx

import (
	"context"
	"errors"
	"io"
	"slices"
	"sync"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

// fakeStream is a transport that delivers one chunk per Read and records what
// happens to its two halves.
type fakeStream struct {
	mu      sync.Mutex
	changed sync.Cond

	chunks  [][]byte
	readErr error // follows chunks; nil blocks

	cancelled    bool
	cancelReason error

	writes      [][]byte
	writeStarts int
	failWriteAt int // index of the write that fails, or -1
	failWith    error
	hangWrites  bool
	writeBroken bool
	writeState  string
	writeReason error
}

func newFakeStream(chunks [][]byte, end error) *fakeStream {
	s := &fakeStream{chunks: slices.Clone(chunks), readErr: end, failWriteAt: -1, writeState: "open"}
	s.changed.L = &s.mu
	return s
}

func (s *fakeStream) Read(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for {
		switch {
		case s.cancelled:
			return 0, io.EOF
		case len(s.chunks) > 0:
			n := copy(p, s.chunks[0])
			if s.chunks[0] = s.chunks[0][n:]; len(s.chunks[0]) == 0 {
				s.chunks = s.chunks[1:]
			}
			return n, nil
		case s.readErr != nil:
			return 0, s.readErr
		}
		s.changed.Wait()
	}
}

func (s *fakeStream) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.writeStarts
	s.writeStarts++
	if s.failWriteAt >= 0 && index >= s.failWriteAt {
		s.writeBroken = true
		return 0, s.failWith
	}
	if s.writeState != "open" {
		return 0, errors.New("write after end")
	}
	s.writes = append(s.writes, append([]byte{}, p...))
	for s.hangWrites && s.writeState == "open" {
		s.changed.Wait()
	}
	if s.writeState == "aborted" {
		return 0, errors.New("write aborted")
	}
	return len(p), nil
}

func (s *fakeStream) CancelRead(reason error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Once the stream has ended, giving it up is not observable.
	if !s.cancelled && (len(s.chunks) > 0 || s.readErr == nil) {
		s.cancelled, s.cancelReason = true, reason
	}
	s.changed.Broadcast()
}

func (s *fakeStream) CloseWrite()             { s.endWrite("closed", nil) }
func (s *fakeStream) AbortWrite(reason error) { s.endWrite("aborted", reason) }

func (s *fakeStream) endWrite(state string, reason error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.writeState == "open" && !s.writeBroken {
		s.writeState, s.writeReason = state, reason
	}
	s.changed.Broadcast()
}

// push delivers another chunk, or the end of the stream.
func (s *fakeStream) push(chunk []byte, end error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(chunk) > 0 {
		s.chunks = append(s.chunks, chunk)
	}
	if end != nil {
		s.readErr = end
	}
	s.changed.Broadcast()
}

func (s *fakeStream) snapshot() (writes [][]byte, transport transportState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([][]byte{}, s.writes...), transportState{s.cancelled, s.cancelReason, s.writeState, s.writeReason}
}

func (s *fakeStream) release() {
	s.CancelRead(nil)
	s.AbortWrite(nil)
}

type transportState struct {
	cancelled   bool
	readReason  error
	write       string
	writeReason error
}

// check compares with a "transport" object. Which halves a function occupies
// has no equivalent in Go.
func (s transportState) check(c *testvec.Case, want *jsonx.Object) {
	c.Helper()
	read := "open"
	if s.cancelled {
		read = "cancelled"
	}
	c.Diff("transport.read", want.Field("read"), read)
	if reason, ok := want.Get("readReason"); ok {
		checkReason(c, "transport.readReason", reason, s.readReason)
	}
	if write, ok := want.Get("write"); ok {
		c.Diff("transport.write", write, s.write)
	}
	if reason, ok := want.Get("writeReason"); ok {
		checkReason(c, "transport.writeReason", reason, s.writeReason)
	}
}

// checkReason compares the reason of a teardown. One that is not an Error is
// nil in Go, or an error with that text where the text matters.
func checkReason(c *testvec.Case, label string, want any, got error) {
	c.Helper()
	if text, ok := want.(string); ok {
		if got != nil && got.Error() != text {
			c.Errorf("%s: got %v, want %q", label, got, text)
		}
		return
	}
	checkErrorObject(c, label, want, got)
}

// checkErrorObject compares err with the description of an error that is not
// the vector's own "error". Codes that Node.js gives to its own errors only
// serve to tell them apart.
func checkErrorObject(c *testvec.Case, label string, want any, err error) {
	c.Helper()
	if err == nil {
		c.Errorf("%s: no error", label)
		return
	}
	expected := want.(*jsonx.Object)
	got := jsonx.NewObject(jsonx.M("name", testvec.ErrorName(err)), jsonx.M("message", err.Error()))
	if violation, ok := err.(*ProtocolError); ok {
		got.Set("code", string(violation.Code))
		if violation.RFC != "" {
			got.Set("rfc", violation.RFC)
		}
	} else if rejected, ok := err.(*UpgradeRejectedError); ok {
		got.Set("status", testvec.Normalize(rejected.Status))
		got.Set("statusText", rejected.StatusText)
		got.Set("headers", testvec.Normalize(pairsOf(rejected.Headers)))
		got.Set("body", append([]byte{}, rejected.Body...))
	} else if _, ok := expected.Get("code"); ok {
		expected = jsonx.NewObject(jsonx.M("name", expected.Field("name")), jsonx.M("message", expected.Field("message")))
	}
	c.Diff(label, expected, testvec.AnyOrder(got))
}

// fakeSource is a request body.
type fakeSource struct {
	length int64
	chunks [][]byte
	err    error // instead of io.EOF
	opened int
	closed chan struct{}
	once   sync.Once
	block  bool // instead of ending
}

func newFakeSource(length int64, chunks [][]byte, err error) *fakeSource {
	return &fakeSource{length: length, chunks: chunks, err: err, closed: make(chan struct{})}
}

func (s *fakeSource) ContentLength() int64 { return s.length }

func (s *fakeSource) Open(context.Context) (io.ReadCloser, error) {
	s.opened++
	return s, nil
}

func (s *fakeSource) Read(p []byte) (int, error) {
	if len(s.chunks) > 0 {
		n := copy(p, s.chunks[0])
		if s.chunks[0] = s.chunks[0][n:]; len(s.chunks[0]) == 0 {
			s.chunks = s.chunks[1:]
		}
		return n, nil
	}
	if s.block {
		<-s.closed
		return 0, errors.New("source closed")
	}
	if s.err != nil {
		return 0, s.err
	}
	return 0, io.EOF
}

func (s *fakeSource) Close() error {
	s.once.Do(func() { close(s.closed) })
	return nil
}

func (s *fakeSource) isClosed() bool {
	select {
	case <-s.closed:
		return true
	default:
		return false
	}
}

// chunksOf converts an array of bytes or strings.
func chunksOf(c *testvec.Case, value any) [][]byte {
	c.Helper()
	var chunks [][]byte
	for _, item := range value.(*jsonx.Array).Items() {
		switch item := item.(type) {
		case []byte:
			chunks = append(chunks, item)
		case string:
			chunks = append(chunks, []byte(item))
		default:
			c.Fatalf("chunk has type %T", item)
		}
	}
	return chunks
}

func bytewise(chunks [][]byte) [][]byte {
	var single [][]byte
	for _, chunk := range chunks {
		for i := range chunk {
			single = append(single, chunk[i:i+1])
		}
	}
	return single
}

// replayableOf converts {contentLength, chunks, error?}. Lengths that are not
// integers have no equivalent in Go and become another invalid length.
func replayableOf(c *testvec.Case, value *jsonx.Object) *fakeSource {
	c.Helper()
	length, ok := jsonx.ReadSafeInteger(value.Field("contentLength"))
	if !ok {
		length = -1
	}
	var err error
	if message, ok := value.String("error"); ok {
		err = errors.New(message)
	}
	return newFakeSource(int64(length), chunksOf(c, value.Field("chunks")), err)
}

func linesOf(value any) []HeaderLine {
	array, _ := value.(*jsonx.Array)
	if array == nil {
		return nil
	}
	lines := []HeaderLine{}
	for _, item := range array.Items() {
		pair := item.(*jsonx.Array)
		lines = append(lines, HeaderLine{pair.At(0).(string), pair.At(1).(string)})
	}
	return lines
}

func pairsOf(lines []HeaderLine) [][]string {
	pairs := [][]string{}
	for _, line := range lines {
		pairs = append(pairs, []string{line.Name, line.Value})
	}
	return pairs
}

func eofIf(eof bool) error {
	if eof {
		return io.EOF
	}
	return nil
}

func errClientGone() error { return errors.New("client gone") }

func testingT(c *testvec.Case) *testing.T { return c.TB.(*testing.T) }
