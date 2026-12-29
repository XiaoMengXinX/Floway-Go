package anthropicmessages

import (
	"context"
	"sync/atomic"
	"testing"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/translatetest"
)

type searchStore struct {
	translatetest.Store
	reads atomic.Int32
}

func (s *searchStore) Get(ctx context.Context, key string) ([]byte, error) {
	s.reads.Add(1)
	return s.Store.Get(ctx, key)
}

func TestLazySearchTranslation(t *testing.T) {
	store := &searchStore{Store: translatetest.Store{"q": []byte("question"), "snippet": []byte("引號\"\n中文"), "tail": []byte("tail")}}
	lazy := func(key string) any {
		return j.NewText(j.BlobChunk(j.BlobRef{FileKey: key, Encoding: j.BlobUTF8, TextByteLength: int64(len(store.Store[key]))}))
	}
	payload := parsedObject(t, `{"stream":true,"messages":[{"role":"user"},{"role":"assistant","content":[{"type":"tool_use","id":"t","name":"search","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"t","content":[{"type":"search_result","source":"src","title":"T","content":[{"type":"text"}]},{"type":"text"}]}]}]}`)
	messages, _ := payload.Array("messages")
	messages.At(0).(*j.Object).Set("content", lazy("q"))
	blocks, _ := messages.At(2).(*j.Object).Array("content")
	parts, _ := blocks.At(0).(*j.Object).Array("content")
	search := parts.At(0).(*j.Object)
	content, _ := search.Array("content")
	content.At(0).(*j.Object).Set("text", lazy("snippet"))
	search.Set("extension", j.NewArray(lazy("snippet")))
	parts.At(1).(*j.Object).Set("text", lazy("tail"))
	translate := composition.Compose(Source, openairesponses.Target)
	trip, err := translate(t.Context(), payload, composition.Options{FileStore: store})
	if err != nil {
		t.Fatal(err)
	}
	input, _ := trip.Target.Array("input")
	output, _ := input.At(2).(*j.Object).Array("output")
	if store.reads.Load() != 1 || !j.IsLazyText(input.At(0).(*j.Object).Field("content")) || !j.IsLazyText(output.At(1).(*j.Object).Field("text")) || !j.ContainsLazyText(search) {
		t.Fatalf("unexpected materialization, reads=%d", store.reads.Load())
	}
	got, _ := output.At(0).(*j.Object).String("text")
	if got != `[{"type":"search_result","source":"src","title":"T","content":[{"type":"text","text":"引號\"\n中文"}],"extension":["引號\"\n中文"]}]` {
		t.Fatal(got)
	}
	materialize := func(o *j.Object) *j.Object {
		v, err := j.UnspillAll(t.Context(), o, store, nil)
		if err != nil {
			t.Fatal(err)
		}
		return v.(*j.Object)
	}
	eager, err := translate(t.Context(), materialize(payload), composition.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := common.JSONText(materialize(trip.Target)), common.JSONText(eager.Target); got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestSearchSelection(t *testing.T) {
	search := j.NewObject(j.M("type", "search_result"), j.M("extra", j.NewText(j.BlobChunk(j.BlobRef{FileKey: "missing", Encoding: j.BlobUTF8, TextByteLength: 1}))))
	block := func(kind string) *j.Object { return j.NewObject(j.M("type", kind), j.M("content", j.NewArray(search))) }
	payload := j.NewObject(j.M("messages", j.NewArray(
		j.NewObject(j.M("role", "assistant"), j.M("content", j.NewArray(block("tool_result")))),
		j.NewObject(j.M("role", "user"), j.M("content", j.NewArray(search, block("mcp_tool_result")))),
	)))
	got, err := (source{}).UnspillLazyPayload(t.Context(), payload, nil)
	if err != nil || got != payload {
		t.Fatalf("unchanged request: %p %v", got, err)
	}
	messages, _ := payload.Array("messages")
	messages.At(0).(*j.Object).Set("role", "user")
	_, err = composition.Compose(Source, openairesponses.Target)(t.Context(), payload, composition.Options{FileStore: translatetest.Store{}})
	if err == nil || err.Error() != "External lazy-text blob missing: missing" {
		t.Fatal(err)
	}
}
