package migrations_test

import (
	"fmt"
	"strings"
	"testing"
)

func TestMigrationObjectNames(t *testing.T) {
	for _, tc := range []struct {
		from, to, allowed, tables, indexes string
	}{
		{"0008_add_upstream_configs.sql", "0009_provider_accounting_identity.sql", "canonical_models", "__model_name_source __model_name_migration", ""},
		{"0009_provider_accounting_identity.sql", "0010_unified_upstreams.sql", "copilot_upstream_ids telemetry_upstreams usage_merged performance_summary_merged performance_latency_buckets_merged", "__copilot_upstream_migration __custom_sort_offset __usage_upstream_rewrite __performance_summary_upstream_rewrite __performance_latency_upstream_rewrite", ""},
		{"0011_drop_models_cache_v2.sql", "0011_usage_cost_snapshot.sql", "", "__usage_lookup_key", "idx___usage_lookup_key_rowid"},
		{"0018_consolidate_deepseek_flag.sql", "0019_usage_billing_dimensions.sql", "usage_new", "usage_dimensions", ""},
		{"0053_usage_pricing_selector.sql", "0054_model_pricing.sql", "cost_entries cost_rates model_pricing", "", ""},
		{"0061_agent_setup_claude_settings.sql", "0062_usage_billing_metrics.sql", "usage_prices model_rates shifted_decimals per_token_prices", "", ""},
		{"0062_usage_billing_metrics.sql", "0063_model_alias_kind.sql", "model_aliases_new", "model_aliases_with_open_kind", ""},
		{"0063_model_alias_kind.sql", "0064_performance_operation.sql", "performance_summary_new performance_buckets_new", "performance_summary_with_open_operation performance_buckets_with_open_operation", ""},
		{"0073_rewrite_role_flags.sql", "0074_upstream_hue.sql", "upstreams_new", "upstreams_with_hue", ""},
		{"0082_expiration_sweep_integrity.sql", "0083_canonical_protocol_names.sql", "renamed_endpoints renamed_flags", "", ""},
		{"0101_proxy_backoff_references.sql", "0102_upstream_models_table.sql", "previous_upstreams previous_backoffs", "_migration_0102_proxy_upstream_backoffs _migration_0102_upstream_sources upstreams_new", ""},
		{"0104_drop_vendor_kimi_flag.sql", "0105_drop_upstream_kind_check.sql", "previous_upstreams previous_backoffs previous_models previous_manual_models", "_migration_0105_proxy_upstream_backoffs _migration_0105_upstream_models _migration_0105_upstream_manual_models upstreams_new", ""},
		{"0105_drop_upstream_kind_check.sql", "0106_drop_usage_model_key.sql", "merged_groups merged_rows idx_merged_rows_group limb_sums merged_quantities", "", "_tmp_usage_new_exact_decimal"},
		{"0108_api_key_enabled.sql", "0109_upstream_options.sql", "option_flags override_sources converted_overrides", "", ""},
	} {
		t.Run(tc.to, func(t *testing.T) {
			t.Parallel()
			db := databaseAt(t, tc.from)
			for name := range strings.FieldsSeq(tc.tables + " " + tc.indexes) {
				if _, err := db.Exec("CREATE TABLE " + name + "(x)"); err != nil {
					t.Fatal(err)
				}
				want := "table " + name + " already exists"
				if name == tc.indexes {
					want = "there is already a table named " + name
				}
				if err := applyThrough(db, tc.to); err == nil || err.Error() != want {
					t.Fatalf("%s: got %v, want %s", name, err, want)
				}
				if _, err := db.Exec("DROP TABLE " + name); err != nil {
					t.Fatal(err)
				}
			}
			for name := range strings.FieldsSeq(tc.allowed) {
				if _, err := db.Exec("CREATE TABLE " + name + "(x)"); err != nil {
					t.Fatal(err)
				}
			}
			if err := applyThrough(db, tc.to); err != nil {
				t.Fatal(err)
			}
			for name := range strings.FieldsSeq(tc.allowed) {
				if _, err := db.Exec("SELECT x FROM " + name); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestQuantityWithNUL(t *testing.T) {
	db := databaseAt(t, "0105_drop_upstream_kind_check.sql")
	cases := []struct{ a, b, want string }{
		{`'1'||char(0)||'01'`, `'1.123456789'`, "2.123456789"},
		{`'1234567890123'||char(0)||'001'`, `'1.2'`, "1234506789013.5"},
		{`x'31322e330034'`, `'1.123456789'`, "13.123456792"},
		{`x'312e32003131313131313131'`, `'1'`, "2.2"},
		{`x'3100000000000000000000000033'`, `'1'`, "1000000001"},
		{`'1'||char(0)||'.2'`, `'1'||char(0)||'.2'`, "2"},
		{`'1'||char(0)||'.2'`, `'2'||char(0)||'.123456789012'`, "3"},
		{`'1'||char(0)||'.2'`, `x'3132002e3334'`, "13"},
		{`'2'||char(0)||'.123456789012'`, `'2'||char(0)||'.123456789012'`, "4"},
		{`'2'||char(0)||'.123456789012'`, `x'3132002e3334'`, "14"},
		{`'9'||char(0)||'0000'`, `'1.5'||char(0)||'.55'`, "2.4"},
		{`'9'||char(0)||'0000'`, `'.2'`, "1.1"},
		{`'9'||char(0)||'0000'`, `'1.20'`, "1.29"},
		{`'9'||char(0)||'0000'`, `'1.2.3'`, "0.021"},
		{`'9'||char(0)||'0000'`, `'12345678.9'`, "12345679.8"},
		{`'9'||char(0)||'0000'`, `'字.23'`, "0.09"},
		{`'9'||char(0)||'0000'`, `cast('字.23' as blob)`, "0.0009"},
		{`'9'||char(0)||'0000'`, `cast('12.30' as blob)`, "12.39"},
		{`'9'||char(0)||'0000'`, `x'3132002e3334'`, "21"},
		{`'9'||char(0)||'0000'`, `x'31322e33340035'`, "0.1243"},
		{`'1.5'||char(0)||'.55'`, `'1'||char(0)||'0'`, "1.6"},
		{`'123456789012'||char(0)||'.1'`, `x'3132002e3334'`, "123456789024"},
		{`'1'||char(0)||'0'`, `'.2'`, "0.3"},
		{`'1'||char(0)||'0'`, `'1.20'`, "1.21"},
		{`'1'||char(0)||'0'`, `'1.2.3'`, "0.013"},
		{`'1'||char(0)||'0'`, `'12345678.9'`, "12345679"},
		{`'1'||char(0)||'0'`, `'字.23'`, "0.01"},
		{`'1'||char(0)||'0'`, `cast('字.23' as blob)`, "0.0001"},
		{`'1'||char(0)||'0'`, `cast('12.30' as blob)`, "12.31"},
		{`'1'||char(0)||'0'`, `x'3132002e3334'`, "13"},
		{`'1'||char(0)||'0'`, `x'31322e33340035'`, "0.1235"},
		{`'1'`, `x'3132002e3334'`, "13"},
		{`'999999999999'`, `x'3132002e3334'`, "1000000000011"},
		{`'099'`, `x'3132002e3334'`, "111"},
		{`x'3132002e3334'`, `x'3132002e3334'`, "24"},
	}
	for _, tc := range cases {
		if tc.a != tc.b {
			tc.a, tc.b = tc.b, tc.a
			cases = append(cases, tc)
		}
	}
	for i, tc := range cases {
		query := fmt.Sprintf("INSERT INTO usage(key_id,model,model_key,hour,metric,quantity) VALUES(?1,'m','a','h','t',%s),(?1,'m','b','h','t',%s)", tc.a, tc.b)
		if _, err := db.Exec(query, i); err != nil {
			t.Fatal(err)
		}
	}
	if err := applyThrough(db, "0106_drop_usage_model_key.sql"); err != nil {
		t.Fatal(err)
	}
	for i, tc := range cases {
		var got string
		if err := db.QueryRow("SELECT quantity FROM usage WHERE key_id=?", i).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Errorf("%s + %s = %s, want %s", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestRateErrorOrder(t *testing.T) {
	for _, key := range []string{"input", "output", "a"} {
		for _, tc := range []struct{ number, bad, want string }{
			{"1e-9223372036854775808", `"bad":-1`, "integer overflow"},
			{"1e-9223372036854775808", `"$bad":1`, "integer overflow"},
			{"1e-450", `"$bad":1`, "malformed JSON"},
			{"1e-398", `"$bad":1`, "malformed JSON"},
			{"0e-396", `"$bad":1`, "malformed JSON"},
			{"0." + strings.Repeat("0", 397) + "1", `"$bad":1`, "malformed JSON"},
			{"0." + strings.Repeat("0", 510) + "1", `"$bad":1`, "malformed JSON"},
			{"1.2e-399", `"$bad":1`, "malformed JSON"},
		} {
			t.Run(key+"/"+tc.number[:min(len(tc.number), 12)], func(t *testing.T) {
				t.Parallel()
				db := databaseAt(t, "0061_agent_setup_claude_settings.sql")
				config := fmt.Sprintf(`{"models":[{"pricing":{"entries":[{"rates":{"%s":%s,%s}}]}}]}`, key, tc.number, tc.bad)
				if _, err := runStep(db, upstream("custom", row{"config_json": config})); err != nil {
					t.Fatal(err)
				}
				if err := applyThrough(db, "0062_usage_billing_metrics.sql"); err == nil || err.Error() != tc.want {
					t.Fatalf("got %v, want %s", err, tc.want)
				}
			})
		}
	}
}

func TestLegacyUpstreamDependencies(t *testing.T) {
	for _, tc := range []struct{ from, to string }{
		{"0101_proxy_backoff_references.sql", "0102_upstream_models_table.sql"},
		{"0104_drop_vendor_kimi_flag.sql", "0105_drop_upstream_kind_check.sql"},
	} {
		for object, ddl := range map[string]string{
			"view v":      "CREATE VIEW v AS SELECT id FROM upstreams",
			"trigger trg": "CREATE TRIGGER trg AFTER UPDATE ON api_keys BEGIN SELECT id FROM upstreams; END",
		} {
			t.Run(tc.to+"/"+object, func(t *testing.T) {
				t.Parallel()
				db := databaseAt(t, tc.from)
				if _, err := db.Exec(ddl); err != nil {
					t.Fatal(err)
				}
				want := "error in " + object + ": no such table: main.upstreams"
				if err := applyThrough(db, tc.to); err == nil || err.Error() != want {
					t.Fatalf("got %v, want %s", err, want)
				}
			})
		}
	}
}

func TestMigrationUpdateTriggers(t *testing.T) {
	const setup = "INSERT INTO agent_setup VALUES('t',1,'{}',1,100,1,1)"
	for _, tc := range []struct{ from, to, table, seed string }{
		{"0025_drop_messages_count_tokens.sql", "0025_responses_item_metadata.sql", "responses_items", "INSERT INTO responses_items(id,item_type,created_at) VALUES('a','t',10)"},
		{"0060_agent_setup.sql", "0061_agent_setup_claude_settings.sql", "agent_setup", setup},
		{"0079_copilot_seat_plan.sql", "0080_agent_setup_claude_opt_outs.sql", "agent_setup", setup},
	} {
		t.Run(tc.to, func(t *testing.T) {
			t.Parallel()
			db := databaseAt(t, tc.from)
			if _, err := db.Exec(tc.seed + ";CREATE TABLE audit(x);CREATE TRIGGER log AFTER UPDATE ON " + tc.table + " BEGIN INSERT INTO audit VALUES(1);END"); err != nil {
				t.Fatal(err)
			}
			if err := applyThrough(db, tc.to); err != nil {
				t.Fatal(err)
			}
			if n := len(tableRows(t, db, "audit")); n != 2 {
				t.Fatalf("got %d updates, want 2", n)
			}
		})
	}
}

func TestOrphanedModels(t *testing.T) {
	db := databaseAt(t, "0108_api_key_enabled.sql")
	if _, err := db.Exec(`PRAGMA foreign_keys=OFF;
  INSERT INTO upstream_manual_models VALUES('missing',0,'u','p','chat','{"flagOverrides":{"custom-tool-shim":true}}');
  INSERT INTO upstream_models VALUES('missing','m','u','chat','auto',0,'{"flagOverrides":{}}');
  PRAGMA foreign_keys=ON`); err != nil {
		t.Fatal(err)
	}
	if err := applyThrough(db, "0109_upstream_options.sql"); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{"SELECT config_json FROM upstream_manual_models", "SELECT model_json FROM upstream_models"} {
		var got string
		if err := db.QueryRow(query).Scan(&got); err != nil || got != "{}" {
			t.Errorf("%s: got %s, err = %v", query, got, err)
		}
	}
}

func TestTelemetryGroupingWithExtraColumn(t *testing.T) {
	db := databaseAt(t, "0009_provider_accounting_identity.sql")
	for _, tc := range []struct{ table, columns, values, metric string }{
		{"usage", "", "", "requests"},
		{"performance_summary", ",metric_scope,source_api,target_api,stream,runtime_location", ",'request_total','messages','messages',0,'X'", "requests"},
		{"performance_latency_buckets", ",metric_scope,source_api,target_api,stream,runtime_location,lower_ms,upper_ms", ",'request_total','messages','messages',0,'X',0,10", "count"},
	} {
		if _, err := db.Exec("ALTER TABLE " + tc.table + " ADD COLUMN new_upstream TEXT"); err != nil {
			t.Fatal(err)
		}
		for i := 1; i <= 2; i++ {
			q := "INSERT INTO " + tc.table + "(key_id,model,model_key,hour,upstream," + tc.metric + tc.columns + ") VALUES('k','m','x','h',?,?" + tc.values + ")"
			if _, err := db.Exec(q, fmt.Sprintf("u%d", i), i); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := applyThrough(db, "0010_unified_upstreams.sql"); err != nil {
		t.Fatal(err)
	}
	for table, metric := range map[string]string{"usage": "requests", "performance_summary": "requests", "performance_latency_buckets": "count"} {
		var got string
		if err := db.QueryRow("SELECT group_concat(upstream||'='||" + metric + " ORDER BY upstream) FROM " + table).Scan(&got); err != nil || got != "u1=1,u2=2" {
			t.Errorf("%s: got %s, err = %v", table, got, err)
		}
	}
}

func TestQuantityNegativeCarry(t *testing.T) {
	db := databaseAt(t, "0105_drop_upstream_kind_check.sql")
	cases := []struct {
		quantity string
		count    int
		want     string
	}{
		{"-99999999", 11, "-99999989"},
		{"-99999999", 12, "-199999988"},
		{"-9999999.9", 11, "-9999998.9"},
		{"-99999999.012345678", 11, "-99999989.135802458"},
	}
	for i, tc := range cases {
		for j := range tc.count {
			if _, err := db.Exec("INSERT INTO usage(key_id,model,model_key,hour,metric,quantity) VALUES(?,'m',?,'h','t',?)", i, j, tc.quantity); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := applyThrough(db, "0106_drop_usage_model_key.sql"); err != nil {
		t.Fatal(err)
	}
	for i, tc := range cases {
		got := queryRows(t, db, "SELECT quantity FROM usage WHERE key_id=?", i)[0]["quantity"]
		if got != tc.want {
			t.Errorf("%d x %s = %s, want %s", tc.count, tc.quantity, got, tc.want)
		}
	}
}
