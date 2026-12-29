package runtime

import (
	"context"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type countingDriver struct {
	PluginContributionDriver
	commits *int
}

func (d countingDriver) InspectUsage(context.Context, []ManifestEntry, Repository) (map[string]*jsonx.Array, error) {
	return nil, nil
}

func (d countingDriver) Deactivate(string) (bool, error) { return true, nil }

func (d countingDriver) CommitChanges() error {
	*d.commits++
	return nil
}

type slicedDriver struct {
	countingDriver
	kinds []string
}

func TestDriverIdentityDuringBootAndReset(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		drivers func(countingDriver) []PluginContributionDriver
		want    int
	}{
		{"slice fields", func(d countingDriver) []PluginContributionDriver {
			return []PluginContributionDriver{slicedDriver{d, []string{"one"}}, slicedDriver{d, []string{"one"}}}
		}, 2},
		{"equal values", func(d countingDriver) []PluginContributionDriver {
			return []PluginContributionDriver{d, d}
		}, 2},
		{"same pointer", func(d countingDriver) []PluginContributionDriver {
			return []PluginContributionDriver{&d, &d}
		}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var commits int
			m := NewPluginManager(tc.drivers(countingDriver{commits: &commits}), PluginManagerOptions{})
			// A missing archive deactivates the record and batches the changed drivers.
			files := &fixture{trace: jsonx.NewArray()}
			if _, err := m.LoadAllEnabled(t.Context(), recordDB(testRecord("p", "1")), files); err != nil {
				t.Fatal(err)
			}
			if commits != tc.want {
				t.Fatalf("boot commits = %d, want %d", commits, tc.want)
			}
			commits = 0
			if err := m.ResetForTesting(); err != nil {
				t.Fatal(err)
			}
			if commits != tc.want {
				t.Fatalf("reset commits = %d, want %d", commits, tc.want)
			}
		})
	}
}
