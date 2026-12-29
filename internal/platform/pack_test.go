package platform

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type packFixture struct {
	files                               map[string][]byte
	allocations, uploads, chunk, active int
	opens                               []byteRange
}

func (f *packFixture) Put(ctx context.Context, key string, p []byte) error {
	f.files[key] = bytes.Clone(p)
	return nil
}

func (f *packFixture) PutStream(ctx context.Context, key string, r io.Reader) error {
	f.uploads++
	data, err := io.ReadAll(r)
	if err == nil {
		f.files[key] = data
	}
	return err
}

func (f *packFixture) DeleteKeys(ctx context.Context, keys []string) error {
	for _, k := range keys {
		delete(f.files, k)
	}
	return nil
}

func (f *packFixture) Get(ctx context.Context, key string) ([]byte, error) {
	return bytes.Clone(f.files[key]), nil
}

func (f *packFixture) GetRange(ctx context.Context, key string, offset, length int64) ([]byte, error) {
	return GetRange(ctx, struct{ FileStore }{f}, key, offset, length)
}

func (f *packFixture) GetStream(ctx context.Context, key string) (io.ReadCloser, error) {
	return f.GetStreamRange(ctx, key, 0, int64(len(f.files[key])))
}

func (f *packFixture) GetStreamRange(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	data, err := f.GetRange(ctx, key, offset, length)
	if err != nil || data == nil {
		return nil, err
	}
	f.opens = append(f.opens, byteRange{offset, length})
	f.active++
	return &fixtureReader{bytes.NewReader(data), f}, nil
}

type fixtureReader struct {
	r *bytes.Reader
	f *packFixture
}

func (r *fixtureReader) Read(p []byte) (int, error) { return r.r.Read(p[:min(len(p), r.f.chunk)]) }

func (r *fixtureReader) Close() error { r.f.active--; return nil }

func newTestPack(t *testing.T, chunk int) (*PackFileStore, *packFixture) {
	t.Helper()
	f := &packFixture{files: make(map[string][]byte), chunk: chunk}
	s, err := NewPackFileStore(f, "v/", func(context.Context) (string, error) { f.allocations++; return "pack", nil })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close(nil) })
	return s, f
}

func putVirtual(t *testing.T, s *PackFileStore, key string, n int) {
	t.Helper()
	if err := s.Put(t.Context(), "v/"+key, bytes.Repeat([]byte(key), n)); err != nil {
		t.Fatal(err)
	}
}

func openVirtual(t *testing.T, s *PackFileStore, key string) io.ReadCloser {
	t.Helper()
	r, err := s.GetStream(t.Context(), "v/"+key)
	if err != nil || r == nil {
		t.Fatalf("open %s: %v %v", key, r, err)
	}
	return r
}

func readVirtual(t *testing.T, r io.ReadCloser, want string) {
	t.Helper()
	data, err := io.ReadAll(r)
	if err != nil || string(data) != want {
		t.Fatalf("read %q, %v, expected %q", data, err, want)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
}

func commitPack(t *testing.T, s *PackFileStore) {
	t.Helper()
	if key, err := s.Commit(t.Context()); key != "pack" || err != nil {
		t.Fatalf("commit %q %v", key, err)
	}
}

func TestPackSequential(t *testing.T) {
	ctx := t.Context()
	s, f := newTestPack(t, 11)
	if err := s.Put(ctx, "external", []byte("outside")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetRange(ctx, "v/a", -1, 0); err == nil || err.Error() != "PackFileStore: cannot read virtual key before commit() (v/a)" {
		t.Fatal(err)
	}
	putVirtual(t, s, "a", 40)
	if err := s.PutStream(ctx, "v/b", strings.NewReader(strings.Repeat("b", 55))); err != nil {
		t.Fatal(err)
	}
	putVirtual(t, s, "c", 30)
	if err := s.Put(ctx, "v/c", nil); err == nil || err.Error() != "PackFileStore: duplicate virtual key (v/c)" {
		t.Fatal(err)
	}
	commitPack(t, s)
	if f.allocations != 1 || f.uploads != 1 || len(f.files["pack"]) != 125 {
		t.Fatal("expected a single pack")
	}
	if b, err := s.GetRange(ctx, "v/b", 53, 9); err != nil || string(b) != "bb" {
		t.Fatalf("clipped %q %v", b, err)
	}
	if b, err := s.GetRange(ctx, "v/b", 56, 9); err != nil || b == nil || len(b) != 0 {
		t.Fatalf("empty %v %v", b, err)
	}
	a, b, c := openVirtual(t, s, "a"), openVirtual(t, s, "b"), openVirtual(t, s, "c")
	if len(f.opens) != 0 {
		t.Fatal("premature open")
	}
	readVirtual(t, a, strings.Repeat("a", 40))
	readVirtual(t, b, strings.Repeat("b", 55))
	readVirtual(t, c, strings.Repeat("c", 30))
	if len(f.opens) != 1 || f.active != 0 {
		t.Fatalf("opens %v active %d", f.opens, f.active)
	}
	s.Close(nil)
	if s.PackFileKey() != "pack" {
		t.Fatal("lost key")
	}
	if b, err := s.Get(ctx, "external"); err != nil || string(b) != "outside" {
		t.Fatal(b, err)
	}
	if _, err := s.GetStreamRange(ctx, "v/missing", 0, -1); err == nil {
		t.Fatal("accepted invalid range")
	}
	if err := s.DeleteKeys(ctx, []string{"v/a", "external"}); err != nil || len(f.files) != 1 {
		t.Fatal(err)
	}
}

func TestPackGaps(t *testing.T) {
	for _, gap := range []int{500, 65536, 65537, 81920} {
		s, f := newTestPack(t, 19)
		putVirtual(t, s, "a", 32)
		putVirtual(t, s, "x", gap)
		putVirtual(t, s, "b", 48)
		putVirtual(t, s, "c", 40)
		commitPack(t, s)
		readVirtual(t, openVirtual(t, s, "a"), strings.Repeat("a", 32))
		b := openVirtual(t, s, "b")
		if _, err := io.ReadFull(b, make([]byte, 5)); err != nil {
			t.Fatal(err)
		}
		if gap <= 65536 && len(f.opens) != 1 || gap > 65536 && (len(f.opens) != 2 || f.opens[1] != (byteRange{int64(gap + 32), 88})) {
			t.Fatal(gap, f.opens)
		}
		readVirtual(t, openVirtual(t, s, "c"), strings.Repeat("c", 40))
		s.Close(nil)
		readVirtual(t, b, strings.Repeat("b", 43))
		if f.active != 0 {
			t.Fatalf("active %d", f.active)
		}
	}
}

func TestPackTruncation(t *testing.T) {
	for _, tc := range []struct {
		size int
		msg  string
	}{{20, "before expected end"}, {8, "while skipping"}} {
		s, f := newTestPack(t, 16)
		putVirtual(t, s, "a", 5)
		putVirtual(t, s, "x", 12)
		putVirtual(t, s, "b", 47)
		commitPack(t, s)
		f.files["pack"] = f.files["pack"][:tc.size]
		readVirtual(t, openVirtual(t, s, "a"), "aaaaa")
		_, err := io.ReadAll(openVirtual(t, s, "b"))
		if err == nil || err.Error() != "PackFileStore: underlying pack object truncated "+tc.msg+" (pack)" || f.active != 0 {
			t.Fatal(err, f.active)
		}
	}
}

func TestPackClose(t *testing.T) {
	ctx := t.Context()
	empty, f := newTestPack(t, 8)
	if k, e := empty.Commit(ctx); k != "" || e != nil || f.allocations != 0 {
		t.Fatal(k, e)
	}
	s, f := newTestPack(t, 8)
	putVirtual(t, s, "a", 200)
	commitPack(t, s)
	a, b := openVirtual(t, s, "a"), openVirtual(t, s, "a")
	if n, e := a.Read(make([]byte, 200)); n != 8 || e != nil {
		t.Fatal(n, e)
	}
	if err := a.Close(); err != nil || f.active != 0 {
		t.Fatal(err, f.active)
	}
	s.Close(nil)
	if _, e := io.ReadAll(b); e == nil || e.Error() != "PackFileStore: pack closed before reading (pack)" {
		t.Fatal(e)
	}
	if r, e := s.GetStream(ctx, "v/a"); r != nil || e != nil {
		t.Fatal(r, e)
	}
}

type failingSource struct{ err error }

func (f failingSource) Read(p []byte) (int, error) { return copy(p, "lost"), f.err }

func TestPackFailedEntry(t *testing.T) {
	ctx := t.Context()
	s, f := newTestPack(t, 4)
	boom := errors.New("boom")
	if err := s.PutStream(ctx, "v/a", failingSource{err: boom}); err != boom {
		t.Fatal(err)
	}
	putVirtual(t, s, "a", 0)
	if err := s.DeleteKeys(ctx, []string{"v/a"}); err != nil {
		t.Fatal(err)
	}
	putVirtual(t, s, "a", 3)
	commitPack(t, s)
	if string(f.files["pack"]) != "lostaaa" {
		t.Fatal(f.files)
	}
	readVirtual(t, openVirtual(t, s, "a"), "aaa")
}

func TestPackBlobWriters(t *testing.T) {
	s, f := newTestPack(t, 7)
	for _, key := range []string{"one", "two"} {
		w := jsonx.OpenBlobWriter(t.Context(), s, "v/"+key)
		if _, err := w.Write([]byte(key)); err != nil {
			t.Fatal(err)
		}
		if err := w.Finish(); err != nil {
			t.Fatal(err)
		}
	}
	commitPack(t, s)
	if string(f.files["pack"]) != "onetwo" {
		t.Fatal(f.files)
	}
}

func TestPackConcurrentWrite(t *testing.T) {
	ctx := t.Context()
	started, resume := make(chan struct{}), make(chan struct{})
	f := &packFixture{files: make(map[string][]byte)}
	s, err := NewPackFileStore(f, "v/", func(context.Context) (string, error) {
		close(started)
		<-resume
		return "pack", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(nil)
	done := make(chan error, 1)
	go func() { done <- s.Put(ctx, "v/a", nil) }()
	<-started
	err = s.Put(ctx, "v/b", nil)
	close(resume)
	if e := <-done; e != nil {
		t.Fatal(e)
	}
	if err == nil || err.Error() != "PackFileStore: concurrent writes to pack are not supported (v/b)" {
		t.Fatal(err)
	}
	commitPack(t, s)
	if f.uploads != 1 {
		t.Fatal(f.uploads)
	}
}

type delayedOpen struct {
	*packFixture
	started, resume chan struct{}
}

func (d *delayedOpen) GetStream(ctx context.Context, key string) (io.ReadCloser, error) {
	close(d.started)
	<-d.resume
	return d.packFixture.GetStream(ctx, key)
}

func TestPackCancelDuringOpen(t *testing.T) {
	s, f := newTestPack(t, 7)
	d := &delayedOpen{f, make(chan struct{}), make(chan struct{})}
	s.base = d
	putVirtual(t, s, "a", 10)
	commitPack(t, s)
	r := openVirtual(t, s, "a")
	done := make(chan error, 1)
	go func() { _, err := r.Read(make([]byte, 3)); done <- err }()
	<-d.started
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	close(d.resume)
	if err := <-done; err != io.EOF || f.active != 0 {
		t.Fatal(err, f.active)
	}
}
