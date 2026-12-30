package openairesponses

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

type comparisonCounter struct {
	hasher
	count int
}

func (h *comparisonCounter) AssertSameItem(a, b storedItem) error {
	h.count++
	return h.hasher.AssertSameItem(a, b)
}

type writeRecorder struct {
	*memoryBacking
	inserts, refreshes [][]string
	snapshotsWritten   []snapshot
}

func (b *writeRecorder) durable() bool { return true }
func rowIDs(rows []storedItem) []string {
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	return ids
}
func (b *writeRecorder) insertItems(ctx context.Context, rows []storedItem) error {
	b.inserts = append(b.inserts, rowIDs(rows))
	return b.memoryBacking.insertItems(ctx, rows)
}
func (b *writeRecorder) refreshItems(ctx context.Context, rows []storedItem, day float64) error {
	b.refreshes = append(b.refreshes, rowIDs(rows))
	return b.memoryBacking.refreshItems(ctx, rows, day)
}
func (b *writeRecorder) insertSnapshot(ctx context.Context, row snapshot) error {
	b.snapshotsWritten = append(b.snapshotsWritten, row)
	return b.memoryBacking.insertSnapshot(ctx, row)
}

func TestSessionBackingWrites(t *testing.T) {
	ctx := t.Context()
	hash, err := repo.NewOpenAIResponsesContentHasher(strings.Repeat("ab", 32))
	mustOK(t, err)
	h := &comparisonCounter{hasher: hash}
	durable := &writeRecorder{memoryBacking: newSessionMemory().scoped(hash)}
	memory := newSessionMemory()
	now := time.UnixMilli(86400000)
	turn := func(local *sessionMemory, store bool) *stateStore {
		s := newStateStore("key", h, local, durable, store)
		s.now = func() time.Time { return now }
		return s
	}
	input := func(s *stateStore, id string) { mustOK(t, s.stageInputItems(j.NewArray(j.NewObject(j.M("id", id))))) }
	output := func(s *stateStore, id string) {
		item := j.NewObject(j.M("id", id))
		got, err := s.persistOutputItem(ctx, item)
		mustOK(t, err)
		item.Set("id", "changed")
		if got != id || str(s.getItemByID(id), "id") != id {
			t.Fatal(got)
		}
	}
	load := func(s *stateStore, id string, want ...string) {
		snap, err := s.loadSnapshot(ctx, id)
		if err != nil || snap == nil || !slices.Equal(snap.ItemIDStrings(), want) {
			t.Fatalf("snapshot %+v, err %v", snap, err)
		}
		snap.ItemIDs.(*j.Array).Set(0, "changed")
	}
	s := turn(memory, false)
	input(s, "a")
	output(s, "b")
	mustOK(t, s.commitSnapshot(ctx, "first", false, []string{"b"}))
	if len(durable.inserts)+len(durable.snapshotsWritten) != 0 {
		t.Fatal("unexpected durable writes")
	}
	load(turn(memory, true), "first", "a", "b")
	if h.count != 0 || len(durable.inserts) != 1 || !slices.Equal(durable.inserts[0], []string{"a", "b"}) || len(durable.snapshotsWritten) != 1 || len(durable.refreshes) != 0 {
		t.Fatalf("backfill %+v comparisons %d", durable, h.count)
	}
	durable.inserts = nil
	durable.snapshotsWritten = nil
	s = turn(nil, true)
	load(s, "first", "a", "b")
	if len(durable.inserts)+len(durable.snapshotsWritten)+len(durable.refreshes) != 0 {
		t.Fatal("same-day writes")
	}
	input(s, "c")
	output(s, "d")
	mustOK(t, s.commitSnapshot(ctx, "second", false, []string{"d", "d"}))
	if h.count != 0 || len(durable.inserts) != 2 || !slices.Equal(durable.inserts[0], []string{"d"}) || !slices.Equal(durable.inserts[1], []string{"c"}) || len(durable.snapshotsWritten) != 1 || len(durable.refreshes) != 0 {
		t.Fatalf("append %+v comparisons %d", durable, h.count)
	}
	now = now.Add(24 * time.Hour)
	s = turn(nil, true)
	load(s, "second", "a", "b", "c", "d", "d")
	if len(durable.inserts) != 2 || len(durable.snapshotsWritten) != 2 || len(durable.refreshes) != 1 || !slices.Equal(durable.refreshes[0], []string{"a", "b", "c", "d"}) {
		t.Fatalf("refresh %+v", durable)
	}
	input(s, "e")
	for _, id := range []string{"a", "e"} {
		_, err := s.persistOutputItem(ctx, j.NewObject(j.M("id", id), j.M("value", "changed")))
		if err == nil || err.Error() != "OpenAI Responses item id collision: "+id {
			t.Fatal(err)
		}
	}
	if len(durable.inserts) != 2 || len(durable.refreshes) != 1 {
		t.Fatal("collision reached backing")
	}
}

func TestSnapshotRefreshPreservesHashChoice(t *testing.T) {
	ctx := t.Context()
	h, err := repo.NewOpenAIResponsesContentHasher(strings.Repeat("ab", 32))
	mustOK(t, err)
	memory := newSessionMemory()
	b := memory.scoped(h)
	item := j.NewObject(j.M("content", "same"))
	hash, err := h.HashValue(item)
	mustOK(t, err)
	payload := j.NewObject(j.M("item", item))
	mustOK(t, b.insertItems(ctx, []storedItem{
		{APIKeyID: "key", ID: "a", Payload: payload, ItemHash: hash},
		{APIKeyID: "key", ID: "b", Payload: payload, ItemHash: hash, RefreshedAt: 86400000},
	}))
	mustOK(t, b.insertSnapshot(ctx, snapshot{APIKeyID: "key", ID: "first", ItemIDs: j.NewArray("a", "b")}))
	s := newStateStore("key", h, memory, nil, false)
	s.now = func() time.Time { return time.UnixMilli(2 * 86400000) }
	_, err = s.loadSnapshot(ctx, "first")
	mustOK(t, err)
	input := j.NewArray(item)
	mustOK(t, s.loadInputItems(ctx, input, input))
	mustOK(t, s.stageInputItems(input))
	mustOK(t, s.commitSnapshot(ctx, "next", false, nil))
	got, err := b.lookupSnapshot(ctx, "key", "next")
	mustOK(t, err)
	if got == nil {
		t.Fatal("missing appended snapshot")
	}
	if ids := got.ItemIDStrings(); !slices.Equal(ids, []string{"a", "b", "b"}) {
		t.Fatalf("appended IDs %v", ids)
	}
}

func TestMemoryBackingSharedPayload(t *testing.T) {
	ctx := t.Context()
	h, err := repo.NewOpenAIResponsesContentHasher(strings.Repeat("ab", 32))
	mustOK(t, err)
	b := newSessionMemory().scoped(h)
	blob := j.BlobRef{FileKey: "k", Encoding: j.BlobBase64Binary, RawByteLength: 3, TextByteLength: 4, JSONEscapedByteLength: 4}
	payload := j.NewObject(j.M("item", j.NewText(j.BlobChunk(blob))))
	row := storedItem{APIKeyID: "key", ID: "a", ItemHash: "hash", Payload: payload}
	conflict := row
	conflict.ItemHash = "different"
	if err := b.insertItems(ctx, []storedItem{row, conflict}); err == nil || err.Error() != "OpenAI Responses item id collision: a" || len(b.items) != 0 {
		t.Fatalf("conflict err %v, saved %d", err, len(b.items))
	}
	mustOK(t, b.insertItems(ctx, []storedItem{row, row}))
	payload.Set("item", "changed")
	if len(b.items) != 1 || b.items[itemKey(row)].Payload.Field("item") == "changed" {
		t.Fatal("expected one isolated item")
	}
}

func TestSessionFileSource(t *testing.T) {
	files := &hostedMock{}
	settings := contracts.ResolveClientSettings(nil, nil, nil)
	settings.OpenAIResponsesRetentionSeconds.Value = 86400
	services := &common.GatewayServices{FileStore: files, StartedAt: time.Unix(1800000000, 0), Auth: &common.GatewayAuth{APIKey: &repo.APIKey{ID: "key", ServerSecret: strings.Repeat("ab", 32)}, ClientSettings: &settings}}
	for _, tc := range []struct {
		name   string
		memory *sessionMemory
		want   platform.FileStore
	}{{"HTTP", nil, files}, {"WebSocket", newSessionMemory(), files}} {
		t.Run(tc.name, func(t *testing.T) {
			store, err := createStore(t.Context(), services, tc.memory, true)
			mustOK(t, err)
			i := slices.IndexFunc(store.writes, func(b backing) bool { return b.durable() })
			if i < 0 {
				t.Fatal("durable backing missing")
			}
			if source := store.writes[i].(*repoBacking).source; source != tc.want {
				t.Errorf("source = %T, want %T", source, tc.want)
			}
		})
	}
}

func TestWebSocketContinuationBackfill(t *testing.T) {
	settings := contracts.ResolveClientSettings(nil, nil, nil)
	settings.OpenAIResponsesRetentionSeconds.Value = 86400
	auth := &common.GatewayAuth{APIKey: &repo.APIKey{ID: "key", ServerSecret: strings.Repeat("ab", 32)}, ClientSettings: &settings}
	services := &common.GatewayServices{Auth: auth, StartedAt: time.Now()}
	h, err := common.ResponsesContentHasherFor(auth)
	mustOK(t, err)
	for _, tc := range []struct{ name, previous, missing string }{
		{"durable snapshot replaces local items", "B", "msg_A"},
		{"local snapshot survives failed continuation", "A", "missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			durable := &writeRecorder{memoryBacking: newSessionMemory().scoped(h)}
			ctx := context.WithValue(t.Context(), backingFactoryKey{}, func(*repo.Repo, int64, int64, platform.FileStore) (backing, error) {
				return durable, nil
			})
			memory := newSessionMemory()
			seed := func(local *sessionMemory, id string, store bool) {
				s, err := createStore(ctx, services, local, store)
				mustOK(t, err)
				item := j.NewObject(j.M("type", "message"), j.M("role", "user"), j.M("id", "msg_"+id), j.M("content", id))
				mustOK(t, s.stageInputItems(j.NewArray(item)))
				mustOK(t, s.commitSnapshot(ctx, id, false, nil))
			}
			seed(memory, "A", false)
			if tc.previous == "B" {
				seed(nil, "B", true)
			}
			payload := j.NewObject(j.M("previous_response_id", tc.previous), j.M("store", true),
				j.M("input", j.NewArray(j.NewObject(j.M("type", "item_reference"), j.M("id", tc.missing)))))
			_, failure, err := resolveSessionInput(ctx, payload, services, memory)
			mustOK(t, err)
			if failure == nil || failure.status != 404 || failure.details.Field("message") != "Item with id '"+tc.missing+"' not found." {
				t.Fatalf("expected missing item %s, got %+v", tc.missing, failure)
			}
			payload.Set("input", j.NewArray())
			input, failure, err := resolveSessionInput(ctx, payload, services, newSessionMemory())
			mustOK(t, err)
			if failure != nil {
				t.Fatalf("reconnect failed: %+v", failure)
			}
			items := arr(input.payload, "input").Items()
			if len(items) != 1 || items[0].(*j.Object).Field("content") != tc.previous {
				t.Fatalf("recovered input %v", items)
			}
		})
	}
}

func TestPreviousResponseIDBinding(t *testing.T) {
	ctx := t.Context()
	for _, raw := range []string{"1.0", "9007199254740993"} {
		payload := hostedSchema(`{"input":[],"previous_response_id":` + raw + `}`)
		durable := &writeRecorder{memoryBacking: newSessionMemory().scoped(nil)}
		_, _, err := expandPrevious(ctx, payload, newStateStore("key", nil, nil, durable, true))
		if err == nil || err.Error() != "Unknown named parameter 'rawJSON'" {
			t.Errorf("id %s: %v", raw, err)
		}
	}
	for _, tc := range []struct{ raw, want string }{
		{`["prev"]`, "Unknown named parameter '0'"},
		{`{"a":1}`, "Unknown named parameter 'a'"},
	} {
		for _, transport := range []string{"HTTP", "WebSocket"} {
			t.Run(transport+"/"+tc.raw, func(t *testing.T) {
				durable := &writeRecorder{memoryBacking: newSessionMemory().scoped(nil)}
				mustOK(t, durable.memoryBacking.insertSnapshot(ctx, snapshot{APIKeyID: "key", ID: "prev", ItemIDs: j.NewArray()}))
				var memory *sessionMemory
				if transport == "WebSocket" {
					memory = newSessionMemory()
				}
				store := newStateStore("key", nil, memory, durable, true)
				payload := hostedSchema(`{"input":[],"previous_response_id":` + tc.raw + `}`)
				out, failure, err := expandPrevious(ctx, payload, store)
				if err == nil || err.Error() != tc.want || out != nil || failure != nil || len(durable.snapshotsWritten) != 0 {
					t.Fatalf("payload %v, failure %+v, error %v, writes %v", out, failure, err, durable.snapshotsWritten)
				}
			})
		}
	}
}
