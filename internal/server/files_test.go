package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

type streamFixture struct {
	io.Reader
	items     []any
	sourceErr *testvec.Error
	cancelled error
	locked    bool
	onCancel  func(error)
}

func (f *streamFixture) Acquire() error {
	if f.locked {
		return &httpx.SystemError{Name: "TypeError", Code: "ERR_INVALID_STATE", Message: "Invalid state: ReadableStream is locked"}
	}
	f.locked = true
	return nil
}

func (f *streamFixture) Release() { f.locked = false }
func (f *streamFixture) ReadChunk() (any, error) {
	if len(f.items) == 0 {
		if f.sourceErr != nil {
			return nil, errors.New(f.sourceErr.Message)
		}
		return nil, io.EOF
	}
	x := f.items[0]
	f.items = f.items[1:]
	if text, ok := x.(string); ok {
		return []byte(text), nil
	}
	return x, nil
}

func (f *streamFixture) Cancel(err error) error {
	if f.sourceErr == nil {
		f.cancelled = err
	}
	if f.onCancel != nil {
		f.onCancel(err)
		return errors.New("cancel")
	}
	return nil
}

func fileSnapshot(c *testvec.Case, root string) *jsonx.Object {
	files := jsonx.NewObject()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, e error) error {
		if e != nil || path == root {
			return e
		}
		info, e := d.Info()
		if e != nil {
			return e
		}
		key, e := filepath.Rel(root, path)
		if e != nil {
			return e
		}
		mode := fmt.Sprintf("%o", info.Mode().Perm())
		if d.IsDir() {
			files.Set(key+"/", mode)
		} else {
			files.Set(key, nodeObj("size", info.Size(), "mode", mode))
		}
		return nil
	})
	if err != nil {
		c.Fatal(err)
	}
	return files
}

func fileFixtureError(err error, root string) error {
	if e, ok := err.(*httpx.SystemError); ok {
		copy := *e
		copy.Message = strings.ReplaceAll(e.Message, root, "<root>")
		return &copy
	}
	return err
}

func TestNodeFiles(t *testing.T) {
	// The baseline temp root puts the closing quote just beyond Node's 128-unit preview.
	base, e := os.MkdirTemp("", "fs")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	dir := filepath.Join(base, strings.Repeat("a", 119-jsonx.UTF16Len(base)-5))
	if e := os.MkdirAll(dir, 0755); e != nil {
		t.Fatal(e)
	}
	root := filepath.Join(dir, "a/b")
	store, err := NewFsFileStore(root)
	if err != nil {
		t.Fatal(err)
	}
	nodeVectors(t, "FsFileStore", func(c *testvec.Case) {
		var got any = jsonx.Undefined
		var err error
		ctx := c.Context()
		key, _ := c.Arg(0).(string)
		switch c.Field("symbol") {
		case "FsFileStore":
			c.Check(fileSnapshot(c, dir), nil)
			return
		case "FsFileStore.put":
			err = store.Put(ctx, key, c.Arg(1).([]byte))
		case "FsFileStore.get":
			b, e := store.Get(ctx, key)
			err = e
			got = nil
			if b != nil {
				got = b
			}
		case "FsFileStore.getStream":
			if c.Raw.Has("fileSize") {
				if err = store.Put(ctx, key, bytes.Repeat([]byte{7}, int(nodeNum(c.Raw, "fileSize")))); err != nil {
					c.Fatal(err)
				}
			}
			var r io.ReadCloser
			r, err = store.GetStream(ctx, key)
			got = nil
			if r != nil {
				defer r.Close()
				if key == "big" {
					buf := make([]byte, 150000)
					var sizes []int
					for {
						n, e := r.Read(buf)
						if e == io.EOF {
							break
						}
						if e != nil {
							c.Fatal(e)
						}
						sizes = append(sizes, n)
						if !c.Raw.Has("chunks") {
							if err = r.Close(); err != nil {
								c.Fatal(err)
							}
							_, e = r.Read(buf)
							got = e == io.EOF
							break
						}
					}
					if c.Raw.Has("chunks") {
						c.Diff("chunks", c.Field("chunks"), sizes)
						return
					}
				} else {
					got, err = io.ReadAll(r)
				}
			}
		case "FsFileStore.putStream":
			stream := c.Arg(1).(*testvec.Stream)
			src := &streamFixture{items: stream.Items, sourceErr: stream.Err}
			err = store.PutStream(ctx, key, src)
			var reason any
			if src.cancelled != nil {
				reason = fileFixtureError(src.cancelled, root).Error()
			}
			c.Diff("sourceCancelled", c.Field("sourceCancelled"), reason)
			c.Diff("sourceLocked", c.Field("sourceLocked"), src.locked)
		case "FsFileStore.deleteKeys":
			var keys []string
			for _, k := range c.Arg(0).(*jsonx.Array).All() {
				keys = append(keys, k.(string))
			}
			if c.Field("name") == "deleteKeys escaping" {
				// The snapshot precedes completion of the other outstanding deletion.
				pending, done := make(chan struct{}), make(chan struct{})
				remove := store.remove
				store.remove = func(p string) error { defer close(done); <-pending; return remove(p) }
				t.Cleanup(func() { close(pending); <-done })
			}
			err = store.DeleteKeys(ctx, keys)
		}
		c.Check(got, fileFixtureError(err, root))
		if c.Raw.Has("files") {
			c.Diff("files", c.Field("files"), fileSnapshot(c, root))
		}
	})
}

type faultHandle struct {
	name            string
	log             func(...any)
	reading, resume chan struct{}
}

func (f *faultHandle) ReadAt(p []byte, _ int64) (int, error) {
	f.log("read")
	if f.reading != nil {
		close(f.reading)
		<-f.resume
		f.log("read finished")
	}
	if strings.Contains(f.name, "read") && strings.Contains(f.name, "failed") {
		return 0, errors.New("read")
	}
	if f.reading != nil {
		return 1, nil
	}
	return 0, io.EOF
}

func (f *faultHandle) Write(p []byte) (int, error) {
	f.log("write", 5-len(p), len(p))
	if f.name == "write and close" {
		return 0, errors.New("write")
	}
	if f.name == "zero" {
		return 0, nil
	}
	return min(2, len(p)), nil
}

func (f *faultHandle) Close() error {
	f.log("close")
	if strings.Contains(f.name, "close") {
		return errors.New("close")
	}
	return nil
}

func TestFileFaults(t *testing.T) {
	nodeVectors(t, "fileFaults", func(c *testvec.Case) {
		trace := [][]any{}
		f := &faultHandle{name: c.Field("name").(string), log: func(items ...any) { trace = append(trace, items) }}
		s := &FsFileStore{root: "/root", mkdir: func(string) error {
			f.log("mkdir")
			if f.name == "mkdir" {
				return errors.New("mkdir")
			}
			return nil
		},
			openRead: func(string) (readHandle, error) { f.log("open", "r"); return f, nil },
			openWrite: func(string) (io.WriteCloser, error) {
				f.log("open", "w")
				if f.name == "open" {
					return nil, errors.New("open")
				}
				return f, nil
			},
			remove: func(string) error { f.log("rm"); return errors.New("rm") }}
		if c.Field("symbol") == "FsFileStore.putStream" {
			src := &streamFixture{items: []any{"12345"}, locked: f.name == "locked", onCancel: func(err error) { f.log("cancel", err.Error()) }}
			c.Check(jsonx.Undefined, s.PutStream(c.Context(), "k", src))
			c.Diff("locked", c.Field("locked"), src.locked)
		} else {
			var err error
			{
				r, e := s.GetStream(context.Background(), "k")
				if e != nil {
					c.Fatal(e)
				}
				if strings.HasPrefix(f.name, "cancel") {
					f.reading, f.resume = make(chan struct{}), make(chan struct{})
					readResult := make(chan error, 1)
					go func() { _, e := r.Read(make([]byte, 1)); readResult <- e }()
					<-f.reading
					f.log("cancel")
					closed := make(chan error, 1)
					go func() { closed <- r.Close() }()
					for !r.(*fileReader).cancelled.Load() {
						runtime.Gosched()
					}
					close(f.resume)
					if e := <-readResult; e != io.EOF {
						c.Errorf("late read: %v", e)
					}
					err = <-closed
				} else {
					_, err = r.Read(make([]byte, 1))
					if err == io.EOF {
						err = nil
					}
				}
			}
			c.Check(nodeObj("done", true), err)
		}
		c.Diff("trace", c.Field("trace"), trace)
	})
}

func TestFileStoreRegressions(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "leaf"), []byte("x"), 0666); err != nil {
		t.Fatal(err)
	}
	_, err := NewFsFileStore(filepath.Join(root, "leaf", "dir"))
	wantPath := filepath.Join(root, "leaf", "dir")
	if e, ok := err.(*httpx.SystemError); !ok || e.Code != "ENOTDIR" || e.Message != "ENOTDIR: not a directory, mkdir '"+wantPath+"'" {
		t.Fatalf("NewFsFileStore error = %#v", err)
	}
	store, err := NewFsFileStore(root)
	if err != nil {
		t.Fatal(err)
	}
	err = store.Put(context.Background(), "leaf/dir/n", []byte("x"))
	wantPath = filepath.Join(root, "leaf", "dir")
	if e, ok := err.(*httpx.SystemError); !ok || e.Code != "ENOTDIR" || e.Message != "ENOTDIR: not a directory, mkdir '"+wantPath+"'" {
		t.Fatalf("Put error = %#v", err)
	}

	_, err = store.Get(context.Background(), "a'b\x00")
	if e, ok := err.(*httpx.SystemError); !ok || e.Code != "ERR_INVALID_ARG_VALUE" || !strings.Contains(e.Message, `Received "`+filepath.Join(root, "a'b")+`\x00"`) {
		t.Fatalf("NUL path error = %#v", err)
	}
	_, err = store.Get(context.Background(), "\x01\x00")
	if e, ok := err.(*httpx.SystemError); !ok || !strings.HasSuffix(e.Message, `\x01\x00'`) || !strings.Contains(e.Message, "Received '") {
		t.Fatalf("control path error = %#v", err)
	}

	surrogate := string([]byte{0xED, 0xA0, 0x80})
	if err = store.Put(context.Background(), surrogate, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if got, err := store.Get(context.Background(), "\uFFFD"); err != nil || string(got) != "x" {
		t.Fatalf("well-formed read = %q, %v", got, err)
	}

	if err = store.DeleteKeys(context.Background(), []string{"/a", "/b"}); err == nil || err.Error() != "FsFileStore: absolute keys are not supported (/a)" {
		t.Fatalf("DeleteKeys error = %v", err)
	}

	src, err := store.GetStream(context.Background(), "leaf")
	if err != nil {
		t.Fatal(err)
	}
	if err = store.PutStream(context.Background(), ".", src); err == nil {
		t.Fatal("PutStream onto directory succeeded")
	}
	if n, err := src.Read(make([]byte, 4)); n != 0 || err != io.EOF {
		t.Fatalf("source read after failed PutStream = %d, %v", n, err)
	}

	loop1, loop2 := filepath.Join(root, "loop1"), filepath.Join(root, "loop2")
	if err := os.Symlink("loop2", loop1); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("loop1", loop2); err != nil {
		t.Fatal(err)
	}
	err = store.Put(context.Background(), "loop1/x", []byte("x"))
	if e, ok := err.(*httpx.SystemError); !ok || e.Code != "ELOOP" || e.Message != "ELOOP: too many symbolic links encountered, mkdir '"+loop1+"'" {
		t.Fatalf("Put symlink loop error = %#v", err)
	}
	_, err = store.Get(context.Background(), "loop1/x")
	if e, ok := err.(*httpx.SystemError); !ok || e.Code != "ELOOP" || e.Message != "ELOOP: too many symbolic links encountered, open '"+filepath.Join(loop1, "x")+"'" {
		t.Fatalf("Get symlink loop error = %#v", err)
	}
	err = store.DeleteKeys(context.Background(), []string{"loop1/x"})
	if e, ok := err.(*httpx.SystemError); !ok || e.Code != "ELOOP" || e.Message != "ELOOP: too many symbolic links encountered, lstat '"+filepath.Join(loop1, "x")+"'" {
		t.Fatalf("DeleteKeys symlink loop error = %#v", err)
	}
	dangling := filepath.Join(root, "dangling")
	if err := os.Symlink("missing", dangling); err != nil {
		t.Fatal(err)
	}
	constructorTarget := filepath.Join(dangling, "sub")
	_, err = NewFsFileStore(constructorTarget)
	if e, ok := err.(*httpx.SystemError); !ok || e.Code != "ENOENT" || e.Message != "ENOENT: no such file or directory, mkdir '"+constructorTarget+"'" {
		t.Fatalf("NewFsFileStore dangling symlink error = %#v", err)
	}
	err = store.Put(context.Background(), "dangling/x", []byte("x"))
	if e, ok := err.(*httpx.SystemError); !ok || e.Code != "ENOENT" || e.Message != "ENOENT: no such file or directory, mkdir '"+dangling+"'" {
		t.Fatalf("Put dangling symlink error = %#v", err)
	}
	err = store.Put(context.Background(), "dangling/a/x", []byte("x"))
	if e, ok := err.(*httpx.SystemError); !ok || e.Code != "ENOTDIR" || e.Message != "ENOTDIR: not a directory, mkdir '"+dangling+"'" {
		t.Fatalf("Put nested dangling symlink error = %#v", err)
	}
	ancestor := filepath.Join(root, "linkancestor")
	if err := os.Symlink("missing", ancestor); err != nil {
		t.Fatal(err)
	}
	err = store.Put(context.Background(), "linkancestor/child/x", []byte("x"))
	if e, ok := err.(*httpx.SystemError); !ok || e.Code != "ENOTDIR" || e.Message != "ENOTDIR: not a directory, mkdir '"+ancestor+"'" {
		t.Fatalf("Put under dangling ancestor error = %#v", err)
	}
	if os.Geteuid() != 0 {
		readOnly := filepath.Join(root, "rodir")
		if err := os.Mkdir(readOnly, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(readOnly, "f"), []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(readOnly, 0555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(readOnly, 0755) })
		err = store.DeleteKeys(context.Background(), []string{"rodir/f"})
		target := filepath.Join(readOnly, "f")
		if e, ok := err.(*httpx.SystemError); !ok || e.Code != "EACCES" || e.Message != "EACCES: permission denied, unlink '"+target+"'" {
			t.Fatalf("DeleteKeys read-only dir error = %#v", err)
		}
	}

	huge := filepath.Join(root, "huge.tgz")
	f, err := os.Create(huge)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.Truncate(1 << 31); err != nil {
		f.Close()
		t.Fatal(err)
	}
	f.Close()
	_, err = store.Get(context.Background(), "huge.tgz")
	if e, ok := err.(*httpx.SystemError); !ok || e.Name != "RangeError" || e.Code != "ERR_FS_FILE_TOO_LARGE" || e.Message != "File size (2147483648) is greater than 2 GiB" {
		t.Fatalf("Get huge error = %#v", err)
	}
	assets, err := NewNodePluginSDKAssetStore(root)
	if err != nil {
		t.Fatal(err)
	}
	_, err = assets.ReadAsset(context.Background(), "huge.tgz")
	if e, ok := err.(*httpx.SystemError); !ok || e.Name != "RangeError" || e.Code != "ERR_FS_FILE_TOO_LARGE" || e.Message != "File size (2147483648) is greater than 2 GiB" {
		t.Fatalf("ReadAsset huge error = %#v", err)
	}
}

func TestFileStoreRanges(t *testing.T) {
	ctx := t.Context()
	s, err := NewFsFileStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	data := make([]byte, 150<<10)
	for i := range data {
		data[i] = byte(i % 251)
	}
	if err := s.Put(ctx, "file", data); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		offset, length int64
		want           []byte
	}{
		{30737, 81925, data[30737 : 30737+81925]},
		{10, 0, []byte{}},
		{153598, 8, data[153598:]},
		{153610, 2, []byte{}},
	} {
		got, err := s.GetRange(ctx, "file", tc.offset, tc.length)
		if err != nil || got == nil || !bytes.Equal(got, tc.want) {
			t.Fatalf("GetRange(%d,%d): %d bytes, %v", tc.offset, tc.length, len(got), err)
		}
		r, err := s.GetStreamRange(ctx, "file", tc.offset, tc.length)
		if err != nil || r == nil {
			t.Fatalf("GetStreamRange: %v, %v", r, err)
		}
		buf := make([]byte, len(data))
		var all []byte
		for {
			n, err := r.Read(buf)
			if n > 65536 {
				t.Fatalf("chunk size %d", n)
			}
			all = append(all, buf[:n]...)
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		if !bytes.Equal(all, tc.want) {
			t.Fatalf("stream(%d,%d): %d bytes", tc.offset, tc.length, len(all))
		}
		if err := r.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if b, e := s.GetRange(ctx, "missing", 0, 0); b != nil || e != nil {
		t.Fatalf("missing: %v %v", b, e)
	}
	if r, e := s.GetStreamRange(ctx, "missing", 0, 0); r != nil || e != nil {
		t.Fatalf("missing stream: %v %v", r, e)
	}
	for _, tc := range []struct {
		offset, length int64
		msg            string
	}{
		{-1, -1, "FileStore: invalid byte range offset (-1)"},
		{0, -1, "FileStore: invalid byte range length (-1)"},
		{1 << 53, 0, "FileStore: invalid byte range offset (9007199254740992)"},
		{0, 1 << 53, "FileStore: invalid byte range length (9007199254740992)"},
		{1<<53 - 1, 1, "FileStore: byte range exceeds safe integer bounds (9007199254740991+1)"},
	} {
		_, e := s.GetRange(ctx, "missing", tc.offset, tc.length)
		_, se := s.GetStreamRange(ctx, "missing", tc.offset, tc.length)
		if e == nil || e.Error() != tc.msg || se == nil || se.Error() != tc.msg {
			t.Fatalf("expected %q, got %v, %v", tc.msg, e, se)
		}
	}
}
