package dump

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

func spillRecord(t *testing.T) (*FileDumpStore, *memoryFiles, contracts.DumpWriteRecord) {
	t.Helper()
	store, files, rec := storeRecordFixture(t)
	store = NewFileDumpStoreWithClock(store.db, files, store.now, FileDumpStoreOptions{SpillThresholdBytes: 64})
	return store, files, rec
}

func expectCount(t *testing.T, s *FileDumpStore, query string, want int) {
	t.Helper()
	var got int
	must(t, s.db.QueryRow("SELECT count(*) FROM "+query).Scan(&got))
	if got != want {
		t.Fatalf("%s: got %d, want %d", query, got, want)
	}
}

func TestFileSessionLifecycle(t *testing.T) {
	s, files, rec := spillRecord(t)
	ctx := t.Context()
	session := s.CreateSession("k", "r", -1)
	w := session.NewRequestWriter("text/plain")
	data := bytes.Repeat([]byte("x"), 95)
	must(t, w.Write(ctx, data[:30]))
	if files.ops.Len() != 0 {
		t.Fatal("spilled below threshold")
	}
	must(t, w.Write(ctx, data[30:90]))
	must(t, w.Write(ctx, data[90:]))
	req, err := w.Finish(ctx)
	must(t, err)
	if req.Kind != "spilled" || req.ByteLength != 95 || req.Encoding != "utf8" || !strings.Contains(req.FileKey, "/1969123123/") {
		t.Fatalf("request %+v", req)
	}
	rec.Request.Body = req.DumpRequestBody
	blob, err := session.CaptureBlob(ctx, "", data[:64])
	must(t, err)
	aborted := session.NewBlobWriter("")
	must(t, aborted.Write(ctx, data))
	aborted.Abort()
	rec.Capture.Exchanges = []contracts.DumpWriteExchange{{Body: blob, Response: &contracts.DumpWriteExchangeResponse{DumpWriteResponse: contracts.DumpWriteResponse{Body: memoryBlob([]byte("ok"), "utf8")}}}}
	rec.Response.Body = contracts.StoredDumpResponseBody{Type: "bytes", Bytes: data}
	expectCount(t, s, "spilled_files WHERE state='staged' AND collect_after=3600010", 2)
	must(t, s.Put(ctx, "k", rec))
	must(t, session.Discard(ctx))
	expectCount(t, s, "spilled_files", 4)
	expectCount(t, s, "spilled_files WHERE state='owned' AND collect_after IS NULL", 4)
	expectCount(t, s, "dump_record_blobs WHERE blob_index=0", 1)
	uploads := 0
	for _, op := range files.ops.All() {
		if op.(*jsonx.Array).At(0) == "files.putStream" {
			uploads++
		}
	}
	if uploads != 5 || len(files.blobs) != 4 {
		t.Fatalf("uploads %d, files %d", uploads, len(files.blobs))
	}
	for key, b := range files.blobs {
		raw, err := platform.GunzipBytes(b)
		must(t, err)
		if key == req.FileKey && !bytes.Equal(raw, data) {
			t.Fatalf("request %q", raw)
		}
		if key != req.FileKey && key != blob.FileKey && !strings.Contains(key, "/1970010100/") {
			t.Fatal(key)
		}
	}
	src, err := s.OpenWireStream(ctx, "k", "r")
	must(t, err)
	if files.opened != 1 || files.closed != 1 {
		t.Fatalf("opened %d closed %d", files.opened, files.closed)
	}
	out, err := ReadStreamBytes(src)
	must(t, err)
	if files.opened != 4 || files.closed != 4 || bytes.Contains(out, []byte("fileKey")) || !bytes.Contains(out, data) {
		t.Fatalf("detail %s, opened %d closed %d", out, files.opened, files.closed)
	}
	n, err := s.DeleteExpiredBatch(ctx, "k", 60011, 10)
	must(t, err)
	if n != 1 {
		t.Fatal(n)
	}
	expectCount(t, s, "spilled_files WHERE state='retired' AND collect_after=0", 4)
	expectCount(t, s, "dump_record_blobs", 0)
}

func TestSharedBlobAndDirectSpill(t *testing.T) {
	s, files, rec := spillRecord(t)
	ctx := t.Context()
	session := s.CreateSession("k", "r", 0)
	raw := bytes.Repeat([]byte{0xff, 0}, 3<<20)
	b, err := session.CaptureBlob(ctx, "", raw)
	must(t, err)
	rec.Capture.Exchanges = []contracts.DumpWriteExchange{{Body: memoryBlob(raw[:64], ""), Response: &contracts.DumpWriteExchangeResponse{DumpWriteResponse: contracts.DumpWriteResponse{Body: b}}}}
	rec.Response.Upstream = &contracts.StoredDumpUpstreamResponse{Body: contracts.StoredDumpUpstreamBody{Type: "bytes", Body: b}}
	must(t, s.Put(ctx, "k", rec))
	must(t, session.Discard(ctx))
	expectCount(t, s, "dump_record_blobs", 2)
	expectCount(t, s, "dump_record_blobs WHERE blob_index=1 AND file_key LIKE '%.blob.1.gz'", 1)
	src, err := s.OpenWireStream(ctx, "k", "r")
	must(t, err)
	var output bytes.Buffer
	chunk := make([]byte, 128<<10)
	for {
		n, err := src.Read(chunk)
		if n > 80<<10 {
			t.Fatal(n)
		}
		output.Write(chunk[:n])
		if err == io.EOF {
			break
		}
		must(t, err)
	}
	must(t, src.Close())
	if files.opened != 4 || files.closed != 4 || bytes.Count(output.Bytes(), []byte(base64.StdEncoding.EncodeToString(raw))) != 2 {
		t.Fatalf("shared blob: %d opens, %d closes, %d bytes", files.opened, files.closed, output.Len())
	}
	src, err = s.OpenWireStream(ctx, "k", "r")
	must(t, err)
	if files.opened != 5 || files.closed != 5 {
		t.Fatal("eager blob open")
	}
	for chunk, err := range ReadChunks(src) {
		must(t, err)
		if len(chunk) > 512 {
			break
		}
	}
	if files.opened != 7 || files.closed != 7 {
		t.Fatalf("cancel: %d opens, %d closes", files.opened, files.closed)
	}
}

func TestFileSessionClaimPreventsAdoptionAndDiscard(t *testing.T) {
	s, files, rec := spillRecord(t)
	ctx := t.Context()
	session := s.CreateSession("k", "r", 0)
	b, err := session.CaptureBlob(ctx, "", make([]byte, 64))
	must(t, err)
	rec.Response.Upstream = &contracts.StoredDumpUpstreamResponse{Body: contracts.StoredDumpUpstreamBody{Type: "bytes", Body: b}}
	rec.Capture = nil
	rec.Request.Body = memoryBlob([]byte("input"), "utf8").DumpRequestBody
	if err = s.Put(ctx, "k", rec); err == nil || err.Error() != "Standalone upstream body cannot reference a capture blob: "+b.FileKey {
		t.Fatal(err)
	}
	expectCount(t, s, "spilled_files WHERE owner_kind='dump-request' AND state='staged'", 1)
	if len(files.blobs) != 2 {
		t.Fatalf("expected the request to upload before the upstream error, got %d files", len(files.blobs))
	}
	rec.Request.Body = contracts.DumpRequestBody{}
	rec.Capture = &contracts.DumpWriteCapture{}
	_, err = s.db.Exec("UPDATE spilled_files SET claim_token='sweep',claimed_at=10 WHERE file_key=?", b.FileKey)
	must(t, err)
	if err = s.Put(ctx, "k", rec); err == nil || err.Error() != "Dump blob file was not staged for this record" {
		t.Fatal(err)
	}
	must(t, session.Discard(ctx))
	expectCount(t, s, "dump_records", 0)
	expectCount(t, s, "spilled_files WHERE owner_kind='dump-blob' AND state='staged' AND claim_token='sweep'", 1)
	expectCount(t, s, "spilled_files WHERE owner_kind='dump-response-upstream' AND state='staged'", 2)
	if files.blobs[b.FileKey] == nil {
		t.Fatal("discard removed claimed file")
	}
}

func TestFileSessionUploadFailure(t *testing.T) {
	s, files, _ := spillRecord(t)
	files.failure = object("putStream", "disk full")
	ctx := t.Context()
	session := s.CreateSession("k", "r", 0)
	_, err := captureBytes(ctx, session.NewRequestWriter(""), make([]byte, 64))
	if err == nil || err.Error() != "disk full" {
		t.Fatal(err)
	}
	expectCount(t, s, "spilled_files", 0)
	must(t, session.Discard(ctx))
	if files.ops.Len() != 2 {
		t.Fatal(files.ops)
	}
}

func TestCloseAtBodyPrefix(t *testing.T) {
	for _, ct := range []string{"text/plain", "image/png"} {
		opens := 0
		src := RenderOpenBody(func() (io.ReadCloser, error) {
			opens++
			return BytesToStream([]byte("x")), nil
		}, ct)
		b := make([]byte, 128)
		n, err := src.Read(b)
		must(t, err)
		must(t, src.Close())
		want := 0
		if ct == "text/plain" {
			want = 1
		}
		if opens != want || !strings.HasSuffix(string(b[:n]), `"data":"`) {
			t.Fatalf("%s opened %d at %s", ct, opens, b[:n])
		}
	}
}

func TestCancelLateOpen(t *testing.T) {
	ctx, cancel := context.WithCancelCause(t.Context())
	reason := errors.New("cancelled during open")
	reader, writer := io.Pipe()
	defer writer.Close()
	err := readBody(ctx, func() (io.ReadCloser, error) { cancel(reason); return reader, nil }, func(io.Reader) error {
		t.Fatal("read after cancellation")
		return nil
	})
	if err != reason {
		t.Fatal(err)
	}
	if _, err = writer.Write([]byte("x")); err != io.ErrClosedPipe {
		t.Fatal(err)
	}
}

func TestFileSessionSameRecordRace(t *testing.T) {
	s, files, rec := spillRecord(t)
	ctx := t.Context()
	type result struct {
		key string
		err error
	}
	results := make(chan result, 2)
	run := func(r contracts.DumpWriteRecord) {
		session := s.CreateSession("k", "r", 0)
		req, err := captureBytes(ctx, session.NewRequestWriter("text/plain"), bytes.Repeat([]byte("a"), 64))
		if err == nil {
			r.Request.Body = req.DumpRequestBody
			err = s.Put(ctx, "k", r)
		}
		session.Discard(ctx)
		results <- result{req.FileKey, err}
	}
	go run(rec)
	go run(rec)
	winner, loser := <-results, <-results
	if winner.err != nil {
		winner, loser = loser, winner
	}
	must(t, winner.err)
	if loser.err == nil || !strings.Contains(loser.err.Error(), "UNIQUE constraint failed: dump_records.key_id, dump_records.id") {
		t.Fatal(loser.err)
	}
	if winner.key == loser.key || files.blobs[winner.key] == nil || files.blobs[loser.key] != nil {
		t.Fatalf("winner %+v, loser %+v", winner, loser)
	}
	expectCount(t, s, "dump_records", 1)
	expectCount(t, s, "spilled_files WHERE state='owned'", 2)
	expectCount(t, s, "spilled_files WHERE state='staged'", 1)
}

func TestFileSessionDiscardAfterDeleteFailure(t *testing.T) {
	s, files, _ := spillRecord(t)
	ctx := t.Context()
	session := s.CreateSession("k", "r", 0)
	for range 2 {
		_, err := session.CaptureBlob(ctx, "", make([]byte, 64))
		must(t, err)
	}
	files.failure = object("delete", "file busy")
	must(t, session.Discard(ctx))
	expectCount(t, s, "spilled_files WHERE state='retired' AND collect_after=0", 2)
	must(t, session.Discard(ctx))
	if files.ops.Len() != 4 || len(files.blobs) != 2 {
		t.Fatalf("ops %d files %d", files.ops.Len(), len(files.blobs))
	}
}

func TestConflictingSharedBlobIndex(t *testing.T) {
	s, _, rec := spillRecord(t)
	ctx := t.Context()
	session := s.CreateSession("k", "r", 0)
	b, err := session.CaptureBlob(ctx, "", make([]byte, 64))
	must(t, err)
	rec.Capture.Exchanges = []contracts.DumpWriteExchange{{Body: b}}
	b.BlobIndex++
	rec.Response.Upstream = &contracts.StoredDumpUpstreamResponse{Body: contracts.StoredDumpUpstreamBody{Type: "bytes", Body: b}}
	if err := s.Put(ctx, "k", rec); err == nil || !strings.Contains(err.Error(), "Dump blob file was not staged for this record") {
		t.Fatalf("inconsistent file owner: %v", err)
	}
	expectCount(t, s, "dump_records", 0)
	must(t, session.Discard(ctx))
}
