package core_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"testing"
	"testing/synctest"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
)

type blobStore struct {
	files   *jsonx.Object
	release chan struct{}
	events  eventLog
}

func (s *blobStore) Get(_ context.Context, key string) ([]byte, error) {
	b, _ := s.files.Field(key).([]byte)
	return b, nil
}
func (s *blobStore) GetStream(ctx context.Context, key string) (io.ReadCloser, error) {
	file, ok := s.files.Get(key)
	if !ok {
		return nil, nil
	}
	if data, ok := file.([]byte); ok {
		return io.NopCloser(bytes.NewReader(data)), nil
	}
	s.events.add("open", key)
	switch raw(file).Field("open") {
	case "late":
		<-s.release
	case "reject":
		return nil, errors.New("store down")
	}
	chunks, _ := raw(file).Array("chunks")
	return newScriptReader(chunks, nil, func() { s.events.add("cancel", key, cancelReason(ctx)) }), nil
}

func lazyPart(text string, length int64) common.HTTPMultipartPart {
	size := int64(len(text))
	blob := jsonx.BlobRef{FileKey: "k", Encoding: jsonx.BlobUTF8, RawByteLength: size, TextByteLength: size, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(text)))}
	file := &common.LazyFileContent{ByteLength: length, Base64: jsonx.NewText(jsonx.BlobChunk(blob)).(jsonx.LazyText)}
	return common.HTTPMultipartPart{Name: "f", File: &common.UploadedFile{Name: "n", Lazy: file}}
}

func TestMultipartBase64Groups(t *testing.T) {
	for input, want := range map[string]string{
		"!!!=a": "unexpected characters after padding",
		"TQ==x": "unexpected characters after padding",
		"😀":     "truncated base64 group",
		"éé":    "truncated base64 group",
	} {
		t.Run(input, func(t *testing.T) {
			t.Parallel()
			store := &blobStore{files: obj("k", []byte(input))}
			body, _, err := core.EncodeMultipartBody([]common.HTTPMultipartPart{lazyPart(input, 1)}, store)
			if err != nil {
				t.Fatal(err)
			}
			reader, err := body.Open(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer reader.Close()
			_, err = io.ReadAll(reader)
			if err == nil || err.Error() != "Invalid canonical base64 in lazy multipart file: "+want {
				t.Fatalf("read: %v", err)
			}
		})
	}
}

func TestMultipartSafeLength(t *testing.T) {
	t.Parallel()
	part := lazyPart("AA==", 1<<53-1)
	parts := make([]common.HTTPMultipartPart, 1024)
	for i := range parts {
		parts[i] = part
	}
	_, _, err := core.EncodeMultipartBody(parts, &blobStore{})
	if err == nil || err.Error() != "Multipart body exceeds safe content length" {
		t.Fatal(err)
	}
}

func serializeVector(c *testvec.Case) {
	input := raw(c.Arg(0))
	var store jsonx.BlobStore
	if files := raw(c.Arg(2)); files != nil {
		store = &blobStore{files: files}
	}
	request, err := coretest.DecodeRequestBody(input)
	if err != nil {
		c.Check(nil, err)
		return
	}
	body, headers, err := core.SerializeRequestBody(request, coretest.Headers(c.Arg(1)), store)
	if err != nil {
		c.Check(nil, err)
		return
	}
	result := obj("headers", headers)
	if body != nil {
		if _, plain := body.(httpx.BytesBody); !plain {
			result.Set("contentLength", body.ContentLength())
		}
		stream, err := body.Open(c.Context())
		if err != nil {
			c.Fatal(err)
		}
		defer stream.Close()
		data, err := io.ReadAll(stream)
		if err != nil {
			result.Set("bodyError", err)
		} else {
			result.Set("bytes", data)
		}
	}
	coretest.Check(c, result, nil)
}

func multipartVector(c *testvec.Case) {
	opts := raw(c.Arg(0))
	steps := testvec.Arg[*jsonx.Array](c, 1)
	chunks, _ := opts.Array("chunks")
	parts, err := testvec.LazyChunks(chunks)
	if err != nil {
		c.Fatal(err)
	}
	file := &common.UploadedFile{Name: "n", Lazy: &common.LazyFileContent{ByteLength: int64(num(opts.Field("byteLength"))), Base64: jsonx.NewText(parts...).(jsonx.LazyText)}}
	synctest.Test(c.TB.(*testing.T), func(t *testing.T) {
		store := &blobStore{files: raw(opts.Field("store")), release: make(chan struct{})}
		body, _, err := core.EncodeMultipartBody([]common.HTTPMultipartPart{{Name: "f", File: file}}, store)
		if err != nil {
			t.Fatal(err)
		}
		reader, err := body.Open(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()
		results := jsonx.NewArray()
		var data []byte
		read := func(drain bool) {
			var err error
			if drain {
				data, err = io.ReadAll(reader)
			} else {
				buf := make([]byte, 65536)
				var n int
				n, err = reader.Read(buf)
				data = buf[:n]
			}
			if err != nil && err != io.EOF {
				store.events.add("error", err)
			} else if drain || err == io.EOF {
				store.events.add("done")
			}
		}
		for _, step := range steps.All() {
			switch step {
			case "pull", "drain":
				go read(step == "drain")
			case "cancel":
				reader.(interface{ CloseWithError(error) error }).CloseWithError(thrown("stop"))
			case "release":
				close(store.release)
			default:
				t.Fatal(step)
			}
			events := store.events.take()
			row := jsonx.NewArray(step)
			if len(data) != 0 {
				row.Append(jsonx.NewArray("data", data))
				data = nil
			}
			row.Append(events...)
			results.Append(row)
		}
		coretest.Check(c, obj("contentLength", body.ContentLength(), "steps", results), nil)
	})
}

func TestMultipartValidatesHeadersBeforeTotalLength(t *testing.T) {
	second := lazyPart("AA==", 1)
	second.File.MediaType = "x\ny"
	_, _, err := core.EncodeMultipartBody([]common.HTTPMultipartPart{lazyPart("AA==", 1<<53-1), second}, &blobStore{})
	if err == nil || err.Error() != "Invalid multipart Content-Type value: \"x\\ny\"" {
		t.Fatal(err)
	}
}

func TestMultipartPaddingAtStepBoundary(t *testing.T) {
	part := lazyPart("AAAA", 49153)
	file := part.File.Lazy
	file.Base64 = jsonx.ConcatText(string(bytes.Repeat([]byte{'A'}, 65534))+"==AAAA", file.Base64).(jsonx.LazyText)
	body, _, err := core.EncodeMultipartBody([]common.HTTPMultipartPart{part}, &blobStore{files: obj("k", []byte("AAAA"))})
	if err != nil {
		t.Fatal(err)
	}
	reader, err := body.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	data, err := io.ReadAll(reader)
	if err == nil || err.Error() != "Invalid canonical base64 in lazy multipart file: unexpected characters after padding" || !bytes.HasSuffix(data, []byte("\r\n\r\n")) {
		t.Fatalf("sent %d bytes: %v", len(data), err)
	}
}
