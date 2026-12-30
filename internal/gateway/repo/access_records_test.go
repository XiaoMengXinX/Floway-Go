package repo

import (
	"context"
	"errors"
	"testing"
	"time"

	ac "github.com/XiaoMengXinX/Floway-Go/internal/gateway/accesscontrol"
)

func modelRule(upstream, model string, order float64) ac.AccessRecordInput {
	scope := ac.AccessScope{Kind: ac.UpstreamModelScope, UpstreamID: upstream, Model: ac.ModelPattern{Kind: ac.ExactPattern, Value: model}}
	return ac.AccessRecordInput{
		Principal: ac.AccessPrincipal{Kind: ac.UserPrincipal, ID: 1},
		Scope:     scope, SortOrder: order, Values: ac.AdministratorAccessValues(scope),
	}
}

func TestAccessRecordConcurrentOrder(t *testing.T) {
	type write func(context.Context, *AccessRecordStore, int64) (*ac.AccessRecord, error)
	save := func(model string) write {
		return func(ctx context.Context, s *AccessRecordStore, _ int64) (*ac.AccessRecord, error) {
			return s.Save(ctx, modelRule("u", model, 5))
		}
	}
	// Moves the seeded rule of another upstream to order 5 of this one.
	replace := func(ctx context.Context, s *AccessRecordStore, id int64) (*ac.AccessRecord, error) {
		return s.Replace(ctx, id, modelRule("u", "moved", 5))
	}
	for _, tt := range []struct {
		name          string
		first, second write
		cancel        bool
	}{
		{"save during save", save("a"), save("b"), false},
		{"save during replace", replace, save("b"), false},
		{"replace during save", save("a"), replace, false},
		{"canceled while waiting", save("a"), save("b"), true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			db := openMigrated(t)
			store := New(db, Options{}).AccessRecords
			seed, err := store.Save(ctx, modelRule("other", "m", 0))
			if err != nil {
				t.Fatal(err)
			}

			secondCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			done := make(chan error, 1)
			// The clock is read after the order check and before the write. Let
			// the second write finish there or start waiting for the connection.
			interleave := func() time.Time {
				waits := db.Stats().WaitCount
				go func() {
					_, err := tt.second(secondCtx, store, seed.ID)
					done <- err
				}()
				for db.Stats().WaitCount == waits && len(done) == 0 {
					time.Sleep(time.Millisecond)
				}
				if tt.cancel {
					cancel()
				}
				return time.Now()
			}
			record, err := tt.first(ctx, New(db, Options{Now: interleave}).AccessRecords, seed.ID)
			if err != nil {
				t.Fatal(err)
			}
			err = <-done
			if tt.cancel {
				if !errors.Is(err, context.Canceled) {
					t.Errorf("second write: %v", err)
				}
			} else {
				var conflict *ac.AccessRecordConflictError
				if !errors.As(err, &conflict) || conflict.Message != "Access record sortOrder 5 is already used at this scope level" {
					t.Errorf("second write: %v", err)
				}
			}

			records, err := store.List(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var ids []int64
			for _, r := range records {
				if r.Scope.UpstreamID == "u" {
					ids = append(ids, r.ID)
				}
			}
			if len(ids) != 1 || ids[0] != record.ID {
				t.Errorf("rules %v at order 5, want only %d", ids, record.ID)
			}
		})
	}
}
