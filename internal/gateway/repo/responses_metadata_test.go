package repo

import (
	"fmt"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestResponsesPayloadIdentity(t *testing.T) {
	h := must(newResponsesHasher(GenerateServerSecret()))
	lazy := jsonx.NewText(jsonx.BlobChunk(jsonx.BlobRef{FileKey: "k", Encoding: jsonx.BlobUTF8}))
	row := StoredOpenAIResponsesItem{ID: "a", APIKeyID: "key", ItemHash: "h", Payload: jsonx.NewObject(jsonx.M("item", lazy))}
	other := row
	other.RefreshedAt = 86400000
	if err := h.AssertSameItem(row, other); err != nil {
		t.Fatal(err)
	}
	if err := h.AssertSameItem(row, other.Clone()); err == nil || err.Error() != "ExternalBlobRef k has no precomputed textHash" {
		t.Fatal(err)
	}
	other.ItemHash = "other"
	if err := h.AssertSameItem(row, other); err == nil || err.Error() != "OpenAI Responses item id collision: a" {
		t.Fatal(err)
	}
}

func TestResponsesHasherReuse(t *testing.T) {
	store := &OpenAIResponsesItemStore{}
	get := func(i int) *responsesHasher { return must(store.cachedHasher(fmt.Sprintf("%064x", i))) }
	first, second := get(1), get(2)
	for i := 3; i <= 64; i++ {
		get(i)
	}
	if get(1) != first {
		t.Fatal("lost cached key")
	}
	get(65)
	if get(1) != first || get(2) == second {
		t.Fatal("unexpected eviction order")
	}
}

func TestResponsesMetadataWrites(t *testing.T) {
	db := openMigrated(t)
	files := &memoryFiles{files: map[string][]byte{}}
	r := New(db, Options{FileStore: files})
	reviewAPIKey(t, r, "k")
	store := r.OpenAIResponsesItems
	ctx := t.Context()
	var text strings.Builder
	for i := range 3000 {
		text.WriteString(sha256Hex([]byte(fmt.Sprint(i))))
	}
	row := StoredOpenAIResponsesItem{APIKeyID: "k", ID: "i", ItemHash: "h", Payload: jsonx.NewObject(jsonx.M("item", jsonx.NewObject(jsonx.M("arguments", text.String()))))}
	insert := func() error { return store.InsertMany(ctx, []StoredOpenAIResponsesItem{row}, 0) }
	if err := insert(); err != nil {
		t.Fatal(err)
	}
	if len(files.files) != 1 {
		t.Fatal("expected an external skeleton")
	}
	if err := insert(); err != nil {
		t.Fatal(err)
	}
	const day = OpenAIResponsesRefreshGranularityMS
	row.RefreshedAt = day + 1
	if err := insert(); err != nil {
		t.Fatal(err)
	}
	check := func(want int64) {
		t.Helper()
		var got int64
		if err := db.QueryRow("SELECT refreshed_at FROM responses_items WHERE id='i'").Scan(&got); err != nil || got != want || len(files.gets) != 0 {
			t.Fatalf("day %d, reads %v, err %v", got, files.gets, err)
		}
	}
	check(day)
	if err := store.RefreshMany(ctx, []StoredOpenAIResponsesItem{row}, 2*day+123, day); err != nil {
		t.Fatal(err)
	}
	check(2 * day)
	conflict := row
	conflict.Payload = reviewPayload("changed")
	const collision = "OpenAI Responses item id collision: i"
	if err := store.RefreshMany(ctx, []StoredOpenAIResponsesItem{conflict, row}, 3*day, 0); err == nil || err.Error() != collision {
		t.Fatal(err)
	}
	row = conflict
	row.RefreshedAt = 3 * day
	if err := insert(); err == nil || err.Error() != collision {
		t.Fatal(err)
	}
	check(2 * day)
}

func TestResponsesValidationOrder(t *testing.T) {
	r := New(openMigrated(t), Options{})
	ctx := t.Context()
	store := r.OpenAIResponsesItems
	row := StoredOpenAIResponsesItem{ID: "a", APIKeyID: "k", RefreshedAt: -1}
	if err := store.InsertMany(ctx, []StoredOpenAIResponsesItem{row}, 0); err == nil || err.Error() != "OpenAI Responses item disappeared after insert: a" {
		t.Fatalf("missing owner: %v", err)
	}
	reviewAPIKey(t, r, "k")
	first := StoredOpenAIResponsesItem{ID: "a", APIKeyID: "k", ItemHash: "h", Payload: reviewPayload("x")}
	other := first
	other.ItemHash = "other"
	const collision = "OpenAI Responses item id collision: a"
	if err := store.InsertMany(ctx, []StoredOpenAIResponsesItem{first, other, row}, 0); err == nil || err.Error() != collision {
		t.Fatalf("insert: %v", err)
	}
	if err := store.RefreshMany(ctx, []StoredOpenAIResponsesItem{first, other}, -1, 0); err == nil || err.Error() != collision {
		t.Fatalf("refresh: %v", err)
	}
}
