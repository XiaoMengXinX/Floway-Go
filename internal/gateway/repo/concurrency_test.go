package repo

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestOverviewMapsNewHours(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	store := New(openMigrated(t), Options{}).Performance
	dims := contracts.PerformanceDimensions{Hour: "2026-01-01T00", PerformanceMetricsContext: contracts.PerformanceMetricsContext{
		KeyID: "k", Model: "m", Upstream: "u", Operation: "chat", RuntimeLocation: "HKG",
	}}
	if err := store.RecordNeutral(ctx, dims); err != nil {
		t.Fatal(err)
	}
	var mapped []string
	result, err := store.QueryOverview(ctx, PerformanceOverviewQuery{
		OverviewScope: OverviewScope{Start: "2026-01-01T00", End: "2026-01-01T02", IsAdmin: true},
		GroupBy:       "none",
		BucketForHour: func(hour string) (string, error) {
			mapped = append(mapped, hour)
			if len(mapped) == 1 {
				dims.Hour = "2026-01-01T01"
				if err := store.RecordNeutral(ctx, dims); err != nil {
					return "", err
				}
			}
			return "day", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(mapped, []string{"2026-01-01T00", "2026-01-01T01"}) || len(result.Series) != 1 || result.Series[0].Neutral != 2 {
		t.Fatalf("mapped %v, series %+v", mapped, result.Series)
	}
}

type blockedFiles struct {
	*memoryFiles
	staged chan string
	resume chan struct{}
}

func (f *blockedFiles) Put(ctx context.Context, key string, data []byte) error {
	select {
	case f.staged <- key:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-f.resume:
		return f.memoryFiles.Put(ctx, key, data)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestResponseFileOwnership(t *testing.T) {
	for _, cancelWrite := range []bool{false, true} {
		name := "concurrent insert"
		if cancelWrite {
			name = "cancel staged write"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db := openMigrated(t)
			ctx := t.Context()
			writeCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			files := &blockedFiles{&memoryFiles{files: map[string][]byte{}}, make(chan string), make(chan struct{})}
			opts := Options{FileStore: files, Now: func() time.Time { return time.UnixMilli(0) }}
			r := New(db, opts)
			if err := r.APIKeys.Save(ctx, &APIKey{ID: "k", Name: "key", Key: "raw", UserID: 1, ServerSecret: GenerateServerSecret(), Enabled: true, CreatedAt: isoTime(opts.Now())}); err != nil {
				t.Fatal(err)
			}
			item := StoredOpenAIResponsesItem{ID: "item", APIKeyID: "k", ItemHash: "h", Payload: jsonx.NewObject(jsonx.M("item", jsonx.NewObject(jsonx.M("content", strings.Repeat("x ", 20000)))))}
			done := make(chan error, 1)
			go func() { done <- r.OpenAIResponsesItems.InsertMany(writeCtx, []StoredOpenAIResponsesItem{item}, 0) }()
			var staged string
			select {
			case staged = <-files.staged:
			case err := <-done:
				t.Fatalf("write finished before staging: %v", err)
			}
			if cancelWrite {
				cancel()
				if err := <-done; !errors.Is(err, context.Canceled) {
					t.Fatalf("canceled insert: %v", err)
				}
			} else {
				opts.FileStore = files.memoryFiles
				if err := New(db, opts).OpenAIResponsesItems.InsertMany(ctx, []StoredOpenAIResponsesItem{item}, 0); err != nil {
					t.Fatal(err)
				}
				close(files.resume)
				if err := <-done; err != nil {
					t.Fatal(err)
				}
			}
			rows, err := r.OpenAIResponsesItems.LookupMany(ctx, "k", []string{"item"}, 0)
			if err != nil {
				t.Fatal(err)
			}
			if cancelWrite {
				if len(rows) != 0 {
					t.Fatal("canceled item became visible")
				}
			} else {
				if len(rows) != 1 {
					t.Fatalf("got %d items", len(rows))
				}
				text, err := jsonx.UnspillText(ctx, rows[0].Payload.Field("item").(*jsonx.Object).Field("content"), files, nil)
				if err != nil || text != item.Payload.Field("item").(*jsonx.Object).Field("content") {
					t.Fatalf("reading winner: %v", err)
				}
			}
			keys, err := r.SpilledFiles.ClaimCollectible(ctx, "sweep", SpilledFileStageGraceMS, 0, 5)
			if err != nil || !slices.Equal(keys, []string{staged}) {
				t.Fatalf("collectible %v, want [%s], err %v", keys, staged, err)
			}
		})
	}
}
