package repo

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type blockedPuts struct {
	*memoryFiles
	release chan struct{}
}

func (f blockedPuts) Put(_ context.Context, key string, _ []byte) error {
	if key == "slow" {
		<-f.release
		return nil
	}
	return errors.New("failed put")
}

func TestRecheckPayloadWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := blockedPuts{release: make(chan struct{})}
		defer close(f.release)
		p := preparedPayload{blobs: []payloadBlob{{FileKey: "slow"}, {FileKey: "fail"}}}
		done := make(chan error, 1)
		go func() { done <- p.write(t.Context(), f) }()
		synctest.Wait()
		select {
		case err := <-done:
			if err == nil || err.Error() != "failed put" {
				t.Fatal(err)
			}
		default:
			t.Fatal("waiting for blocked put")
		}
	})
}

func TestRecheckUsage(t *testing.T) {
	db := openMigrated(t)
	r := New(db, Options{})
	if _, err := db.Exec("INSERT INTO usage_requests(key_id,model,hour,requests) VALUES ('k','é','2026-01-01T00',-1),('k','é','2026-01-01T01',2),('k','é','2026-01-01T01',3)"); err != nil {
		t.Fatal(err)
	}
	rows, err := r.Usage.QueryOverview(t.Context(), UsageOverviewQuery{OverviewRange: OverviewRange{OverviewScope: OverviewScope{Start: "2026-01-01T00", End: "2026-01-01T02", IsAdmin: true}}})
	if err != nil {
		t.Fatal(err)
	}
	models := rows[0].Axes["model"]
	if len(models) != 2 || models[0].Group != "é" || models[1].Requests != 1 {
		t.Fatal(models)
	}
	if key, err := (OverviewBucket{Calendar: "month", TimezoneOffsetMinutes: 60}).Key("0000-01-01T00"); err != nil || key != "-000001" {
		t.Fatal(key, err)
	}
}

func TestRecheckItemBatches(t *testing.T) {
	db := openMigrated(t)
	db.SetMaxOpenConns(1)
	files := &memoryFiles{files: map[string][]byte{}}
	r := New(db, Options{FileStore: files})
	ctx := t.Context()
	reviewAPIKey(t, r, "k")
	store := r.OpenAIResponsesItems
	var data strings.Builder
	for i := range 3000 {
		data.WriteString(sha256Hex([]byte(fmt.Sprint(i))))
	}
	a := StoredOpenAIResponsesItem{APIKeyID: "k", ID: "a", ItemHash: "a", Payload: jsonx.NewObject(jsonx.M("item", jsonx.NewObject(jsonx.M("arguments", data.String())))), RefreshedAt: 1}
	b := StoredOpenAIResponsesItem{APIKeyID: "k", ID: "b", ItemHash: "b", Payload: reviewPayload("b"), RefreshedAt: 11}
	if CompareOpenAIResponsesItemsByFreshness(a, b) != 10 {
		t.Fatal("freshness delta")
	}
	if err := store.InsertMany(ctx, []StoredOpenAIResponsesItem{a, b}, 0); err != nil {
		t.Fatal(err)
	}
	missing := b
	missing.APIKeyID = "missing"
	missing.ID = "missing"
	other := b
	other.Payload = reviewPayload("other")
	if err := store.InsertMany(ctx, []StoredOpenAIResponsesItem{missing, other}, 0); err == nil || err.Error() != afterInsert+missing.ID {
		t.Fatal(err)
	}
	ids := []string{"a"}
	for i := range 79 {
		ids = append(ids, fmt.Sprint(i))
	}
	ids = append(ids, "b")
	files.hook = func(string) bool {
		if _, err := db.Exec("DELETE FROM responses_items WHERE id='b'"); err != nil {
			t.Fatal(err)
		}
		return false
	}
	rows, err := store.LookupMany(ctx, "k", ids, 0)
	if err != nil || len(rows) != 2 || files.hook != nil {
		t.Fatalf("got %d items, err %v", len(rows), err)
	}
	reviewAPIKey(t, r, "z")
	reviewAPIKey(t, r, "a")
	if _, err := db.Exec("PRAGMA ignore_check_constraints=ON; UPDATE api_keys SET server_secret='bad'||id WHERE id IN ('a','z')"); err != nil {
		t.Fatal(err)
	}
	ids[0] = "z"
	ids[80] = "a"
	var items []StoredOpenAIResponsesItem
	for _, id := range ids {
		items = append(items, StoredOpenAIResponsesItem{APIKeyID: id})
	}
	if err := store.RefreshMany(ctx, items, 0, 0); err == nil || !strings.Contains(err.Error(), "id=z") {
		t.Fatal(err)
	}
}

func TestRecheckRestoreAndBackfill(t *testing.T) {
	db := openMigrated(t)
	var tick int64
	r := New(db, Options{Now: func() time.Time { tick++; return time.UnixMilli(tick) }})
	if err := r.Groups.Restore(t.Context(), []GroupWithMembers{{Group: Group{ID: 1, Name: "a"}, MemberIDs: []int64{1}}, {Group: Group{ID: 2, Name: "b"}, MemberIDs: []int64{1}}}); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow("SELECT count(DISTINCT created_at) FROM group_members").Scan(&n); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if _, err := db.Exec("INSERT INTO cleanup_backfills(source) VALUES('constructor')"); err != nil {
		t.Fatal(err)
	}
	if err := r.ExpirationSweeps.BackfillCleanupTracking(t.Context(), 10); err == nil || !strings.Contains(err.Error(), "no such table: constructor") {
		t.Fatal(err)
	}
}

func TestRecheckPerformance(t *testing.T) {
	db := openMigrated(t)
	r := New(db, Options{})
	ctx := t.Context()
	scope := OverviewScope{Start: "2026-01-01T00", End: "2026-01-01T02", IsAdmin: true}
	dims := contracts.PerformanceDimensions{Hour: scope.Start, PerformanceMetricsContext: contracts.PerformanceMetricsContext{KeyID: "k", Model: "m", Upstream: "u", Operation: "chat", RuntimeLocation: "HKG"}}
	if err := r.Performance.RecordNeutral(ctx, dims); err != nil {
		t.Fatal(err)
	}
	_, err := r.Performance.QueryOverview(ctx, PerformanceOverviewQuery{OverviewScope: scope, GroupBy: "model", Filters: contracts.PerformanceOverviewFilters{Models: []string{"m"}}, BucketForHour: func(hour string) (string, error) {
		if hour != scope.Start {
			return "", errors.New("unexpected hour " + hour)
		}
		dims.Hour = "2026-01-01T01"
		dims.Model = "other"
		return "all", r.Performance.RecordNeutral(ctx, dims)
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, model := range []string{"m", "orphan"} {
		if _, err := db.Exec(insertBucket, scope.Start, "k", model, "u", "chat", "HKG", "ttft_ms", 0, 100, 9007199254740992); err != nil {
			t.Fatal(err)
		}
	}
	_, err = r.Performance.QuerySlices(ctx, PerformanceSlicesQuery{OverviewRange: OverviewRange{OverviewScope: scope}, Dimension: "model"})
	if err == nil || err.Error() != "performance_buckets row has no matching summary" {
		t.Fatal(err)
	}
}

func TestFractionalFreshness(t *testing.T) {
	a := StoredOpenAIResponsesItem{RefreshedAt: 1.5}
	b := StoredOpenAIResponsesItem{RefreshedAt: 2}
	if got := CompareOpenAIResponsesItemsByFreshness(a, b); got != .5 {
		t.Fatal(got)
	}
}
