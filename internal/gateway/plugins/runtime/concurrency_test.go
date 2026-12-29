package runtime

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type usageDriver struct {
	PluginContributionDriver
	inspect func([]ManifestEntry) (map[string]*jsonx.Array, error)
}

func (d *usageDriver) InspectUsage(_ context.Context, entries []ManifestEntry, _ Repository) (map[string]*jsonx.Array, error) {
	return d.inspect(entries)
}

func TestConcurrentUsageInDriverOrder(t *testing.T) {
	t.Parallel()
	ready := make(chan struct{})
	first := jsonx.NewObject(jsonx.M("contributionId", "first"))
	second := jsonx.NewObject(jsonx.M("contributionId", "second"))
	drivers := []PluginContributionDriver{
		&usageDriver{inspect: func([]ManifestEntry) (map[string]*jsonx.Array, error) {
			<-ready
			return map[string]*jsonx.Array{"p": jsonx.NewArray(first)}, nil
		}},
		&usageDriver{inspect: func([]ManifestEntry) (map[string]*jsonx.Array, error) {
			close(ready)
			return map[string]*jsonx.Array{"p": jsonx.NewArray(second, first)}, nil
		}},
	}
	m := NewPluginManager(drivers, PluginManagerOptions{})
	reports, err := m.ListReports(t.Context(), recordDB(testRecord("p", "1")))
	if err != nil {
		t.Fatal(err)
	}
	usage := arr(reports.At(0).(*jsonx.Object), "inUse")
	if usage.Len() != 3 || usage.At(0) != first || usage.At(1) != second || usage.At(2) != first {
		t.Fatalf("unexpected inUse: %v", usage.Items())
	}
}

func TestImmediateUsageResults(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		first, second error
	}{
		{"success", nil, nil},
		{"rejections", errors.New("A"), errors.New("B")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			starts := make(chan string, 2)
			driver := func(name string, err error) *usageDriver {
				return &usageDriver{inspect: func([]ManifestEntry) (map[string]*jsonx.Array, error) {
					starts <- name
					return nil, err
				}}
			}
			m := NewPluginManager([]PluginContributionDriver{driver("A", tc.first), driver("B", tc.second)}, PluginManagerOptions{})
			_, err := m.ListReports(t.Context(), recordDB(testRecord("p", "1")))
			if err != tc.first {
				t.Fatalf("error = %v, want %v", err, tc.first)
			}
			if len(starts) != 2 || <-starts != "A" || <-starts != "B" {
				t.Fatal("expected both drivers to start in registration order before return")
			}
		})
	}
}

func TestUsageRejectsWhileAnotherDriverIsPending(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		reject := make(chan struct{})
		want := errors.New("second")
		drivers := []PluginContributionDriver{
			&usageDriver{inspect: func([]ManifestEntry) (map[string]*jsonx.Array, error) {
				<-release
				return nil, errors.New("first")
			}},
			&usageDriver{inspect: func([]ManifestEntry) (map[string]*jsonx.Array, error) {
				<-reject
				return nil, want
			}},
		}
		m := NewPluginManager(drivers, PluginManagerOptions{})
		done := make(chan error, 1)
		go func() {
			_, err := m.ListReports(t.Context(), recordDB(testRecord("p", "1")))
			done <- err
		}()
		synctest.Wait()
		close(reject)
		synctest.Wait()
		defer close(release)
		select {
		case err := <-done:
			if err != want {
				t.Fatalf("error = %v, want %v", err, want)
			}
		default:
			t.Fatal("still waiting for the first driver after the second rejected")
		}
	})
}

func TestUnknownUsageID(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		refs *jsonx.Array
	}{
		{"empty", jsonx.NewArray()},
		{"nonempty", jsonx.NewArray(jsonx.NewObject(jsonx.M("contributionId", "one")))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			driver := &usageDriver{inspect: func([]ManifestEntry) (map[string]*jsonx.Array, error) {
				return map[string]*jsonx.Array{"q": tc.refs}, nil
			}}
			m := NewPluginManager([]PluginContributionDriver{driver}, PluginManagerOptions{})
			reports, err := m.ListReports(t.Context(), recordDB(testRecord("p", "1")))
			if tc.refs.Len() == 0 {
				if err != nil || arr(reports.At(0).(*jsonx.Object), "inUse").Len() != 0 {
					t.Fatalf("empty refs: reports = %v, err = %v", reports, err)
				}
				return
			}
			var typeErr *jsonx.TypeError
			if !errors.As(err, &typeErr) || err.Error() != "Cannot read properties of undefined (reading 'push')" {
				t.Fatalf("got %T: %v", err, err)
			}
		})
	}
}
