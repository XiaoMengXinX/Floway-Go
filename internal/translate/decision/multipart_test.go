package decision_test

import (
	"context"
	"encoding/base64"
	"fmt"
	"slices"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/decision"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/decision"
)

type multipartStore struct {
	jsonx.BlobStore
	files map[string][]byte
	reads []string
}

func (s *multipartStore) Get(_ context.Context, key string) ([]byte, error) {
	s.reads = append(s.reads, key)
	return s.files[key], nil
}

func (s *multipartStore) GetRange(_ context.Context, key string, offset, length int64) ([]byte, error) {
	s.reads = append(s.reads, fmt.Sprintf("%s:%d:%d", key, offset, length))
	return s.files[key][offset : offset+length], nil
}

func TestLazyMultipartDecisions(t *testing.T) {
	store := &multipartStore{files: map[string][]byte{
		"request": []byte(`{"model":"m","state":"Compare [a] and [b].","assets":{"[a]":{"part":"a"},"[b]":{"format":"png","part":"b","data_base64":"ignored"}},"questions":{"same":{"type":"noul","instructions":"Same?"}}}`),
		"a":       make([]byte, 256), "b": make([]byte, 256),
	}}
	copy(store.files["a"], "\x89PNG\r\n\x1a\n")
	copy(store.files["b"], "\xff\xd8\xff")
	var parts []common.HTTPMultipartPart
	for _, key := range []string{"request", "b", "a"} {
		n := len(store.files[key])
		encoded := int64(base64.StdEncoding.EncodedLen(n))
		blob := jsonx.BlobRef{FileKey: key, Encoding: jsonx.BlobBase64Binary, RawByteLength: int64(n), TextByteLength: encoded, JSONEscapedByteLength: encoded}
		lazy := &common.LazyFileContent{Base64: jsonx.NewText(jsonx.BlobChunk(blob)).(jsonx.LazyText), ByteLength: int64(n)}
		parts = append(parts, common.HTTPMultipartPart{Name: key, File: &common.UploadedFile{Lazy: lazy}})
	}
	id, req, err := decision.ParseSystemOneMultipartRequestWithStore(t.Context(), parts, store)
	if err != nil || id != "m" {
		t.Fatal(id, err)
	}
	for _, target := range []wire.Protocol{wire.TypesafeSystemOne, wire.OpenAIDecisions, wire.GeminiDecisions} {
		body, err := decision.SerializeRequest(target, "upstream", req)
		if err != nil || body.Field("model") != "upstream" {
			t.Fatal(target, err)
		}
		blocks := array(body, "input")
		if target == wire.OpenAIDecisions {
			blocks = array(blocks.At(0).(*object), "content")
			if common.JSONText(body.Field("questions")) != `[{"type":"predicate","name":"same","instructions":"Same?"}]` {
				t.Fatal(body.Field("questions"))
			}
		}
		if target != wire.TypesafeSystemOne && blocks.Len() != 5 {
			t.Fatalf("%s blocks: %v", target, blocks)
		}
		if !slices.Equal(store.reads, []string{"request", "a:0:8", "b:0:8"}) {
			t.Fatal(store.reads)
		}
		for i, key := range []string{"a", "b"} {
			format := []string{"png", "jpeg"}[i]
			want := base64.StdEncoding.EncodeToString(store.files[key])
			var value jsonx.Value
			switch target {
			case wire.TypesafeSystemOne:
				asset := obj(obj(body, "assets"), "["+key+"]")
				if asset.Field("format") != format || asset.Len() != 3 {
					t.Fatal(asset)
				}
				value = asset.Field("data_base64")
			case wire.OpenAIDecisions:
				value = blocks.At(i*2 + 1).(*object).Field("image_url")
				want = "data:image/" + format + ";base64," + want
			case wire.GeminiDecisions:
				block := blocks.At(i*2 + 1).(*object)
				if block.Field("mime_type") != "image/"+format {
					t.Fatal(block)
				}
				value = block.Field("data")
			}
			if !jsonx.IsLazyText(value) {
				t.Fatalf("%s materialized %s", target, key)
			}
			reader := &multipartStore{files: store.files}
			got, err := jsonx.UnspillText(t.Context(), value, reader, nil)
			if err != nil || got != want {
				t.Fatalf("%s %s: %q %v", target, key, got, err)
			}
		}
	}
}
