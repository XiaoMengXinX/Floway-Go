package dump

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestSpillWriterEncoding(t *testing.T) {
	for _, tc := range []struct{ ct, data, want string }{
		{"text/plain", "\ufeff😀", "utf8"},
		{"application/x+json", "a😀", "utf8"},
		{"application/+json", "abc", "base64"},
		{"application/json", "a\xf0\x9f", "base64"},
		{"text/plain", "a\xffb", "base64"},
		{"text/plain", "", "utf8"},
	} {
		ctx := t.Context()
		w := NewMemorySpillSession().NewBlobWriter(tc.ct)
		for _, b := range []byte(tc.data) {
			p := []byte{b}
			must(t, w.Write(ctx, p))
			clear(p)
		}
		result, err := w.Finish(ctx)
		must(t, err)
		must(t, w.Write(ctx, []byte("late")))
		if result.Kind != "bytes" || string(result.Bytes) != tc.data || result.Encoding != tc.want {
			t.Errorf("%q: %+v", tc.data, result)
		}
	}
}

type captureArchive struct {
	DumpStore
	DumpBroker
	session SpillSession
	record  contracts.DumpWriteRecord
}

func (a *captureArchive) CreateSession(string, string, int64) SpillSession { return a.session }
func (a *captureArchive) GetByID(context.Context, string) (*repo.StoredUpstream, error) {
	return nil, nil
}
func (a *captureArchive) Put(_ context.Context, _ string, r contracts.DumpWriteRecord) error {
	a.record = r
	return nil
}
func (a *captureArchive) Publish(context.Context, string, contracts.DumpMetadata) error { return nil }
func allocateBlob(_ context.Context, _ bool, i int) (string, error)                     { return strconv.Itoa(i), nil }

func TestSpillExchangeAndTranslatedView(t *testing.T) {
	var data sync.Map
	store := &captureArchive{session: newSpillSession(32, allocateBlob, func(_ context.Context, key string, raw io.Reader) error {
		p, err := io.ReadAll(raw)
		data.Store(key, p)
		return err
	}, nil)}
	ctx := t.Context()
	a, err := NewDumpAccumulator(ctx, "k", RequestSnapshot{}, nil, 10, AccumulatorOptions{Store: store, Broker: store, Upstreams: store})
	must(t, err)
	a.SetUpstreamTargetAPI("openaiResponses")
	req := bytes.Repeat([]byte("q"), 32)
	res := bytes.Repeat([]byte("r"), 32)
	r := a.HTTPCapture(core.CaptureRequest{Bytes: req})
	clear(req)
	r.RecordChunk([]byte("before"))
	r.RecordResponse(core.ResponseHead{Status: 200, Headers: pipeline.Headers{pipeline.Plain("Content-Type", "text/plain"), pipeline.Plain("content-type", "image/png")}})
	r.RecordChunk(res)
	clear(res)
	r.Finish()
	r.RecordChunk([]byte("after"))
	must(t, a.WriteCaptured(ctx, ResponseSnapshot{}))
	x := store.record.Capture.Exchanges[0]
	if x.Body.BlobIndex+x.Response.Body.BlobIndex != 1 || x.Response.Body.Encoding != "utf8" || !x.Response.Complete {
		t.Fatal(x, x.Response)
	}
	for _, b := range []contracts.DumpBlobBody{x.Body, x.Response.Body} {
		p, ok := data.Load(b.FileKey)
		want := "q"
		if b.FileKey == x.Response.Body.FileKey {
			want = "r"
		}
		if b.Kind != "spilled" || !ok || string(p.([]byte)) != strings.Repeat(want, 32) {
			t.Fatal(b, p)
		}
	}
	if store.record.Response.Upstream.Body.Body.FileKey != x.Response.Body.FileKey {
		t.Fatal("translated view lost the reference")
	}
}

func TestSpillFailureIsolation(t *testing.T) {
	failure := errors.New("upload failed")
	session := newSpillSession(1, allocateBlob, func(context.Context, string, io.Reader) error { return failure }, nil)
	ctx := t.Context()
	s := &HTTPCapture{spill: session}
	r := s.Capture(core.CaptureRequest{Bytes: []byte("request")})
	r.RecordResponse(core.ResponseHead{Status: 200})
	r.RecordChunk([]byte("response"))
	r.Finish()
	must(t, s.Finalize(ctx))
	x := s.Exchanges()[0]
	if x.Error == nil || !strings.Contains(*x.Error, failure.Error()) || !x.Response.Complete || x.Response.Error == nil || !strings.Contains(*x.Response.Error, failure.Error()) {
		t.Fatal(x, x.Response)
	}
	a, err := NewDumpAccumulator(ctx, "k", RequestSnapshot{}, nil, 5, AccumulatorOptions{Store: &captureArchive{session: session}})
	must(t, err)
	w := a.BeginRequestBody("text/plain")
	w.Write([]byte("a"))
	w.Write([]byte("b"))
	w.Finish()
	if err := a.WriteCaptured(ctx, ResponseSnapshot{}); err != failure {
		t.Fatal(err)
	}
}

func TestSpillAbort(t *testing.T) {
	session := newSpillSession(1, allocateBlob, func(_ context.Context, _ string, src io.Reader) error { _, err := io.Copy(io.Discard, src); return err }, nil)
	ctx := t.Context()
	w := session.NewBlobWriter("text/plain")
	must(t, w.Write(ctx, []byte("hello")))
	w.Abort()
	must(t, w.Write(ctx, []byte("late")))
	b, err := w.Finish(ctx)
	must(t, err)
	if b.Kind != "bytes" || b.Length() != 0 || b.Encoding != "utf8" {
		t.Fatal(b)
	}
	next, err := session.CaptureBlob(ctx, "", []byte("x"))
	must(t, err)
	if next.BlobIndex != 1 {
		t.Fatal(next)
	}
}

func TestReplacementHeadReleasesPendingSpill(t *testing.T) {
	started, stopped := make(chan struct{}), make(chan struct{})
	s := &HTTPCapture{spill: newSpillSession(4, allocateBlob, func(ctx context.Context, _ string, _ io.Reader) error {
		close(started)
		<-ctx.Done()
		close(stopped)
		return ctx.Err()
	}, nil)}
	r := s.Capture(core.CaptureRequest{})
	r.RecordResponse(core.ResponseHead{Status: 200})
	r.RecordChunk([]byte("long"))
	<-started
	r.RecordResponse(core.ResponseHead{Status: 201})
	r.RecordChunk([]byte("ok"))
	r.Finish()
	must(t, s.Finalize(t.Context()))
	<-stopped
	if res := s.Exchanges()[0].Response; res.Status != 201 || !res.Complete || string(res.Body.Bytes) != "ok" {
		t.Fatalf("replacement response: %+v", res)
	}
}

func TestResponseHeadAfterFinish(t *testing.T) {
	s := CreateHTTPCapture()
	r := s.Capture(core.CaptureRequest{})
	r.RecordResponse(core.ResponseHead{Status: 200})
	r.RecordChunk([]byte("a"))
	r.Finish()
	r.RecordResponse(core.ResponseHead{Status: 201})
	must(t, s.Finalize(t.Context()))
	if res := s.Exchanges()[0].Response; res.Status != 201 || res.Complete || res.Body.Length() != 0 {
		t.Fatalf("replacement response: %+v", res)
	}
}

func TestMultipartSpillBoundary(t *testing.T) {
	var uploaded bytes.Buffer
	allocations := 0
	session := newSpillSession(DefaultSpillThresholdBytes, func(_ context.Context, blob bool, _ int) (string, error) {
		if blob {
			t.Fatal("allocated blob for request")
		}
		allocations++
		return "request", nil
	}, func(_ context.Context, _ string, r io.Reader) error { _, err := uploaded.ReadFrom(r); return err }, nil)
	w := session.NewRequestWriter("multipart/form-data; boundary=x")
	raw := bytes.Repeat([]byte("a"), 524288)
	copy(raw, "preamble\r\n--x\r\ninvalid header\r\n\r\n")
	copy(raw[len(raw)-15:], "--x--\r\nepilogue")
	must(t, w.Write(t.Context(), raw[:524287]))
	if allocations != 0 {
		t.Fatal("early spill")
	}
	must(t, w.Write(t.Context(), raw[524287:]))
	b, err := w.Finish(t.Context())
	must(t, err)
	if allocations != 1 || b.Kind != "spilled" || b.ByteLength != 524288 || b.Encoding != "base64" || !bytes.Equal(uploaded.Bytes(), raw) {
		t.Fatalf("allocations=%d result=%+v", allocations, b)
	}
}

func BenchmarkHTTPCapture(b *testing.B) {
	for _, tc := range []struct {
		name string
		size int
	}{
		{"Memory", DefaultSpillThresholdBytes / 2},
		{"Spill", DefaultSpillThresholdBytes * 2},
	} {
		b.Run(tc.name, func(b *testing.B) {
			data := make([]byte, tc.size)
			b.SetBytes(int64(2 * len(data)))
			b.ReportAllocs()
			for b.Loop() {
				s := &HTTPCapture{spill: newSpillSession(DefaultSpillThresholdBytes, allocateBlob, func(_ context.Context, _ string, src io.Reader) error {
					_, err := io.Copy(io.Discard, src)
					return err
				}, nil)}
				r := s.Capture(core.CaptureRequest{Bytes: data})
				r.RecordResponse(core.ResponseHead{Status: 200})
				for start := 0; start < len(data); start += streamChunkSize {
					r.RecordChunk(data[start:min(start+streamChunkSize, len(data))])
				}
				r.Finish()
				if err := s.Finalize(b.Context()); err != nil {
					b.Fatal(err)
				}
				x := s.Exchanges()[0]
				if x.Body.Length() != int64(len(data)) || x.Response.Body.Length() != int64(len(data)) {
					b.Fatal("unexpected capture length")
				}
			}
		})
	}
}

func TestHTTPCaptureSnapshots(t *testing.T) {
	s := CreateHTTPCapture()
	want := strings.Repeat("a", streamChunkSize-1) + "😀"
	buf := []byte(want)
	headers := pipeline.Headers{pipeline.Plain("Content-Type", "text/plain")}
	r := s.Capture(core.CaptureRequest{Bytes: buf, Headers: headers})
	r.RecordResponse(core.ResponseHead{Status: 200, Headers: headers})
	r.RecordChunk(buf[:streamChunkSize])
	copy(buf, buf[streamChunkSize:])
	r.RecordChunk(buf[:len(want)-streamChunkSize])
	clear(buf)
	r.Finish()
	must(t, s.Finalize(t.Context()))
	x := s.Exchanges()[0]
	for _, body := range []contracts.DumpBlobBody{x.Body, x.Response.Body} {
		if body.Encoding != "utf8" || string(body.Bytes) != want {
			t.Fatalf("snapshot encoding %q, length %d", body.Encoding, len(body.Bytes))
		}
	}
}
