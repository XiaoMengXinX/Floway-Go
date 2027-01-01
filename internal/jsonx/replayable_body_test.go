package jsonx_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"testing/synctest"

	"github.com/XiaoMengXinX/Floway-Go/internal/bodysource"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

// streamStore serves the "store" of a jsonReplayableBody vector and records
// how its streams are used.
type streamStore struct {
	jsonx.BlobStore
	blobs *jsonx.Object
	late  map[string]chan struct{}

	mu        sync.Mutex
	opened    []string
	cancelled []string
}

func (s *streamStore) GetStream(_ context.Context, key string) (io.ReadCloser, error) {
	s.mu.Lock()
	s.opened = append(s.opened, key)
	s.mu.Unlock()
	blob, _ := s.blobs.Object(key)
	mode, _ := blob.String("open")
	switch mode {
	case "null":
		return nil, nil
	case "reject":
		return nil, errors.New("open failed " + key)
	case "throw":
		return nil, errors.New("open threw " + key)
	case "late":
		<-s.late[key]
	}
	chunks, _ := blob.Array("chunks")
	stream := &fakeStream{store: s, key: key, end: io.EOF}
	for _, chunk := range chunks.All() {
		stream.chunks = append(stream.chunks, chunk.([]byte))
	}
	if message, ok := blob.String("failAfter"); ok {
		stream.end = errors.New(message)
	}
	return stream, nil
}

func (s *streamStore) usage() (opened, cancelled []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	opened, cancelled = append([]string{}, s.opened...), append([]string{}, s.cancelled...)
	slices.Sort(cancelled)
	return opened, cancelled
}

type fakeStream struct {
	store  *streamStore
	key    string
	chunks [][]byte
	end    error

	mu    sync.Mutex
	ended bool
}

func (s *fakeStream) Read(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.chunks) == 0 {
		s.ended = true
		return 0, s.end
	}
	n := copy(p, s.chunks[0])
	if s.chunks[0] = s.chunks[0][n:]; len(s.chunks[0]) == 0 {
		s.chunks = s.chunks[1:]
	}
	return n, nil
}

func (s *fakeStream) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ended {
		s.ended = true
		s.store.mu.Lock()
		s.store.cancelled = append(s.store.cancelled, s.key)
		s.store.mu.Unlock()
	}
	return nil
}

// unrepresentable lists vectors with a non-integer length, which BlobRef's
// int64 fields rule out.
var unrepresentable = []string{"invalid rawByteLength 1.5", "invalid rawByteLength NaN"}

func replayableBodyScenario(c *testvec.Case) {
	if name, _ := c.Raw.String("name"); slices.Contains(unrepresentable, name) {
		args, _ := c.Raw.Array("args")
		if _, err := new(testvec.Decoder).Decode(args); err == nil || !strings.Contains(err.Error(), "rawByteLength is not an integer") {
			c.Errorf("decoding gave %v", err)
		}
		return
	}
	synctest.Test(c.TB.(*testing.T), func(t *testing.T) { runBodyScenario(c, t.Context()) })
}

func runBodyScenario(c *testvec.Case, ctx context.Context) {
	store := &streamStore{late: map[string]chan struct{}{}}
	var blobStore jsonx.BlobStore
	if blobs, ok := c.Field("store").(*jsonx.Object); ok {
		store.blobs, blobStore = blobs, store
		for key := range blobs.All() {
			store.late[key] = make(chan struct{})
		}
	}
	body, err := jsonx.NewReplayableBody(c.Arg(0), blobStore)
	if err != nil {
		c.CheckError(err)
		return
	}
	c.Diff("contentLength", c.Raw.Field("contentLength"), body.ContentLength())
	stream, err := body.Open(ctx)
	if err != nil {
		c.Fatal(err)
	}
	defer stream.Close()
	opened, _ := store.usage()
	c.Diff("openedBeforeRead", c.Raw.Field("openedBeforeRead"), opened)

	steps := testvec.Field[*jsonx.Array](c, "steps")
	results, _ := c.Raw.Array("result")
	buf := make([]byte, 1<<20)
	for i, step := range steps.All() {
		want := results.At(i).(*jsonx.Object)
		label := fmt.Sprintf("step %d %s", i, step)
		var output []byte
		var end error
		switch step := step.(string); {
		case step == "read":
			n, err := stream.Read(buf)
			output, end = buf[:n], err
			if chunk, ok := want.Get("chunk"); ok {
				c.Diff(label, chunk, output)
			}
		case step == "drain":
			chunks := [][]byte{}
			for end == nil {
				var n int
				if n, end = stream.Read(buf); n > 0 {
					chunks = append(chunks, bytes.Clone(buf[:n]))
				}
			}
			c.Diff(label, drained(want), chunks)
		case step == "cancel":
			stream.Close()
		default:
			close(store.late[strings.TrimPrefix(step, "resolve:")])
		}
		if done, _ := want.Bool("done"); done != (end == io.EOF) {
			c.Errorf("%s: ended with %v, want done=%v", label, end, done)
		}
		if raw, ok := want.Object("error"); ok {
			c.Diff(label, jsonx.NewObject(jsonx.M("$error", raw)), end)
		} else if end != nil && end != io.EOF {
			c.Errorf("%s: %v", label, end)
		}

		synctest.Wait()
		opened, cancelled := store.usage()
		wantOpened := c.Decode(want.Field("opened")).(*jsonx.Array)
		wantKeys := []string{}
		for _, key := range wantOpened.All() {
			wantKeys = append(wantKeys, key.(string))
		}

		if !slices.Equal(opened, wantKeys) {
			c.Errorf("%s: opened %q, want %q", label, opened, wantKeys)
		}
		c.Diff(label+" cancelled", want.Field("cancelled"), cancelled)
	}
}

// drained leaves only the description of the output of a drain step.
func drained(step *jsonx.Object) *jsonx.Object {
	content := jsonx.NewObject()
	for _, key := range []string{"chunkLengths", "$bytes", "$sha256", "byteLength"} {
		content.Set(key, step.Field(key))
	}
	return content
}

// blockingStore opens streams whose Read blocks until they are closed.
type blockingStore struct {
	jsonx.BlobStore
	mu   sync.Mutex
	open int
}

func (s *blockingStore) GetStream(context.Context, string) (io.ReadCloser, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.open++
	reader, writer := io.Pipe()
	return &trackedPipe{reader, writer, s}, nil
}

type trackedPipe struct {
	*io.PipeReader
	writer *io.PipeWriter
	store  *blockingStore
}

func (p *trackedPipe) Close() error {
	p.store.mu.Lock()
	defer p.store.mu.Unlock()
	p.store.open--
	return p.PipeReader.Close()
}

func blockingBody(t *testing.T, store *blockingStore) interface {
	Open(context.Context) (io.ReadCloser, error)
} {
	blob := jsonx.BlobChunk(jsonx.BlobRef{FileKey: "k", Encoding: jsonx.BlobUTF8, RawByteLength: 1, TextByteLength: 1, JSONEscapedByteLength: 1})
	text := jsonx.NewText(blob)
	body, err := jsonx.NewReplayableBody(jsonx.NewArray(text, text, text, text, text, text), store)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestReplayableBodyEndsBlockedRead(t *testing.T) {
	cause := errors.New("client gone")
	for name, test := range map[string]struct {
		end  func(io.Closer, context.CancelCauseFunc)
		want error
	}{
		"close":  {func(c io.Closer, _ context.CancelCauseFunc) { c.Close() }, io.EOF},
		"cancel": {func(_ io.Closer, cancel context.CancelCauseFunc) { cancel(cause) }, cause},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancelCause(t.Context())
				defer cancel(nil)
				store := &blockingStore{}
				stream, err := blockingBody(t, store).Open(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer stream.Close()
				if n, err := stream.Read(make([]byte, 16)); n != 2 || err != nil {
					t.Fatalf("first read: %d, %v", n, err)
				}
				result := make(chan error)
				go func() {
					_, err := stream.Read(make([]byte, 16))
					result <- err
				}()
				synctest.Wait()
				if store.open != 4 {
					t.Errorf("%d streams open, want 4", store.open)
				}
				test.end(stream, cancel)
				if err := <-result; err != test.want {
					t.Errorf("blocked read returned %v, want %v", err, test.want)
				}
				if _, err := stream.Read(make([]byte, 16)); err != test.want {
					t.Errorf("later read returned %v, want %v", err, test.want)
				}
				synctest.Wait()
				if store.open != 0 {
					t.Errorf("%d streams left open", store.open)
				}
			})
		})
	}
}

// cancellingStore serves empty blobs, the first of which ends only after the
// request has been cancelled.
type cancellingStore struct {
	jsonx.BlobStore
	cancel func()
	reads  atomic.Int32
}

func (s *cancellingStore) GetStream(context.Context, string) (io.ReadCloser, error) {
	return cancellingStream{s}, nil
}

type cancellingStream struct{ store *cancellingStore }

func (s cancellingStream) Read([]byte) (int, error) {
	if s.store.reads.Add(1) == 1 {
		s.store.cancel()
	}
	return 0, io.EOF
}

func (cancellingStream) Close() error { return nil }

func TestReplayableBodyCancelledWhileBlobEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const blobs = 6 // more than are opened ahead
		chunks := make([]jsonx.LazyChunk, blobs)
		for i := range chunks {
			chunks[i] = jsonx.BlobChunk(jsonx.BlobRef{
				FileKey: "empty", Encoding: jsonx.BlobUTF8,
			})
		}
		cause := errors.New("client gone")
		ctx, cancel := context.WithCancelCause(t.Context())
		store := &cancellingStore{cancel: func() {
			cancel(cause)
			synctest.Wait() // until the stream has reacted
		}}
		body, err := jsonx.NewReplayableBody(jsonx.NewText(chunks...), store)
		if err != nil {
			t.Fatal(err)
		}
		stream, err := body.Open(ctx)
		if err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 16)
		if n, err := stream.Read(buf); n != 1 || err != nil {
			t.Fatalf("first read: %d, %v", n, err)
		}
		for range 2 {
			if n, err := stream.Read(buf); n != 0 || err != cause {
				t.Errorf("got %d bytes, %v; want %v", n, err, cause)
			}
		}
		if reads := store.reads.Load(); reads != 1 {
			t.Errorf("%d blobs read after cancellation", reads-1)
		}
		stream.Close()
	})
}

func TestReplayableBodyIsReplayable(t *testing.T) {
	value := jsonx.NewObject(jsonx.M("s", strings.Repeat("é\n", 40000)), jsonx.M("n", jsonx.Int(1)))
	want, err := jsonx.Encode(value)
	if err != nil {
		t.Fatal(err)
	}
	body, err := jsonx.NewReplayableBody(value, nil)
	if err != nil {
		t.Fatal(err)
	}
	value.Set("n", nil)
	var group sync.WaitGroup
	for range 4 {
		group.Go(func() {
			stream, _ := body.Open(t.Context())
			got, err := io.ReadAll(stream)
			if err != nil || !bytes.Equal(got, want) || int64(len(got)) != body.ContentLength() {
				t.Errorf("got %d bytes, %v; want %d", len(got), err, len(want))
			}
		})
	}
	group.Wait()
}

// closingStore serves empty blobs that end the body stream while they are being
// closed, as a concurrent Close can.
type closingStore struct {
	jsonx.BlobStore
	body   io.Closer
	closes int
}

func (s *closingStore) GetStream(context.Context, string) (io.ReadCloser, error) {
	return &closingBlob{Reader: strings.NewReader(""), store: s}, nil
}

type closingBlob struct {
	io.Reader
	store *closingStore
}

func (b *closingBlob) Close() error {
	b.store.closes++
	if b.store.closes == 1 {
		return b.store.body.Close()
	}
	return nil
}

func TestReplayableBodyClosesBlobOnce(t *testing.T) {
	store := &closingStore{}
	body, err := jsonx.NewReplayableBody(jsonx.NewText(jsonx.BlobChunk(jsonx.BlobRef{FileKey: "k", Encoding: jsonx.BlobUTF8})), store)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := body.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	store.body = stream
	if _, err := io.ReadAll(stream); err != nil {
		t.Fatal(err)
	}
	if store.closes != 1 {
		t.Errorf("blob closed %d times, want 1", store.closes)
	}
}

type finalDataStore struct {
	jsonx.BlobStore
	ctx context.Context
}

func (s *finalDataStore) GetStream(ctx context.Context, key string) (io.ReadCloser, error) {
	s.ctx = ctx
	return io.NopCloser(iotest.DataErrReader(strings.NewReader("ab"))), nil
}

func TestReplayableBodyDataWithEOF(t *testing.T) {
	for _, tc := range []struct {
		encoding jsonx.BlobEncoding
		length   int64
		want     string
	}{
		{jsonx.BlobUTF8, 2, `"ab"`},
		{jsonx.BlobBase64Binary, 4, `"YWI="`},
		{jsonx.BlobBase64Binary, 5, `"`},
	} {
		store := new(finalDataStore)
		ref := jsonx.BlobRef{FileKey: "data", Encoding: tc.encoding, RawByteLength: 7, TextByteLength: tc.length, JSONEscapedByteLength: tc.length}
		body, err := jsonx.NewReplayableBody(jsonx.NewText(jsonx.BlobChunk(ref)), store)
		if err != nil {
			t.Fatal(err)
		}
		stream, err := body.Open(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(stream)
		stream.Close()
		if string(got) != tc.want {
			t.Fatalf("%s: got %q, want %q", tc.encoding, got, tc.want)
		}
		if tc.length == 5 {
			var failure *bodysource.Error
			if !errors.As(err, &failure) || context.Cause(store.ctx) != err {
				t.Fatalf("tail mismatch: error %v, cause %v", err, context.Cause(store.ctx))
			}
		} else if err != nil {
			t.Fatal(err)
		}
	}
}

func TestReplayableBodySegmentBoundaries(t *testing.T) {
	first := strings.Repeat("a", 16384-2)
	second := strings.Repeat("界", 16384-3)
	large := strings.Repeat("\n", 32768)
	ref := jsonx.BlobRef{FileKey: "data", Encoding: jsonx.BlobUTF8, RawByteLength: 2, TextByteLength: 2, JSONEscapedByteLength: 2}
	value := jsonx.NewArray(first, second, jsonx.NewText(jsonx.InlineChunk("x"), jsonx.BlobChunk(ref), jsonx.InlineChunk(large)))
	want := []string{`["` + first, `","` + second, `","x`, "ab", strings.Repeat(`\n`, 32768), `"]`}
	body, err := jsonx.NewReplayableBody(value, new(finalDataStore))
	if err != nil {
		t.Fatal(err)
	}
	value.Set(0, nil)
	if length := int64(len(strings.Join(want, ""))); body.ContentLength() != length {
		t.Fatalf("ContentLength = %d, want %d", body.ContentLength(), length)
	}
	buf := make([]byte, body.ContentLength())
	for range 2 {
		stream, err := body.Open(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for i, part := range want {
			n, err := stream.Read(buf)
			if err != nil || string(buf[:n]) != part {
				t.Fatalf("segment %d: got %d bytes, %v; want %d matching bytes", i, n, err, len(part))
			}
		}
		if n, err := stream.Read(buf); n != 0 || err != io.EOF {
			t.Fatalf("after last segment: got %d bytes, %v", n, err)
		}
		stream.Close()
	}
}

func BenchmarkReplayableBodyMessages(b *testing.B) {
	for _, count := range []int{4, 1024} {
		messages := jsonx.NewArray()
		for range count {
			messages.Append(jsonx.NewObject(jsonx.M("role", "user"), jsonx.M("content", strings.Repeat("Hello, world! ", 70))))
		}
		value := jsonx.NewObject(jsonx.M("messages", messages), jsonx.M("stream", true))
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := jsonx.NewReplayableBody(value, nil); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
