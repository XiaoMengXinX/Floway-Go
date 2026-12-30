package repo

import (
	"slices"
	"testing"
)

func TestUsageOverviewGroupCosts(t *testing.T) {
	db := overviewDatabase(t)
	execStoredRow(t, db, `INSERT INTO usage(key_id,model,hour,metric,quantity,unit_price) VALUES
	('k','z','2026-01-01T00','input_tokens','2','0.1'),
	('k','a','2026-01-01T00','input_tokens','3','0.2'),
	('k','z','2026-01-01T01','input_tokens','1','0.01')`)
	q := UsageOverviewQuery{OverviewRange: OverviewRange{OverviewScope: OverviewScope{Start: "2026-01-01T00", End: "2026-01-01T02", IsAdmin: true}}}
	rows, err := New(db, Options{}).Usage.QueryOverview(t.Context(), q)
	if err != nil || len(rows) != 1 {
		t.Fatalf("overview: %+v, %v", rows, err)
	}
	v := rows[0].DimensionValues
	if v.KeyIDs == nil || len(v.KeyIDs) != 0 || !slices.Equal(v.Models, []string{"a", "z"}) || !slices.Equal(v.UserIDs, []int64{0}) {
		t.Fatalf("dimensions: %+v", v)
	}
	for axis, costs := range map[string][]string{"none": {"0.81"}, "model": {"0.6", "0.21"}, "userId": {"0.81"}} {
		groups := rows[0].Axes[axis]
		if len(groups) != len(costs) {
			t.Fatalf("%s: %+v", axis, groups)
		}
		for i, want := range costs {
			if got := groups[i].Cost; got == nil || *got != want {
				t.Errorf("%s %s: cost = %v, want %s", axis, groups[i].Group, got, want)
			}
		}
	}
}
