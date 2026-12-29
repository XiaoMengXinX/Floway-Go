package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

const (
	readChunkSize   = 65536
	maxReadFileSize = 1<<31 - 1
)

func fileTooLarge(size int64) error {
	return &httpx.SystemError{
		Name:    "RangeError",
		Code:    "ERR_FS_FILE_TOO_LARGE",
		Message: fmt.Sprintf("File size (%d) is greater than 2 GiB", size),
	}
}

// nodeInspectString renders a string as Node.js util.inspect does.
func nodeInspectString(s string) string {
	units := jsonx.UTF16Units(s)
	quote := uint16('\'')
	hasSingle, hasDouble, hasBacktick, hasInterpolation := false, false, false, false
	for i, u := range units {
		switch u {
		case '\'':
			hasSingle = true
		case '"':
			hasDouble = true
		case '`':
			hasBacktick = true
		case '$':
			if i+1 < len(units) && units[i+1] == '{' {
				hasInterpolation = true
			}
		}
	}
	escapeSingle := true
	if hasSingle {
		if !hasDouble {
			quote = '"'
			escapeSingle = false
		} else if !hasBacktick && !hasInterpolation {
			quote = '`'
			escapeSingle = false
		}
	}
	hex := func(u uint16) string {
		const digits = "0123456789abcdef"
		if u < 0x100 {
			return string([]byte{'\\', 'x', digits[u>>4], digits[u&0xf]})
		}
		return string([]byte{'\\', 'u', digits[(u>>12)&0xf], digits[(u>>8)&0xf], digits[(u>>4)&0xf], digits[u&0xf]})
	}
	out := make([]uint16, 0, len(units)+2)
	out = append(out, uint16(quote))
	for i := 0; i < len(units); i++ {
		u := units[i]
		switch {
		case u == '\'' && escapeSingle:
			out = append(out, '\\', '\'')
		case u == '\\':
			out = append(out, '\\', '\\')
		case u < 0x20 || (u > 0x7e && u < 0xa0):
			switch u {
			case '\b':
				out = append(out, '\\', 'b')
			case '\t':
				out = append(out, '\\', 't')
			case '\n':
				out = append(out, '\\', 'n')
			case '\f':
				out = append(out, '\\', 'f')
			case '\r':
				out = append(out, '\\', 'r')
			default:
				for _, c := range hex(u) {
					out = append(out, uint16(c))
				}
			}
		case u >= 0xd800 && u <= 0xdbff:
			if i+1 < len(units) && units[i+1] >= 0xdc00 && units[i+1] <= 0xdfff {
				out = append(out, u, units[i+1])
				i++
			} else {
				for _, c := range hex(u) {
					out = append(out, uint16(c))
				}
			}
		case u >= 0xdc00 && u <= 0xdfff:
			for _, c := range hex(u) {
				out = append(out, uint16(c))
			}
		default:
			out = append(out, u)
		}
	}
	out = append(out, uint16(quote))
	return jsonx.FromUTF16(out)
}

func nodeMkdirAll(path string) error {
	err := os.Mkdir(path, 0777)
	if err == nil {
		return nil
	}
	if errors.Is(err, syscall.ENOENT) {
		parent := filepath.Dir(path)
		if parent != path {
			if parentErr := nodeMkdirAll(parent); parentErr != nil {
				var parentPathErr *os.PathError
				if errors.As(parentErr, &parentPathErr) && parentPathErr.Op == "mkdir" && errors.Is(parentPathErr.Err, syscall.ENOENT) {
					return &os.PathError{Op: "mkdir", Path: parentPathErr.Path, Err: syscall.ENOTDIR}
				}
				return parentErr
			}
			if err = os.Mkdir(path, 0777); err == nil {
				return nil
			}
		}
	}
	return resolveMkdirEEXIST(path, err)
}

func nodeMkdirAllSync(path string) error {
	err := os.Mkdir(path, 0777)
	if err == nil {
		return nil
	}
	if errors.Is(err, syscall.ENOENT) {
		parent := filepath.Dir(path)
		if parent != path {
			if parentErr := nodeMkdirAllSync(parent); parentErr != nil {
				var parentPathErr *os.PathError
				if errors.As(parentErr, &parentPathErr) && parentPathErr.Op == "mkdir" && errors.Is(parentPathErr.Err, syscall.ENOENT) {
					return err
				}
				return parentErr
			}
			if err = os.Mkdir(path, 0777); err == nil {
				return nil
			}
		}
	}
	return resolveMkdirEEXIST(path, err)
}

func resolveMkdirEEXIST(path string, err error) error {
	if !errors.Is(err, syscall.EEXIST) {
		return err
	}
	info, statErr := os.Stat(path)
	switch {
	case statErr == nil && info.IsDir():
		return nil
	case errors.Is(statErr, syscall.ELOOP):
		return &os.PathError{Op: "mkdir", Path: path, Err: syscall.ELOOP}
	case errors.Is(statErr, syscall.ENOENT):
		return &os.PathError{Op: "mkdir", Path: path, Err: syscall.ENOENT}
	}
	return err
}

type readHandle interface {
	io.ReaderAt
	io.Closer
}

type FsFileStore struct {
	root      string
	mkdir     func(string) error
	openRead  func(string) (readHandle, error)
	openWrite func(string) (io.WriteCloser, error)
	remove    func(string) error
}

func fileError(err error) error {
	p, ok := errors.AsType[*os.PathError](err)
	if !ok {
		return err
	}
	name, code, why := "Error", "", ""
	switch {
	case strings.ContainsRune(p.Path, 0):
		quoted := nodeInspectString(p.Path)
		if jsonx.UTF16Len(quoted) > 128 {
			quoted = jsonx.Slice(quoted, 0, 128) + "..."
		}
		return &httpx.SystemError{Name: "TypeError", Code: "ERR_INVALID_ARG_VALUE", Message: "The argument 'path' must be a string, Uint8Array, or URL without null bytes. Received " + quoted, Cause: err}
	case errors.Is(err, syscall.EISDIR):
		code, why = "EISDIR", "illegal operation on a directory"
	case errors.Is(err, syscall.ENOTDIR):
		code, why = "ENOTDIR", "not a directory"
	case errors.Is(err, syscall.EEXIST):
		code, why = "EEXIST", "file already exists"
	case errors.Is(err, syscall.ENOENT):
		code, why = "ENOENT", "no such file or directory"
	case errors.Is(err, syscall.ELOOP):
		code, why = "ELOOP", "too many symbolic links encountered"
	case errors.Is(err, syscall.ENAMETOOLONG):
		code, why = "ENAMETOOLONG", "name too long"
	case errors.Is(err, syscall.EACCES):
		code, why = "EACCES", "permission denied"
	default:
		return err
	}
	op := p.Op
	if op == "remove" {
		op = "unlink"
	}
	msg := code + ": " + why + ", " + op
	if p.Op != "read" {
		msg += " '" + p.Path + "'"
	}
	return &httpx.SystemError{Name: name, Code: code, Message: msg, Cause: err}
}

func NewFsFileStore(root string) (*FsFileStore, error) {
	path, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	s := &FsFileStore{
		root:      path,
		mkdir:     func(p string) error { return fileError(nodeMkdirAll(p)) },
		openRead:  func(p string) (readHandle, error) { return os.Open(p) },
		openWrite: func(p string) (io.WriteCloser, error) { return os.Create(p) },
		remove: func(p string) error {
			info, err := os.Lstat(p)
			if err != nil {
				return err
			}
			if info.IsDir() {
				return &httpx.SystemError{Name: "SystemError", Code: "ERR_FS_EISDIR", Message: "Path is a directory: rm returned EISDIR (is a directory) " + p}
			}
			return os.Remove(p)
		},
	}
	if err = fileError(nodeMkdirAllSync(path)); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *FsFileStore) pathFor(key string) (string, error) {
	if filepath.IsAbs(key) {
		return "", fmt.Errorf("FsFileStore: absolute keys are not supported (%s)", key)
	}
	path := filepath.Join(s.root, filepath.FromSlash(jsonx.ToWellFormed(key)))
	if path != s.root && !strings.HasPrefix(path, s.root+string(filepath.Separator)) {
		return "", fmt.Errorf("FsFileStore: key escapes root (%s)", key)
	}
	return path, nil
}

func (s *FsFileStore) Put(ctx context.Context, key string, data []byte) error {
	path, err := s.pathFor(key)
	if err != nil {
		return err
	}
	if err = s.mkdir(filepath.Dir(path)); err != nil {
		return err
	}
	return fileError(os.WriteFile(path, data, 0666))
}

func (s *FsFileStore) Get(ctx context.Context, key string) ([]byte, error) {
	path, err := s.pathFor(key)
	if err != nil {
		return nil, err
	}
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fileError(err)
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, fileError(err)
	}
	if info.Size() > maxReadFileSize {
		_ = file.Close()
		return nil, fileTooLarge(info.Size())
	}
	data, err := io.ReadAll(file)
	closeErr := file.Close()
	if err != nil {
		return nil, fileError(err)
	}
	if closeErr != nil {
		return nil, fileError(closeErr)
	}
	return data, nil
}

func (s *FsFileStore) DeleteKeys(ctx context.Context, keys []string) error {
	paths := make([]string, len(keys))
	var firstErr error
	for i, key := range keys {
		path, err := s.pathFor(key)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		paths[i] = path
	}
	done := make(chan error, len(keys))
	for i := range keys {
		if paths[i] == "" {
			continue
		}
		go func(path string) {
			err := s.remove(path)
			if errors.Is(err, os.ErrNotExist) {
				err = nil
			}
			done <- fileError(err)
		}(paths[i])
	}
	if firstErr != nil {
		return firstErr
	}
	for i := range keys {
		if paths[i] == "" {
			continue
		}
		if err := <-done; err != nil {
			return err
		}
	}
	return nil
}

// Stream sources backed by Web Streams acquire an exclusive reader.
type chunkSource interface {
	Acquire() error
	Release()
	ReadChunk() (any, error)
	Cancel(error) error
}

func (s *FsFileStore) PutStream(ctx context.Context, key string, content io.Reader) (err error) {
	path, err := s.pathFor(key)
	if err != nil {
		return err
	}
	src, _ := content.(chunkSource)
	if src != nil {
		if err = src.Acquire(); err != nil {
			return err
		}
	}
	var out io.WriteCloser
	defer func() {
		if src != nil {
			if err != nil {
				_ = src.Cancel(err)
			}
			src.Release()
		} else if err != nil {
			if closer, ok := content.(io.Closer); ok {
				_ = closer.Close()
			}
		}
		if out != nil {
			if closeErr := out.Close(); err == nil {
				err = fileError(closeErr)
			}
			if err != nil {
				_ = s.remove(path)
			}
		}
	}()
	if err = s.mkdir(filepath.Dir(path)); err != nil {
		return err
	}
	w, err := s.openWrite(path)
	if err != nil {
		return fileError(err)
	}
	out = w
	buf := make([]byte, readChunkSize)
	for {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		var data []byte
		var readErr error
		if src != nil {
			var chunk any
			chunk, readErr = src.ReadChunk()
			if readErr == nil {
				var ok bool
				data, ok = chunk.([]byte)
				if !ok {
					return jsonx.TypeErrorf("FsFileStore: putStream yielded a non-Uint8Array chunk")
				}
			}
		} else {
			var n int
			n, readErr = content.Read(buf)
			data = buf[:n]
		}
		for len(data) > 0 {
			n, e := out.Write(data)
			if e != nil {
				return fileError(e)
			}
			if n == 0 {
				return fmt.Errorf("FsFileStore: short write for key=%s", key)
			}
			data = data[n:]
		}
		if readErr == io.EOF {
			return nil
		}
		if readErr != nil {
			return readErr
		}
	}
}

type fileReader struct {
	mu                  sync.Mutex
	cancelled           atomic.Bool
	file                readHandle
	position, remaining int64
	stop                func() bool
	closeErr            error
}

func (s *FsFileStore) GetRange(ctx context.Context, key string, offset, length int64) ([]byte, error) {
	if err := platform.ValidateByteRange(offset, length); err != nil {
		return nil, err
	}
	file, err := s.openKey(key)
	if err != nil || file == nil {
		return nil, err
	}
	data := make([]byte, length)
	filled := 0
	for filled < len(data) {
		n, err := file.ReadAt(data[filled:], offset+int64(filled))
		filled += n
		if err != nil && err != io.EOF {
			_ = file.Close()
			return nil, fileError(err)
		}
		if n == 0 {
			break
		}
	}
	if err := file.Close(); err != nil {
		return nil, fileError(err)
	}
	return data[:filled], nil
}

func (s *FsFileStore) openKey(key string) (readHandle, error) {
	path, err := s.pathFor(key)
	if err != nil {
		return nil, err
	}
	file, err := s.openRead(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fileError(err)
	}
	return file, nil
}

func (s *FsFileStore) GetStream(ctx context.Context, key string) (io.ReadCloser, error) {
	return s.openStream(ctx, key, 0, -1)
}

func (s *FsFileStore) GetStreamRange(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	if err := platform.ValidateByteRange(offset, length); err != nil {
		return nil, err
	}
	return s.openStream(ctx, key, offset, length)
}

func (s *FsFileStore) openStream(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	file, err := s.openKey(key)
	if err != nil || file == nil {
		return nil, err
	}
	r := &fileReader{file: file, position: offset, remaining: length}
	if length == 0 {
		if err := file.Close(); err != nil {
			return nil, fileError(err)
		}
		r.file = nil
		return r, nil
	}
	r.mu.Lock()
	r.stop = context.AfterFunc(ctx, func() { _ = r.Close() })
	r.mu.Unlock()
	return r, nil
}

func (r *fileReader) closeLocked() error {
	if r.file != nil {
		r.stop()
		r.closeErr = fileError(r.file.Close())
		r.file = nil
	}
	return r.closeErr
}

func (r *fileReader) Close() error {
	r.cancelled.Store(true)
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.closeLocked()
}

func (r *fileReader) Read(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.file == nil || r.cancelled.Load() {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	size := min(len(p), readChunkSize)
	if r.remaining >= 0 {
		size = min(size, int(r.remaining))
	}
	n, err := r.file.ReadAt(p[:size], r.position)
	r.position += int64(n)
	if r.remaining >= 0 {
		r.remaining -= int64(n)
	}
	if n > 0 && err == io.EOF {
		err = nil
	}
	if r.cancelled.Load() {
		return 0, io.EOF
	}
	if err != nil || n == 0 || r.remaining == 0 {
		closeErr := r.closeLocked()
		if err != nil && err != io.EOF {
			return n, fileError(err)
		}
		if closeErr != nil {
			return n, closeErr
		}
		if n == 0 {
			return 0, io.EOF
		}
	}
	return n, nil
}
