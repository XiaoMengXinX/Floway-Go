package core

import (
	"strings"
	"testing"
)

func TestContributionRegistry(t *testing.T) {
	r := GetUpstreamContributionRegistry[string](t.Name())
	t.Cleanup(r.ResetForTesting)
	if r != GetUpstreamContributionRegistry[string](t.Name()) {
		t.Fatal("registry identity changed")
	}
	set := func(entries []ContributionEntry[string], same func(string, string) bool) bool {
		t.Helper()
		changed, err := r.SetPluginOverlay("p", entries, same)
		if err != nil {
			t.Fatal(err)
		}
		return changed
	}
	entries := []ContributionEntry[string]{{"one", "value"}, {"two", "other"}}
	if !set(entries, nil) || set(entries, nil) {
		t.Fatal("overlay change detection")
	}
	if set([]ContributionEntry[string]{entries[1], entries[0]}, nil) {
		t.Fatal("reordering changed overlay")
	}
	if _, err := r.SetPluginOverlay("q", []ContributionEntry[string]{{"new", "new"}, entries[0]}, nil); err == nil || err.Error() != `"TestContributionRegistry" contribution "one" conflicts with plugin "p".` {
		t.Fatal(err)
	}
	if _, ok := r.Find("new"); ok {
		t.Fatal("partially applied batch")
	}
	if _, err := r.SetPluginOverlay("p", []ContributionEntry[string]{entries[0], entries[0]}, nil); err == nil || err.Error() != `Plugin "p" registers duplicate "TestContributionRegistry" contribution "one".` {
		t.Fatal(err)
	}
	entries[0].Value = "VALUE"
	if set(entries, strings.EqualFold) {
		t.Fatal("equivalent replacement")
	}
	if item, ok := r.Find("one"); !ok || item.PluginID != "p" || item.Value != "value" {
		t.Fatal(item, ok)
	}
	if !set(entries[1:], nil) {
		t.Fatal("replacement")
	}
	if _, ok := r.Find("one"); ok {
		t.Fatal("old entry present")
	}
	if !r.ClearPluginOverlay("p") || r.ClearPluginOverlay("p") {
		t.Fatal("clear")
	}
	set(entries, nil)
	r.ResetForTesting()
	if _, ok := r.Find("two"); ok {
		t.Fatal("reset")
	}
}
