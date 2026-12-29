package scheduled

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"sync/atomic"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

type packFiles struct {
	data             map[string][]byte
	gets             atomic.Int32
	streams, uploads int
}

func (f *packFiles) Get(_ context.Context, k string) ([]byte, error) {
	f.gets.Add(1)
	return f.data[k], nil
}

func (f *packFiles) GetStream(_ context.Context, k string) (io.ReadCloser, error) {
	f.streams++
	if f.data[k] == nil {
		return nil, nil
	}
	return io.NopCloser(bytes.NewReader(f.data[k])), nil
}

func (f *packFiles) Put(_ context.Context, k string, b []byte) error {
	f.data[k] = bytes.Clone(b)
	return nil
}

func (f *packFiles) PutStream(_ context.Context, k string, r io.Reader) error {
	f.uploads++
	b, err := io.ReadAll(r)
	if err == nil {
		f.data[k] = b
	}
	return err
}

func (f *packFiles) DeleteKeys(_ context.Context, keys []string) error {
	for _, key := range keys {
		delete(f.data, key)
	}
	return nil
}

func TestInboundPackLifetime(t *testing.T) {
	const now = 1768089605000
	const prefix = "virtual/request/"
	const header = "data:image/png;base64,"
	ctx := t.Context()
	files := &packFiles{data: make(map[string][]byte)}
	db := testDB(t)
	stores := repo.New(db, repo.Options{FileStore: files})
	secret := repo.GenerateServerSecret()
	must(t, stores.APIKeys.Save(ctx, &repo.APIKey{ID: "k", Name: "key", Key: "raw", UserID: 1, ServerSecret: secret, Enabled: true, CreatedAt: "2026-01-01T00:00:00.000Z"}))
	h, err := repo.NewOpenAIResponsesContentHasher(secret)
	must(t, err)
	pack, err := platform.NewPackFileStore(files, prefix, func(ctx context.Context) (string, error) {
		return "physical", stores.SpilledFiles.StageInboundPack(ctx, "physical", "k", "request", now+60000)
	})
	must(t, err)
	content, plain := jsonx.NewArray(), jsonx.NewArray()
	for i := range 2 {
		key := fmt.Sprintf("%s%d.bin", prefix, i)
		raw := bytes.Repeat([]byte{byte(i + 1)}, 40960)
		must(t, pack.Put(ctx, key, raw))
		text := base64.StdEncoding.EncodeToString(raw)
		digest := h.NewBlobTextHasher()
		must(t, digest.UpdateUTF8(text))
		n := int64(len(text))
		lazy := jsonx.NewText(jsonx.InlineChunk(header), jsonx.BlobChunk(jsonx.BlobRef{FileKey: key, Encoding: jsonx.BlobBase64Binary, RawByteLength: int64(len(raw)), TextByteLength: n, JSONEscapedByteLength: n, TextHash: digest.Digest()}))
		content.Append(jsonx.NewObject(jsonx.M("image_url", lazy)))
		plain.Append(jsonx.NewObject(jsonx.M("image_url", header+text)))
	}
	physical, err := pack.Commit(ctx)
	must(t, err)
	files.uploads = 0
	payload := func(parts *jsonx.Array) *jsonx.Object {
		return jsonx.NewObject(jsonx.M("item", jsonx.NewObject(jsonx.M("type", "message"), jsonx.M("content", parts))))
	}
	item := repo.StoredOpenAIResponsesItem{ID: "m", APIKeyID: "k", Payload: payload(content), ItemHash: "h"}
	must(t, stores.OpenAIResponsesItems.InsertMany(ctx, []repo.StoredOpenAIResponsesItem{item}, 0, pack))
	if files.gets.Load() != 0 || files.streams != 1 || files.uploads != 2 {
		t.Fatalf("get=%d getStream=%d putStream=%d", files.gets.Load(), files.streams, files.uploads)
	}
	pack.Close(nil)
	claimed, err := stores.SpilledFiles.ClaimStagedInboundPack(ctx, "discard", physical, now)
	must(t, err)
	if !claimed {
		t.Fatal("pack was not claimed before its deadline")
	}
	must(t, files.DeleteKeys(ctx, []string{physical}))
	n, err := stores.SpilledFiles.Acknowledge(ctx, "discard")
	must(t, err)
	if n != 1 {
		t.Fatalf("acknowledged %d files", n)
	}
	rows, err := stores.OpenAIResponsesItems.LookupMany(ctx, "k", []string{"m"}, 0)
	must(t, err)
	if len(rows) != 1 {
		t.Fatalf("read %d messages", len(rows))
	}
	got, err := jsonx.UnspillAll(ctx, rows[0].Payload, files, nil)
	must(t, err)
	if !jsonx.Equal(got, payload(plain)) {
		t.Fatal("stored images differ after request cleanup")
	}

	must(t, stores.SpilledFiles.StageInboundPack(ctx, "orphan", "k", "abandoned", now+60000))
	must(t, files.Put(ctx, "orphan", []byte("unused")))
	runner := New(stores)
	runner.deleteFiles = files.DeleteKeys
	must(t, runner.CollectSpilledFiles(ctx, now+120000))
	must(t, db.QueryRow("SELECT count(*) FROM spilled_files WHERE owner_kind='inbound-json-pack'").Scan(&n))
	if n != 0 || files.data["orphan"] != nil || len(files.data) != 2 {
		t.Fatalf("remaining packs=%d files=%d", n, len(files.data))
	}
}
