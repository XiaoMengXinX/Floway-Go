package chatgpt

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type liteStore struct {
	j.BlobStore
	reads atomic.Int32
	ready chan struct{}
}

func (s *liteStore) Get(_ context.Context, key string) ([]byte, error) {
	if s.reads.Add(1) == 2 {
		close(s.ready)
	}
	<-s.ready
	return []byte(key), nil
}

func TestLiteFieldMaterialization(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := &liteStore{ready: make(chan struct{})}
		lazy := j.NewText(j.BlobChunk(j.BlobRef{FileKey: "shared", Encoding: j.BlobUTF8, TextByteLength: 6}))
		mask := j.NewObject(j.M("image_url", lazy))
		tool := j.NewObject(j.M("type", "image_generation"), j.M("input_image_mask", mask))
		tools := j.NewArray(tool, tool)
		positional := j.NewObject(j.M("type", "additional_tools"), j.M("role", "developer"), j.M("tools", tools))
		payload := j.NewObject(j.M("input", j.NewArray(positional)), j.M("instructions", lazy), j.M("tools", tools))
		body, err := unspillLiteFields(t.Context(), payload, store)
		if err != nil {
			t.Fatal(err)
		}
		if store.reads.Load() != 2 || body.Field("instructions") != "shared" || j.ContainsLazyText(body.Field("tools")) || !j.ContainsLazyText(tools) {
			t.Fatalf("unexpected field materialization, reads=%d", store.reads.Load())
		}
		out, moved, err := EncodeResponsesLite(body, "thread")
		if err != nil {
			t.Fatal(err)
		}
		input, _ := out.Array("input")
		if out.Has("tools") || out.Has("instructions") || moved.Field("tools") != body.Field("tools") || moved.Field("instructions") != "shared" || input.Len() != 3 || input.At(2) != positional || !j.ContainsLazyText(positional) {
			t.Fatal("unexpected Lite projection or positional tool mutation")
		}
	})
}
