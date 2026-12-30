package repo

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestResponsesBlobTextHash(t *testing.T) {
	h := must(NewOpenAIResponsesContentHasher(GenerateServerSecret()))
	for _, text := range []string{base64.StdEncoding.EncodeToString([]byte("binary data")), "🙂\n\t中文"} {
		digest := h.NewBlobTextHasher()
		if err := digest.UpdateUTF8(text[:4]); err != nil {
			t.Fatal(err)
		}
		if err := digest.UpdateBytes([]byte(text[4:])); err != nil {
			t.Fatal(err)
		}
		lazy := jsonx.NewText(jsonx.InlineChunk("a"), jsonx.BlobChunk(jsonx.BlobRef{FileKey: "src", TextHash: digest.Digest(), TextByteLength: int64(len(text))}), jsonx.InlineChunk("b"))
		if must(h.HashValue(lazy)) != must(h.HashValue("a"+text+"b")) {
			t.Fatal("blob hash did not splice as text")
		}
	}
}

func TestResponsesSpillPaths(t *testing.T) {
	ctx := t.Context()
	h := must(newResponsesHasher(GenerateServerSecret()))
	db := New(openMigrated(t), Options{}).OpenAIResponsesItems
	raw := strings.Repeat("中\n\t\"", 6000)
	binary := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("data", 8192)))
	part := func(k, v string) *jsonx.Object { return jsonx.NewObject(jsonx.M(k, v)) }
	parts := jsonx.NewArray(part("image_url", "data:image/png;base64,"+binary), part("image_url", "https://"+raw), part("file_data", binary), part("text", raw), part("file_id", raw), part("text", raw+"\xed\xa0\x80"))
	item := jsonx.NewObject(jsonx.M("content", parts), jsonx.M("arguments", raw), jsonx.M("metadata", part("content", raw)), jsonx.M("literal", part(lazyTextSentinel, raw)))
	row := StoredOpenAIResponsesItem{ID: "m", APIKeyID: "k", Payload: jsonx.NewObject(jsonx.M("item", item))}
	source := &memoryFiles{files: map[string][]byte{}}
	p := must(db.preparePayload(ctx, row, h, source))
	if p.file != nil || len(p.blobs) != 4 {
		t.Fatalf("file=%v blobs=%d", p.file != nil, len(p.blobs))
	}
	if err := p.write(ctx, source); err != nil {
		t.Fatal(err)
	}
	original := row.Payload
	row.Payload = must(parseStoredPayload(ctx, row.ID, p.payloadJSON, nil, source))
	if must(h.HashValue(row.Payload)) != must(h.HashValue(original)) {
		t.Fatal("stored hash differs")
	}
	copyPlan := must(db.preparePayload(ctx, row, h, source))
	if len(source.gets) != 0 || len(copyPlan.blobs) != 4 {
		t.Fatalf("reads=%d copies=%d", len(source.gets), len(copyPlan.blobs))
	}
	for i, b := range copyPlan.blobs {
		if b.SourceFileKey == nil || *b.SourceFileKey != p.blobs[i].FileKey || b.FileKey == *b.SourceFileKey {
			t.Fatalf("unexpected copy at %d", i)
		}
	}
	dest := &memoryFiles{files: map[string][]byte{}}
	if err := copyPlan.write(ctx, dest, source); err != nil {
		t.Fatal(err)
	}
	stored := must(parseStoredPayload(ctx, row.ID, copyPlan.payloadJSON, nil, dest))
	got := must(jsonx.UnspillAll(ctx, stored, dest, nil))
	if len(dest.gets) != 4 || !jsonx.Equal(got, original) {
		t.Fatalf("round trip mismatch, reads=%d", len(dest.gets))
	}
}

func TestInboundPackClaim(t *testing.T) {
	db := openMigrated(t)
	s := New(db, Options{}).SpilledFiles
	ctx := t.Context()
	if err := s.StageInboundPack(ctx, "p", "key", "a\"b", 500); err != nil {
		t.Fatal(err)
	}
	if err := s.StageInboundPack(ctx, "p", "other", "other", 100); err == nil {
		t.Fatal("accepted duplicate key")
	}
	var owner string
	if err := db.QueryRow("SELECT owner_key FROM spilled_files WHERE file_key='p' AND owner_kind='inbound-pack'").Scan(&owner); err != nil || owner != `["key","a\"b"]` {
		t.Fatalf("owner=%s err=%v", owner, err)
	}
	if !must(s.ClaimStagedInboundPack(ctx, "first", "p", 10)) || must(s.ClaimStagedInboundPack(ctx, "first", "p", 11)) || must(s.ClaimStagedInboundPack(ctx, "second", "p", 999)) {
		t.Fatal("unexpected immediate claim")
	}
	if keys := must(s.ClaimCollectible(ctx, "sweep", 500, 10, 1)); len(keys) != 0 {
		t.Fatal(keys)
	}
	if keys := must(s.ClaimCollectible(ctx, "sweep", 500, 11, 1)); len(keys) != 1 || keys[0] != "p" {
		t.Fatal(keys)
	}
}
