package migrations_test

import (
	"reflect"
	"testing"
)

func TestChatGPTQuotaLabelMigration(t *testing.T) {
	db := databaseAt(t, "0128_passkeys_and_site_public_origin.sql")
	for _, provider := range []struct{ id, kind string }{{"chat", "chatgpt"}, {"other", "custom"}} {
		if _, err := db.Exec("INSERT INTO upstreams (id, kind, name, created_at, updated_at, config_json, hue) VALUES (?, ?, ?, '', '', '{}', 0)", provider.id, provider.kind, provider.id); err != nil {
			t.Fatal(err)
		}
	}
	const window = "quota.window.used_percent"
	const canonical = `{"limit":"codex","window_seconds":300}`
	const premium = `{"limit":"premium","window_seconds":300}`
	const unnamed = `{"limit":"","window_seconds":300}`
	type key struct {
		upstream, metric, labels string
		bucket                   int
	}
	type sample struct {
		timestamp int
		value     float64
	}
	seed := func(k key, s sample) {
		t.Helper()
		if _, err := db.Exec("INSERT INTO upstream_metrics (upstream_id, metric_name, metric_labels, bucket, timestamp, value) VALUES (?, ?, ?, ?, ?, ?)", k.upstream, k.metric, k.labels, k.bucket, s.timestamp, s.value); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		bucket   int
		samples  map[string]sample
		expected sample
	}{
		{0, map[string]sample{premium: {5, 1}, unnamed: {6, 2}}, sample{6, 2}},
		{1, map[string]sample{premium: {60005, 3}, unnamed: {60004, 4}, canonical: {60006, 5}}, sample{60006, 5}},
		{2, map[string]sample{premium: {120005, 6}, unnamed: {120005, 7}, canonical: {120005, 8}}, sample{120005, 8}},
		{3, map[string]sample{premium: {180005, 9}, unnamed: {180005, 10}}, sample{180005, 9}},
		{4, map[string]sample{premium: {240006, 11}, canonical: {240005, 12}}, sample{240006, 11}},
	}
	want := map[key]sample{}
	for _, c := range cases {
		for labels, value := range c.samples {
			seed(key{"chat", window, labels, c.bucket}, value)
		}
		want[key{"chat", window, canonical, c.bucket}] = c.expected
	}
	for i, k := range []key{
		{"chat", window, `{"limit":"gpt-5","window_seconds":300}`, 0},
		{"chat", window, `{"limit":"premium","window_seconds":"300"}`, 0},
		{"chat", window, `{"limit":"premium","window_seconds":true}`, 0},
		{"chat", window, `{"limit":"premium"}`, 0},
		{"chat", window, `{"limit":null,"window_seconds":300}`, 0},
		{"chat", "unrelated.metric", premium, 0},
		{"other", window, premium, 0},
		{"missing", window, premium, 0},
	} {
		value := sample{10, float64(i + 20)}
		seed(k, value)
		want[k] = value
	}
	fractional := sample{11, 42}
	seed(key{"chat", window, `{"extra":"keep","limit":"premium","window_seconds":2.5}`, 0}, fractional)
	want[key{"chat", window, `{"extra":"keep","limit":"codex","window_seconds":2.5}`, 0}] = fractional

	if err := applyThrough(db, "0131_unify_chatgpt_quota_metric_labels.sql"); err != nil {
		t.Fatal(err)
	}
	rows, err := db.Query("SELECT upstream_id, metric_name, metric_labels, bucket, timestamp, value FROM upstream_metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[key]sample{}
	for rows.Next() {
		var k key
		var s sample
		if err := rows.Scan(&k.upstream, &k.metric, &k.labels, &k.bucket, &s.timestamp, &s.value); err != nil {
			t.Fatal(err)
		}
		got[k] = s
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("migration changed wrong metric samples:\ngot  %#v\nwant %#v", got, want)
	}
}
