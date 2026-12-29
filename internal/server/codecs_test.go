package server

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestZstdTrailingData(t *testing.T) {
	frame := compressZstd([]byte("hi"))
	other := compressZstd([]byte("yo"))
	cases := []struct {
		name  string
		parts [][]byte
		want  string
		err   string
	}{
		{"junk", [][]byte{frame, []byte("junk")}, "hi", ""},
		{"concatenated", [][]byte{frame, other}, "hiyo", ""},
		{"junkThenFrame", [][]byte{frame, []byte("junk"), other}, "hi", ""},
		{"prefix1", [][]byte{frame, {0x28}}, "hi", ""},
		{"prefix2", [][]byte{frame, {0x28, 0xb5}}, "hi", ""},
		{"prefix3", [][]byte{frame, {0x28, 0xb5, 0x2f}}, "hi", ""},
		{"prefixThenFrame", [][]byte{frame, {0x28, 0xb5, 0x2f}, other}, "hi", ""},
		{"magicEOF", [][]byte{frame, {0x28, 0xb5, 0x2f, 0xfd}}, "hi", "Z_BUF_ERROR"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var readers []io.Reader
			for _, p := range tc.parts {
				readers = append(readers, bytes.NewReader(p))
			}
			r, err := NodeHTTPContentDecoders[1].Decode(io.NopCloser(io.MultiReader(readers...)))
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			got, err := io.ReadAll(r)
			if string(got) != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
			if tc.err == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
			} else {
				system, ok := err.(*httpx.SystemError)
				if !ok || system.Code != tc.err {
					t.Fatalf("got error %v, want %s", err, tc.err)
				}
			}
		})
	}
}

func TestContentCodecs(t *testing.T) {
	nodeVectors(t, "contentCoding", func(c *testvec.Case) {
		if len(c.Args()) == 0 {
			var names []string
			if c.Field("symbol") == "nodeHttpContentEncoders" {
				for _, e := range NodeHTTPContentEncoders {
					names = append(names, e.Coding)
				}
			} else {
				for _, d := range NodeHTTPContentDecoders {
					names = append(names, d.Coding)
				}
			}
			c.Check(names, nil)
			return
		}
		for _, e := range NodeHTTPContentEncoders {
			if e.Coding == c.Arg(0) {
				c.Diff("reference", c.Field("reference"), e.Encode(c.Arg(1).([]byte)))
				return
			}
		}
		c.Fatal("unregistered encoder")
	})
	nodeVectors(t, "decode", func(c *testvec.Case) {
		var blocks []io.Reader
		for _, v := range c.Arg(1).(*jsonx.Array).All() {
			blocks = append(blocks, bytes.NewReader(v.([]byte)))
		}
		for _, d := range NodeHTTPContentDecoders {
			if d.Coding != c.Arg(0) {
				continue
			}
			r, err := d.Decode(io.NopCloser(io.MultiReader(blocks...)))
			if err != nil {
				c.Fatal(err)
			}
			defer r.Close()
			b, err := io.ReadAll(r)
			if c.Raw.Has("beforeError") {
				c.Diff("beforeError", c.Field("beforeError"), b)
			}
			c.Check(b, err)
			return
		}
		c.Fatal("unregistered decoder")
	})
}

func TestDynamicCodecRoundTrip(t *testing.T) {
	nodeVectors(t, "contentCoding", func(c *testvec.Case) {
		if len(c.Args()) == 0 {
			return
		}
		data := c.Arg(1).([]byte)
		for _, e := range NodeHTTPContentEncoders {
			if e.Coding != c.Arg(0) {
				continue
			}
			for _, d := range httpx.ExtendedContentDecoders() {
				if d.Coding != e.Coding {
					continue
				}
				r, err := d.Decode(io.NopCloser(bytes.NewReader(e.Encode(data))))
				if err != nil {
					c.Fatal(err)
				}
				defer r.Close()
				got, err := io.ReadAll(r)
				if err != nil {
					c.Fatal(err)
				}
				c.Diff("decoded", data, got)
				return
			}
		}
		c.Fatal("missing codec")
	})
}

func TestZstdWindowedFrames(t *testing.T) {
	data := bytes.Repeat([]byte("streaming response body"), 100000)
	stream := append(compressZstd(data), compressZstd([]byte("end"))...)
	r, err := NodeHTTPContentDecoders[1].Decode(io.NopCloser(bytes.NewReader(stream)))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	got, err := io.ReadAll(r)
	if err != nil || !bytes.Equal(got, append(data, "end"...)) {
		t.Fatalf("decoded %d bytes, error %v", len(got), err)
	}
}

func TestContentDecoderClose(t *testing.T) {
	for _, d := range NodeHTTPContentDecoders {
		t.Run(d.Coding, func(t *testing.T) {
			src, w := io.Pipe()
			defer w.Close()
			r, err := d.Decode(src)
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() {
				_, err := r.Read(make([]byte, 1))
				done <- err
			}()
			if _, err := w.Write([]byte{0x28}); err != nil {
				t.Fatal(err)
			}
			if err := r.Close(); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != io.ErrClosedPipe {
				t.Fatalf("read error = %v, want io.ErrClosedPipe", err)
			}
			if _, err := r.Read(make([]byte, 1)); err != io.EOF {
				t.Fatalf("read after Close = %v, want EOF", err)
			}
		})
	}
}

func TestModelCatalogCompression(t *testing.T) {
	data := []byte("[" + strings.Repeat("{\"id\":\"m\",\"object\":\"model\",\"owned_by\":\"provider\"},", 100) + "{}]")
	for _, codec := range NodeHTTPContentEncoders {
		compressed := codec.Encode(data)
		if len(compressed) >= len(data) {
			t.Errorf("%s size %d >= %d", codec.Coding, len(compressed), len(data))
		}
		for _, decoder := range NodeHTTPContentDecoders {
			if decoder.Coding != codec.Coding {
				continue
			}
			r, err := decoder.Decode(io.NopCloser(bytes.NewReader(compressed)))
			if err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(r)
			r.Close()
			if err != nil || !bytes.Equal(data, got) {
				t.Fatalf("%s roundtrip: %v", codec.Coding, err)
			}
		}
	}
}
