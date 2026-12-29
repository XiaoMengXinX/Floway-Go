package coretest

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func TestSessionStore(t *testing.T) {
	t.Parallel()
	store := sessionStore{run: &run{t: t}, records: make(map[[2]string]core.ResponsesSessionRecord)}
	ctx := t.Context()
	put := func(hash, id, parent string, expires float64) {
		if err := store.Upsert(ctx, core.ResponsesSessionRecord{UpstreamID: "u", PrefixHash: hash, ResponseID: id, ParentPrefixHash: &parent, ExpiresAt: expires}); err != nil {
			t.Fatal(err)
		}
	}
	put("long", "r2", "short", 20)
	put("long", "old", "short", 19)
	put("short", "r1", "long", 30)
	for _, tc := range []struct {
		at   float64
		want string
	}{{19, "r2"}, {20, "r1"}, {30, ""}} {
		got, err := store.LookupLongestPrefix(ctx, "u", []string{"long", "short"}, tc.at)
		if err != nil {
			t.Fatal(err)
		}
		if got == nil && tc.want != "" || got != nil && got.ResponseID != tc.want {
			t.Errorf("at %v: got %+v, want %q", tc.at, got, tc.want)
		}
	}
	n, err := store.DeleteAncestors(ctx, "u", "long")
	if err != nil || n != 2 {
		t.Fatalf("delete cycle: got %d, %v", n, err)
	}
	if got, err := store.LookupLongestPrefix(ctx, "u", []string{"long", "short"}, 0); got != nil || err != nil {
		t.Errorf("after deletion: %v, %v", got, err)
	}
}

func TestCompareWireFields(t *testing.T) {
	t.Parallel()
	c := comparer{make(map[string]string)}
	if c.diff("failure", object("reason", nil), jsonx.NewObject()) == "" {
		t.Error("missing reason matched null")
	}
	want := object("name", "Error", "message", "failed")
	got := want.ShallowCopy()
	got.Set("status", jsonx.Int(500))
	if c.diff("error", want, got) == "" {
		t.Error("unexpected error status matched")
	}
}

func TestSlotGeneration(t *testing.T) {
	t.Parallel()
	r := &run{t: t}
	for i := range 2 {
		r.exchanges = append(r.exchanges, &exchange{index: i, raw: object("transport", "ws")})
	}
	s := &slot{run: r}
	acquire := func(key string) core.WebSocketHandle {
		handle, err := s.Acquire(t.Context(), core.WebSocketRequest{ConnectionKey: key, Upstream: &shared.UpstreamSnapshot{ID: "u"}})
		if err != nil {
			t.Fatal(err)
		}
		return handle
	}
	first := acquire("one")
	old, _ := s.ActiveGeneration("one")
	second := acquire("two")
	current, _ := s.ActiveGeneration("two")
	s.SetState(current, "current")
	s.SetState(old, "stale")
	first.Discard(core.CloseReason("late"))
	if first.Connection.IsOpen() || !second.Connection.IsOpen() || s.PeekState("two") != "current" {
		t.Fatal("late discard or state update affected current connection")
	}
	second.Discard(nil)
}
