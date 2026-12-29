package transfer

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func TestNormalizeUpstreamOrderUsesDefaultCollation(t *testing.T) {
	t.Parallel()
	got := normalizeUpstreamOrder([]Upstream{
		{Record: shared.UpstreamRecord{ID: "\uFFFD"}},
		{Record: shared.UpstreamRecord{ID: "$"}},
	})
	if len(got) != 2 || got[0].Record.ID != "$" || got[1].Record.ID != "\uFFFD" {
		t.Fatalf("got order %q, %q", got[0].Record.ID, got[1].Record.ID)
	}
	if got[0].Record.SortOrder != 0 || got[1].Record.SortOrder != 1 {
		t.Fatalf("got sort orders %v, %v", got[0].Record.SortOrder, got[1].Record.SortOrder)
	}
}
