package jsonx_test

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type prefixStore struct {
	jsonx.BlobStore
	data   []byte
	err    error
	length int64
	calls  int
}

func (s *prefixStore) Get(_ context.Context, key string) ([]byte, error) {
	s.calls++
	return s.data, s.err
}

func (s *prefixStore) GetRange(ctx context.Context, key string, offset, length int64) ([]byte, error) {
	if offset != 0 || key != "k" {
		return nil, errors.New("unexpected blob range")
	}
	s.length = length
	data, err := s.Get(ctx, key)
	return data[:min(int64(len(data)), length)], err
}

func prefixChunk(enc jsonx.BlobEncoding, n int) jsonx.LazyChunk {
	text := n
	if enc == jsonx.BlobBase64Binary {
		text = (n + 2) / 3 * 4
	}
	return jsonx.BlobChunk(jsonx.BlobRef{FileKey: "k", Encoding: enc, RawByteLength: int64(n), TextByteLength: int64(text), JSONEscapedByteLength: int64(text)})
}

func TestReadLazyTextPrefix(t *testing.T) {
	const utf = jsonx.BlobUTF8
	const binary = jsonx.BlobBase64Binary
	a := strings.Repeat("a", 20)
	for _, tc := range []struct {
		enc          jsonx.BlobEncoding
		inline, data string
		budget       float64
		want         string
		length       int64
	}{
		{utf, "", a + "😀" + strings.Repeat("x", 100), 21, a + "😀", 64},
		{utf, "", strings.Repeat("字", 10), 7, strings.Repeat("字", 7), 22},
		{utf, "", "a😀b", 1, "a", 4},
		{utf, "", "😀b", 1, "😀", 4},
		{utf, "", "\ufeffabc", 1, "\ufeff", 4},
		{utf, "a", "😀b", 2, "a😀", 4},
		{utf, "", "😀b", 1<<53 - 1, "😀b", 5},
		{binary, "", "abcdefgh", 5, "YWJjZ", 6},
		{binary, "", "ab", 3, "YWI", 2},
		{binary, "", "ab", 10, "YWI=", 2},
		{binary, "data:image/png;base64,", "abcdefgh", 27, "data:image/png;base64,YWJjZ", 6},
	} {
		s := &prefixStore{data: []byte(tc.data)}
		text := jsonx.NewText(jsonx.InlineChunk(tc.inline), prefixChunk(tc.enc, len(tc.data)))
		got, err := jsonx.ReadLazyTextPrefix(t.Context(), text, s, tc.budget)
		if err != nil || got != tc.want || s.calls != 1 || s.length != tc.length {
			t.Errorf("%+v: got %q, %v reads=%d length=%d", tc, got, err, s.calls, s.length)
		}
	}
	lone := jsonx.FromUTF16([]uint16{0xd800})
	for _, v := range []jsonx.Value{"a😀b", jsonx.NewText(jsonx.InlineChunk("a😀b"), prefixChunk(utf, 8))} {
		got, err := jsonx.ReadLazyTextPrefix(t.Context(), v, nil, 2)
		if got != "a😀" || err != nil {
			t.Fatal(got, err)
		}
	}
	text := jsonx.NewText(prefixChunk(utf, 0), jsonx.InlineChunk(lone), prefixChunk(utf, 1))
	got, err := jsonx.ReadLazyTextPrefix(t.Context(), text, nil, 1)
	if got != lone || err != nil {
		t.Fatal(got, err)
	}
	for _, budget := range []float64{0, math.Copysign(0, -1)} {
		if got, err := jsonx.ReadLazyTextPrefix(t.Context(), text, nil, budget); got != "" || err != nil {
			t.Fatal(got, err)
		}
	}
}

func TestLazyTextPrefixErrors(t *testing.T) {
	for _, budget := range []float64{-1, 0.5, math.Inf(1), math.NaN(), 1 << 53} {
		_, err := jsonx.ReadLazyTextPrefix(t.Context(), "", nil, budget)
		if !errors.As(err, new(*jsonx.RangeError)) || err.Error() != "Invalid maxChars for readLazyTextPrefix: "+jsonx.FormatFloat(budget) {
			t.Fatal(err)
		}
	}
	cause := errors.New("read")
	for _, tc := range []struct {
		store   jsonx.BlobStore
		message string
		cause   error
	}{
		{nil, "Cannot unspill LazyText without a fileStore", nil},
		{&prefixStore{}, "External lazy-text blob missing: k", nil},
		{&prefixStore{err: cause}, "Failed to read external lazy-text blob: k", cause},
		{&prefixStore{data: []byte("abc")}, "External lazy-text blob truncated: k (expected at least 4 bytes, got 3)", nil},
	} {
		_, err := jsonx.ReadLazyTextPrefix(t.Context(), jsonx.NewText(prefixChunk(jsonx.BlobUTF8, 5)), tc.store, 1)
		if !errors.As(err, new(*jsonx.LazyTextBlobError)) || err.Error() != tc.message || errors.Unwrap(err) != tc.cause {
			t.Fatal(err)
		}
	}
	for _, data := range []string{"a\xffbcd", "a\xe4\xb8"} {
		_, err := jsonx.ReadLazyTextPrefix(t.Context(), jsonx.NewText(prefixChunk(jsonx.BlobUTF8, len(data))), &prefixStore{data: []byte(data)}, 1)
		if !errors.As(err, new(*jsonx.TypeError)) {
			t.Fatal(err)
		}
	}
}

func TestLazyBase64Bytes(t *testing.T) {
	for _, tc := range []struct {
		inline, data string
		enc          jsonx.BlobEncoding
		length       int64
	}{
		{"", "abcdefghi", jsonx.BlobBase64Binary, 5},
		{"YWJj", "defghi", jsonx.BlobBase64Binary, 3},
		{"YWJj", "ZGVmZ2hp", jsonx.BlobUTF8, 4},
	} {
		s := &prefixStore{data: []byte(tc.data)}
		text := jsonx.NewText(jsonx.InlineChunk(tc.inline), prefixChunk(tc.enc, len(tc.data))).(jsonx.LazyText)
		prefix, err := jsonx.ReadLazyBase64PrefixBytes(t.Context(), text, s, 5)
		if err != nil || string(prefix) != "abcde" || s.calls != 1 || s.length != tc.length {
			t.Fatal(tc, string(prefix), err, s)
		}
		full, err := jsonx.ReadLazyBase64Bytes(t.Context(), text, s)
		if err != nil || string(full) != "abcdefghi" || s.calls != 2 {
			t.Fatal(tc, string(full), err, s)
		}
	}
}

func TestLazyTextChunkSnapshot(t *testing.T) {
	source := prefixChunk(jsonx.BlobUTF8, 5)
	value := jsonx.NewText(jsonx.InlineChunk("ab"), source).(jsonx.LazyText)
	source.Blob.FileKey = "input"
	snapshot := value.Chunks()
	snapshot[0].Text = "cd"
	snapshot[1].Blob.FileKey = "output"
	chunks := value.Chunks()
	if chunks[0].Text != "ab" || chunks[1].Blob.FileKey != "k" {
		t.Fatal(chunks)
	}
}

type excessStore struct{ *prefixStore }

func (s excessStore) GetRange(ctx context.Context, key string, offset, length int64) ([]byte, error) {
	return s.Get(ctx, key)
}

func TestLazyPrefixValidatesReturnedRange(t *testing.T) {
	store := excessStore{&prefixStore{data: []byte("abcd\xff")}}
	_, err := jsonx.ReadLazyTextPrefix(t.Context(), jsonx.NewText(prefixChunk(jsonx.BlobUTF8, 5)), store, 1)
	if !errors.As(err, new(*jsonx.TypeError)) {
		t.Fatal(err)
	}
	store.data = []byte("abcde")
	_, err = jsonx.ReadLazyTextPrefix(t.Context(), jsonx.NewText(prefixChunk(jsonx.BlobBase64Binary, 8)), store, 5)
	if !errors.As(err, new(*jsonx.LazyTextBlobError)) || err.Error() != "External lazy-text blob truncated: k (expected at least 6 bytes, got 5)" {
		t.Fatal(err)
	}
}
