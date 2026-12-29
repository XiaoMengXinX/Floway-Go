package jsonx

import (
	"context"
	"io"
	"strconv"
	"strings"
	"testing"
)

type spillTraceHash struct{ calls []string }

func (h *spillTraceHash) UpdateBytes(p []byte) error {
	h.calls = append(h.calls, "bytes:"+string(p))
	return nil
}
func (h *spillTraceHash) UpdateUTF8(text string) error {
	h.calls = append(h.calls, "text:"+text)
	return nil
}
func (h *spillTraceHash) Digest() string { return strings.Join(h.calls, "|") }

func spillRuns(t *testing.T, threshold int, runs ...string) (Value, map[string]string) {
	t.Helper()
	files := map[string]string{}
	next := 0
	s := newSpillText(t.Context(), SpillOptions{
		ThresholdBytes:  &threshold,
		AllocateFileKey: func(encoding BlobEncoding) (string, error) { next++; return strconv.Itoa(next), nil },
		NewTextHasher:   func() TextHasher { return new(spillTraceHash) },
		Store: blobUploadFunc(func(_ context.Context, key string, r io.Reader) error {
			data, err := io.ReadAll(r)
			files[key] = string(data)
			return err
		}),
	})
	for _, run := range runs {
		if err := s.write(run); err != nil {
			s.abort(err)
			t.Fatal(err)
		}
	}
	v, err := s.finish()
	if err != nil {
		s.abort(err)
		t.Fatal(err)
	}
	return v, files
}

func TestSpillTextPrefixes(t *testing.T) {
	limit := "DaTa:" + strings.Repeat("😀", 125)
	scheme := strings.Repeat("a", 64)
	for input, want := range map[string]string{
		limit + ",body": limit + ",", limit + "x,body": "DaTa:", scheme + "://test": scheme + "://", scheme + "a://test": "",
		"a.B+7-:///etc": "a.B+7-://", "9abc:": "", " http://": "", "Z:/one": "Z:",
	} {
		if got := ExtractInlineURLPrefix(input); got != want {
			t.Errorf("%q: got %q want %q", input, got, want)
		}
	}
}

func TestSpillTextDecisions(t *testing.T) {
	const header = "DaTa:image/x+y;;k=v;BASE64,"
	lone := FromUTF16([]uint16{0xd800})
	for _, tt := range []struct {
		name string
		runs []string
		want []string
	}{
		{"empty", []string{""}, nil},
		{"short", []string{"中"}, []string{"中"}},
		{"short header", []string{"data:"}, []string{"utf8:data:"}},
		{"partial scheme", []string{"data", ":x/y;base64,QUJD"}, []string{"base64-binary:u\xabZ", "utf8::x/y;base64,QUJD"}},
		{"waiting", []string{header, "QQ", "=", "="}, []string{header, "base64-binary:A"}},
		{"short payload", []string{header, "QQ"}, []string{header, "utf8:QQ"}},
		{"invalid mime", []string{"data:;base64,QUJD"}, []string{"data:;base64,", "utf8:QUJD"}},
		{"internal padding", []string{"QUJDQQ=", "=QUJD"}, []string{"base64-binary:ABC", "utf8:QQ==QUJD"}},
		{"padding", []string{"QUJDQQ=", "=", "QUJD"}, []string{"base64-binary:ABCA", "utf8:QUJD"}},
		{"unused bits", []string{"QUJDAB=="}, []string{"utf8:QUJDAB=="}},
		{"invalid segment", []string{"QUJD", "REVGAB=="}, []string{"base64-binary:ABC", "utf8:REVGAB=="}},
		{"unicode remainder", []string{"QUJD", "REVG😀"}, []string{"base64-binary:ABCDEF", "utf8:😀"}},
		{"short invalid", []string{"QUJD", "AB=", "+"}, []string{"base64-binary:ABC", "utf8:AB=+"}},
		{"carry", []string{"QUJD", "QQ="}, []string{"base64-binary:ABC", "QQ="}},
		{"surrogate", []string{"QUJDQ" + lone + "QUJD"}, []string{"base64-binary:ABC", "Q" + lone, "utf8:QUJD"}},
		{"waiting surrogate", []string{header + "Q", lone + "a"}, []string{header + "Q" + lone + "a"}},
		{"url", []string{"HtTp://x"}, []string{"HtTp://", "utf8:x"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			v, files := spillRuns(t, 4, tt.runs...)
			chunks := []LazyChunk{}
			if lazy, ok := v.(LazyText); ok {
				chunks = lazy.Chunks()
			} else if v != "" {
				chunks = append(chunks, InlineChunk(v.(string)))
			}
			if len(chunks) != len(tt.want) {
				t.Fatalf("chunks %#v files %q", chunks, files)
			}
			for i, c := range chunks {
				got := c.Text
				if b := c.Blob; b != nil {
					got = string(b.Encoding) + ":" + files[b.FileKey]
				}
				if got != tt.want[i] {
					t.Errorf("chunk %d got %q want %q", i, got, tt.want[i])
				}
			}
		})
	}
}

func TestSpillTextLengthsAndHash(t *testing.T) {
	head := strings.Repeat("!", 65535) + "😀"
	tail := "\n\t\f\b\r\"\\\x01中"
	v, files := spillRuns(t, 4, head[:4], head[4:]+tail)
	b := v.(LazyText).Chunks()[0].Blob
	n := int64(len(head + tail))
	if files[b.FileKey] != head+tail || b.RawByteLength != n || b.TextByteLength != n || b.JSONEscapedByteLength != n+12 || b.TextHash != "bytes:"+head+"|bytes:"+tail {
		t.Fatal("unexpected UTF-8 metadata or hash blocks")
	}
	first := strings.Repeat("QUJD", 16385)
	next := strings.Repeat("REVG", 16384)
	v, _ = spillRuns(t, 4, first+"Q", "Q==")
	b = v.(LazyText).Chunks()[0].Blob
	if b.TextHash != "text:"+first+"|text:QQ==" || b.RawByteLength != 16385*3+1 || b.TextByteLength != int64(len(first)+4) || b.JSONEscapedByteLength != b.TextByteLength {
		t.Fatal("unexpected binary metadata or hash blocks")
	}
	v, _ = spillRuns(t, 4, "QUJD", next+"QUJD")
	if v.(LazyText).Chunks()[0].Blob.TextHash != "text:QUJD|text:"+next+"|text:QUJD" {
		t.Fatal("unexpected binary segmentation")
	}
}
