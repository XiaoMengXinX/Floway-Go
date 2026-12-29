package dump

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestPullAndStop(t *testing.T) {
	t.Parallel()
	reads := 0
	stopped := false
	src := IterableToStream(func(yield func([]byte, error) bool) {
		defer func() { stopped = true }()
		for {
			reads++
			if !yield([]byte("one"), nil) {
				return
			}
		}
	})
	if reads != 0 {
		t.Fatal("source ran before first read")
	}
	for data, err := range ReadChunks(src) {
		must(t, err)
		if string(data) != "one" {
			t.Fatal(string(data))
		}
		break
	}
	if reads != 1 || !stopped {
		t.Fatalf("reads=%d stopped=%t", reads, stopped)
	}
}

func TestChooseBodyEncodingStopsAtInvalidByte(t *testing.T) {
	t.Parallel()
	opens, reads := 0, 0
	stopped := false
	open := func() (io.ReadCloser, error) {
		opens++
		return IterableToStream(func(yield func([]byte, error) bool) {
			defer func() { stopped = true }()
			reads++
			if yield([]byte{0xff}, nil) {
				reads++
				yield(nil, errors.New("unexpected read"))
			}
		}), nil
	}
	for _, ct := range []string{"image/png", "text/plain"} {
		encoding, err := ChooseBodyEncoding(open, ct)
		must(t, err)
		if encoding != "base64" {
			t.Fatal(encoding)
		}
	}
	if opens != 1 || reads != 1 || !stopped {
		t.Fatalf("opens=%d reads=%d stopped=%t", opens, reads, stopped)
	}
}

func TestUTF8ReaderBoundary(t *testing.T) {
	t.Parallel()
	text := strings.Repeat("\x00", sliceBytes-1) + "😀\n"
	stream := RenderBody("utf8", BytesToStream([]byte(text)))
	defer stream.Close()
	var result bytes.Buffer
	p := make([]byte, streamChunkSize*2)
	for {
		n, err := stream.Read(p)
		if n > streamChunkSize {
			t.Fatalf("read %d bytes", n)
		}
		result.Write(p[:n])
		if err == io.EOF {
			break
		}
		must(t, err)
	}
	if result.String() != `{"encoding":"utf8","data":`+jsonx.Quote(text)+"}" {
		t.Fatal("escaped body differs")
	}
}

func TestCaptureConcurrentRecorders(t *testing.T) {
	t.Parallel()
	s := CreateHTTPCapture()
	r, w := io.Pipe()
	recorder := s.CaptureRequest(core.CaptureRequest{}, r)
	data := bytes.Repeat([]byte("中文"), 20000)
	_, err := w.Write(data)
	must(t, err)
	if n := s.Exchanges()[0].Body.Length(); n != 0 {
		t.Fatalf("pending length %d", n)
	}
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			rc := s.Capture(core.CaptureRequest{Bytes: []byte("body")})
			rc.RecordResponse(core.ResponseHead{Status: 200})
			rc.RecordChunk([]byte("ok"))
			rc.Finish()
		})
	}
	recorder.Finish()
	must(t, w.Close())
	wg.Wait()
	must(t, s.Finalize(t.Context()))
	xs := s.Exchanges()
	if len(xs) != 17 {
		t.Fatal(len(xs))
	}
	for _, x := range xs[1:] {
		if !x.Response.Complete || x.Response.Body.Length() != 2 {
			t.Error("incomplete exchange")
		}
	}
	if !bytes.Equal(xs[0].Body.Bytes, data) {
		t.Fatal("stream bytes differ")
	}
}

func TestCancelPendingUpload(t *testing.T) {
	t.Parallel()
	s := CreateHTTPCapture()
	r, w := io.Pipe()
	defer w.Close()
	s.CaptureRequest(core.CaptureRequest{}, r)
	ctx, cancel := context.WithCancelCause(t.Context())
	reason := errors.New("caller stopped")
	cancel(reason)
	if err := s.Finalize(ctx); err != reason {
		t.Fatalf("got %v", err)
	}
	if _, err := w.Write([]byte("late")); err != io.ErrClosedPipe {
		t.Fatalf("write: %v", err)
	}
}

func TestEmptyListCursor(t *testing.T) {
	store, _ := storeWithRecord(t)
	first, err := store.List(t.Context(), "k", DumpListOptions{Limit: 1})
	must(t, err)
	page, err := store.List(t.Context(), "k", DumpListOptions{BeforeSet: true, Limit: 1})
	must(t, err)
	if len(first) != 1 || len(page) != 0 {
		t.Fatal(first, page)
	}
}

func storeWithRecord(t *testing.T) (*FileDumpStore, *memoryFiles) {
	t.Helper()
	store, files, record := storeRecordFixture(t)
	must(t, store.Put(t.Context(), "k", record))
	return store, files
}

func storeRecordFixture(t *testing.T) (*FileDumpStore, *memoryFiles, contracts.DumpWriteRecord) {
	t.Helper()
	store, files := testStore(t)
	store.now = func() int64 { return 10 }
	_, err := store.db.Exec(`INSERT INTO api_keys(id,user_id,name,key,enabled,created_at,server_secret,dump_retention_seconds)
 VALUES('k',2,'fixture','sample',1,'2026-01-01T00:00:00.000Z',lower(hex(zeroblob(32))),60)`)
	must(t, err)
	meta := object("id", "r", "startedAt", jsonx.Int(1), "completedAt", jsonx.Int(10), "method", "POST", "path", "/", "status", nil,
		"upstream", nil, "model", nil, "inputTokens", nil, "outputTokens", nil, "requestBytes", jsonx.Int(0), "responseBytes", jsonx.Int(0), "durationMs", jsonx.Int(9), "error", nil)
	record := contracts.DumpWriteRecord{Capture: &contracts.DumpWriteCapture{}, Meta: meta}
	record.Response.Body.Type = "none"
	return store, files, record
}

func TestWireFileLifetime(t *testing.T) {
	t.Parallel()
	store, files := storeWithRecord(t)
	ctx := t.Context()
	open := func() io.ReadCloser {
		src, err := store.OpenWireStream(ctx, "k", "r")
		must(t, err)
		if src == nil || files.opened != files.closed {
			t.Fatal("capture still open")
		}
		return src
	}
	closed := func() {
		if files.opened != files.closed {
			t.Fatalf("opened=%d closed=%d", files.opened, files.closed)
		}
	}
	must(t, open().Close())
	closed()
	src := open()
	_, err := src.Read(make([]byte, 1))
	must(t, err)
	must(t, src.Close())
	closed()
	_, err = store.db.Exec(`UPDATE dump_records SET request_body_descriptor='{"key":"absent","type":"bytes"}'`)
	must(t, err)
	data, err := ReadStreamBytes(open())
	if len(data) == 0 || err == nil || err.Error() != "dump body missing for key=absent" {
		t.Fatalf("got %q, %v", data, err)
	}
	closed()
	opened := files.opened
	_, err = store.db.Exec(`UPDATE dump_records SET request_headers_json='{}'`)
	must(t, err)
	if _, err := store.OpenWireStream(ctx, "k", "r"); err == nil || !strings.HasPrefix(err.Error(), "Invalid dump record r request headers:") {
		t.Fatal(err)
	}
	closed()
	if files.opened != opened {
		t.Fatal("opened capture before header validation")
	}
	_, err = store.db.Exec(`UPDATE dump_records SET request_headers_json='[]'`)
	must(t, err)
	for key := range files.blobs {
		files.blobs[key] = platform.GzipBytes([]byte("bad"))
	}
	if _, err := store.OpenWireStream(ctx, "k", "r"); err == nil || !strings.HasPrefix(err.Error(), "Invalid dump record r capture:") || errors.Unwrap(err) == nil {
		t.Fatal(err)
	}
	closed()
	for key := range files.blobs {
		files.blobs[key] = []byte("corrupt gzip")
	}
	if _, err := store.OpenWireStream(ctx, "k", "r"); errors.Unwrap(err) == nil || errors.Unwrap(err).Error() != "incorrect header check" {
		t.Fatal(err)
	}
	closed()
}

func TestConcurrentULIDs(t *testing.T) {
	t.Parallel()
	ids := make([]string, 128)
	var wg sync.WaitGroup
	for i := range ids {
		wg.Go(func() {
			id, err := ULID(1000)
			if err != nil {
				t.Error(err)
			}
			ids[i] = id
		})
	}
	wg.Wait()
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] || len(id) != 26 {
			t.Errorf("unexpected ID %q", id)
		}
		seen[id] = true
	}
}
func TestCloseInterruptsEncodingProbe(t *testing.T) {
	t.Parallel()
	reader, writer := io.Pipe()
	defer writer.Close()
	stream := RenderOpenBody(func() (io.ReadCloser, error) { return reader, nil }, "text/plain")
	done := make(chan error, 1)
	go func() {
		_, err := stream.Read(make([]byte, 1))
		done <- err
	}()
	// This write completes once the probe is reading. The source stays open.
	_, err := writer.Write([]byte("first"))
	must(t, err)
	must(t, stream.Close())
	if err := <-done; !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("read: %v", err)
	}
}
