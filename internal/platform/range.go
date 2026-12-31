package platform

import (
	"context"
	"io"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// RangedFileStore supports byte ranges without fetching the entire object.
type RangedFileStore interface {
	FileStore
	GetRange(context.Context, string, int64, int64) ([]byte, error)
	GetStreamRange(context.Context, string, int64, int64) (io.ReadCloser, error)
}

func ValidateByteRange(offset, length int64) error {
	const maxSafe = 1<<53 - 1
	switch {
	case offset < 0 || offset > maxSafe:
		return jsonx.RangeErrorf("FileStore: invalid byte range offset (%d)", offset)
	case length < 0 || length > maxSafe:
		return jsonx.RangeErrorf("FileStore: invalid byte range length (%d)", length)
	case offset+length > maxSafe:
		return jsonx.RangeErrorf("FileStore: byte range exceeds safe integer bounds (%d+%d)", offset, length)
	}
	return nil
}

func GetRange(ctx context.Context, store jsonx.BlobStore, key string, offset, length int64) ([]byte, error) {
	if s, ok := store.(RangedFileStore); ok {
		return s.GetRange(ctx, key, offset, length)
	}
	if err := ValidateByteRange(offset, length); err != nil {
		return nil, err
	}
	data, err := store.Get(ctx, key)
	if err != nil || data == nil {
		return nil, err
	}
	end := min(offset+length, int64(len(data)))
	return data[min(offset, end):end], nil
}

func GetStreamRange(ctx context.Context, store jsonx.BlobStore, key string, offset, length int64) (io.ReadCloser, error) {
	if s, ok := store.(RangedFileStore); ok {
		return s.GetStreamRange(ctx, key, offset, length)
	}
	if err := ValidateByteRange(offset, length); err != nil {
		return nil, err
	}
	stream, err := store.GetStream(ctx, key)
	if err != nil || stream == nil {
		return nil, err
	}
	return &rangeReader{ReadCloser: stream, skip: offset, left: length}, nil
}

type rangeReader struct {
	io.ReadCloser
	skip, left int64
}

func (r *rangeReader) Read(p []byte) (int, error) {
	if r.left == 0 {
		return 0, io.EOF
	}
	if r.skip > 0 {
		n, err := io.CopyN(io.Discard, r.ReadCloser, r.skip)
		r.skip -= n
		if err != nil {
			return 0, err
		}
	}
	n, err := r.ReadCloser.Read(p[:min(int64(len(p)), r.left)])
	r.left -= int64(n)
	return n, err
}
