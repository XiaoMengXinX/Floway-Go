package migrations_test

import (
	"reflect"
	"strings"
	"testing"
)

func TestMigrationInputs(t *testing.T) {
	const accounts = `INSERT INTO github_accounts(user_id,token,login) VALUES(10,'a','first'),(9223372036854775807,'b','last');`
	for _, tc := range []struct {
		name, from, to, seed, query string
		want                        []row
		failure                     *vectorError
	}{
		{
			name: "0008 existing index", from: "0007_performance_query_indexes.sql", to: "0008_add_upstream_configs.sql",
			seed: `CREATE TABLE upstream_configs(sort_order, created_at);
				CREATE INDEX idx_upstream_configs_sort ON upstream_configs(sort_order, created_at)`,
			failure: &vectorError{Code: 1, Message: "index idx_upstream_configs_sort already exists"},
		},
		{
			name: "0009 missing backoffs", from: "0008_add_upstream_configs.sql", to: "0009_provider_accounting_identity.sql",
			seed: "DROP TABLE account_model_backoffs",
		},
		{
			name: "0010 large integer account", from: "0009_provider_accounting_identity.sql", to: "0010_unified_upstreams.sql",
			seed:  accounts + `INSERT INTO config VALUES('github_account_order','[9223372036854775808]')`,
			query: "SELECT name, sort_order FROM upstreams ORDER BY name",
			want:  []row{{"name": "first", "sort_order": int64(1)}, {"name": "last", "sort_order": int64(0)}},
		},
		{
			name: "0010 sort order overflow", from: "0009_provider_accounting_identity.sql", to: "0010_unified_upstreams.sql",
			seed: `INSERT INTO github_accounts(user_id,token,login) VALUES(1,'a','a'),(2,'b','b');
				INSERT INTO config VALUES('github_account_order','{"9223372036854775806":2}')`,
			query: "SELECT typeof(sort_order) AS class, CAST(sort_order AS TEXT) AS value FROM upstreams WHERE name='a'",
			want:  []row{{"class": "real", "value": "9.2233720368547758e+18"}},
		},
		{
			name: "0010 large scalar account", from: "0009_provider_accounting_identity.sql", to: "0010_unified_upstreams.sql",
			seed:    accounts + `INSERT INTO config VALUES('github_account_order','9223372036854775808')`,
			failure: &vectorError{Code: 1299, Message: "NOT NULL constraint failed: __github_account_order.sort_order"},
		},
		{
			name: "0011 price before NUL", from: "0011_drop_models_cache_v2.sql", to: "0011_usage_cost_snapshot.sql",
			seed:  `INSERT INTO usage(key_id,model,hour,model_key) VALUES('k','m','h','claude-opus-4-5'||char(0)||'ab')`,
			query: "SELECT cost_json FROM usage",
			want:  []row{{"cost_json": `{"input":5,"output":25,"cache_read":0.5,"cache_write":6.25}`}},
		},
		{
			name: "0020 unmatched Azure config", from: "0019_usage_billing_dimensions.sql", to: "0020_migrate_azure_pricing_keys.sql",
			seed: `INSERT INTO upstreams(id,provider,name,created_at,updated_at,config_json) VALUES
				('a','azure','n','','',CAST('{}' AS BLOB)),('b','azure','n','','','{}'||char(0)||'"cache_read"')`,
			query: "SELECT config_json FROM upstreams ORDER BY id",
			want:  []row{{"config_json": []byte("{}")}, {"config_json": "{}\x00\"cache_read\""}},
		},
		{
			name: "0042 non-object configs", from: "0041_dump_records.sql", to: "0042_custom_apikey_rename.sql",
			seed: `INSERT INTO upstreams(id,provider,name,created_at,updated_at,config_json)
				SELECT key,'custom','n','','',value FROM json_each('["[]","null","42","\"test\""]')`,
			query: "SELECT config_json, count(*) AS n FROM upstreams GROUP BY config_json",
			want:  []row{{"config_json": `{"authStyle":"bearer"}`, "n": int64(4)}},
		},
		{
			name: "0050 existing buckets", from: "0049_flatten_model_flag_overrides.sql", to: "0050_perf_ttft_tpot.sql",
			seed: "CREATE TABLE performance_buckets(x)",
		},
		{
			name: "0050 missing summary", from: "0049_flatten_model_flag_overrides.sql", to: "0050_perf_ttft_tpot.sql",
			seed: "DROP TABLE performance_summary",
		},
		{
			name: "0074 hue for NULL ids", from: "0073_rewrite_role_flags.sql", to: "0074_upstream_hue.sql",
			seed: `INSERT INTO upstreams(id,provider,name,created_at,updated_at,config_json,color) VALUES
				(NULL,'custom','a','','','{}','#ff0000'),(NULL,'custom','b','','','{}','cyan')`,
			query: "SELECT hue FROM upstreams ORDER BY name",
			want:  []row{{"hue": int64(29)}, {"hue": int64(209)}},
		},
		{
			name: "0096 NULL upstream id", from: "0094_user_preferences.sql", to: "0096_access_control.sql",
			seed:    `INSERT INTO upstreams(id,provider,name,created_at,updated_at,config_json,hue) VALUES(NULL,'custom','n','','','{}',0)`,
			failure: &vectorError{Code: 1299, Message: "NOT NULL constraint failed: upstreams.sort_order"},
		},
		{
			name: "0102 manual model rowids", from: "0101_proxy_backoff_references.sql", to: "0102_upstream_models_table.sql",
			seed: `INSERT INTO upstreams(id,provider,name,created_at,updated_at,config_json,hue) VALUES
				('z','custom','n','','','{"models":[{"upstreamModelId":"x"}]}',0),
				('a','custom','n','','','{"models":[{"upstreamModelId":"x"}]}',0)`,
			query: "SELECT upstream_id FROM upstream_manual_models ORDER BY rowid",
			want:  []row{{"upstream_id": "z"}, {"upstream_id": "a"}},
		},
		{
			name: "0102 string models", from: "0101_proxy_backoff_references.sql", to: "0102_upstream_models_table.sql",
			seed: `WITH models(value) AS (SELECT json_array(' { "id": "x", "upstreamModelId":"m", "kind":"chat" }', '{id:"y",upstreamModelId:"n",kind:"chat",}'))
				INSERT INTO upstreams(id,provider,name,created_at,updated_at,config_json,models_cache_json,hue)
				SELECT 'u','custom','n','','', json_object('models',json(value)), json_object('models',json(value),'fetchedAt',1),0 FROM models`,
			query: `SELECT model_json, config_json FROM upstream_models JOIN upstream_manual_models USING(upstream_id,upstream_model_id) ORDER BY position`,
			want: []row{
				{"model_json": ` { "id": "x", "upstreamModelId":"m", "kind":"chat" }`, "config_json": ` { "id": "x", "upstreamModelId":"m", "kind":"chat" }`},
				{"model_json": `{id:"y",upstreamModelId:"n",kind:"chat",}`, "config_json": `{id:"y",upstreamModelId:"n",kind:"chat",}`},
			},
		},
		{
			name: "0106 decimal groups and price order", from: "0105_drop_upstream_kind_check.sql", to: "0106_drop_usage_model_key.sql",
			seed: `INSERT INTO usage(rowid,key_id,model,model_key,hour,metric,quantity,unit_price) VALUES
				(1,'z','m','x','h','t','007.50',NULL),
				(2,'a','m','x','h','t','1.0e+1',NULL),(3,'a','m','y','h','t','1.0e+1',NULL),
				(4,'b','m','x','h','t','-12345678',NULL),(5,'b','m','y','h','t','1.2',NULL),
				(6,'c','m','x','h','t','1.23',NULL),(7,'c','m','y','h','t','-123456789',NULL),
				(8,'d','m','x','h','t','__EXACT_DECIMAL_PENDING__',NULL),
				(9,'f','m','x','h','t','.',NULL),(10,'f','m','y','h','t','.',NULL),
				(11,'g','m','x','h','t','-99999999','1'),(12,'g','m','y','h','t','-99999999','9'||char(0)||'x'),
				(13,'i','m','x','h','t','-90000000','1'),(14,'i','m','y','h','t','-90000000',CAST('2' AS BLOB)),
				(-2,'e','m','x','h','t','1','1'),(-1,'e','m','y','h','t','2','2')`,
			query: "SELECT key_id, quantity, unit_price FROM usage ORDER BY rowid",
			want: []row{
				{"key_id": "a", "quantity": "0.002", "unit_price": nil},
				{"key_id": "b", "quantity": "12345679.2", "unit_price": nil},
				{"key_id": "c", "quantity": "3456790.23", "unit_price": nil},
				{"key_id": "d", "quantity": "0", "unit_price": nil},
				{"key_id": "e", "quantity": "3", "unit_price": "1"},
				{"key_id": "f", "quantity": "__EXACT_DECIMAL_PENDING__", "unit_price": nil},
				{"key_id": "g", "quantity": "-199999998", "unit_price": "9"},
				{"key_id": "i", "quantity": "-180000000", "unit_price": "2"},
				{"key_id": "z", "quantity": "007.50", "unit_price": nil},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := databaseAt(t, tc.from)
			if _, err := db.Exec(tc.seed); err != nil {
				t.Fatal(err)
			}
			if diff := diffError(tc.failure, applyThrough(db, tc.to)); diff != "" {
				t.Fatal(diff)
			}
			if tc.failure != nil {
				if names := ledger(t, db); names[len(names)-1] != tc.from {
					t.Fatal(names)
				}
			}
			if tc.query != "" {
				if got := queryRows(t, db, tc.query); !reflect.DeepEqual(got, tc.want) {
					t.Errorf("got %#v, want %#v", got, tc.want)
				}
			}
		})
	}
}

func TestExistingAgentSettingsKeepWhitespace(t *testing.T) {
	for _, tc := range []struct{ from, to, config string }{
		{"0060_agent_setup.sql", "0061_agent_setup_claude_settings.sql", `{ "claudeCode": { "cleanupPeriodDays": null, "optOutAiAttribution": null } }`},
		{"0067_drop_global_telemetry_grant.sql", "0068_agent_setup_fable_model.sql", `{ "claudeCode": { "defaultFableModel": null } }`},
		{"0079_copilot_seat_plan.sql", "0080_agent_setup_claude_opt_outs.sql", `{ "claudeCode": { "disableAutoMemory": null, "disableAgentView": null } }`},
		{"0096_access_control.sql", "0097_agent_setup_disable_artifact.sql", `{ "claudeCode": { "disableArtifact": null } }`},
	} {
		t.Run(tc.to, func(t *testing.T) {
			t.Parallel()
			db := databaseAt(t, tc.from)
			if _, err := db.Exec("INSERT INTO agent_setup VALUES('t', 1, ?, 0, 1, 0, 0)", tc.config); err != nil {
				t.Fatal(err)
			}
			if err := applyThrough(db, tc.to); err != nil {
				t.Fatal(err)
			}
			if got := queryRows(t, db, "SELECT configuration_json FROM agent_setup")[0]["configuration_json"]; got != tc.config {
				t.Errorf("got %q, want %q", got, tc.config)
			}
		})
	}
}

func TestRetireMissingFileKeys(t *testing.T) {
	for _, level := range []string{"0066_expiration_sweeps.sql", "0084_dump_upstream_body.sql"} {
		t.Run(level, func(t *testing.T) {
			t.Parallel()
			db := databaseAt(t, level)
			_, err := db.Exec(`INSERT INTO dump_records(key_id,id,created_at,meta_json,request_headers_json)
				VALUES('k','a',0,'{}','{}'),('k','b',0,'{}','{}'),('k','c',0,'{}','{}');
				UPDATE dump_records SET request_body_descriptor = CASE id WHEN 'a' THEN '{}' WHEN 'b' THEN 'null' ELSE '{"key":null}' END;
				DELETE FROM dump_records`)
			if err != nil {
				t.Fatal(err)
			}
			got := queryRows(t, db, "SELECT file_key, owner_kind, state, collect_after, count(*) AS n FROM spilled_files GROUP BY 1,2,3,4")
			want := []row{{"file_key": nil, "owner_kind": "dump-request", "state": "retired", "collect_after": int64(0), "n": int64(3)}}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("got %#v, want %#v", got, want)
			}
		})
	}
}

func TestSweepNullIdentity(t *testing.T) {
	db := databaseAt(t, "0082_expiration_sweep_integrity.sql")
	if _, err := db.Exec("INSERT INTO expiration_sweeps(domain,key_id,due_at) VALUES('dumps','k',0)"); err != nil {
		t.Fatal(err)
	}
	for _, column := range []string{"domain", "key_id"} {
		_, err := runStep(db, seedStep{SQL: "UPDATE expiration_sweeps SET " + column + "=NULL"})
		if diff := diffError(&vectorError{Code: 1299, Message: "NOT NULL constraint failed: expiration_sweeps." + column}, err); diff != "" {
			t.Error(diff)
		}
	}
}

func TestRatePaths(t *testing.T) {
	for key, message := range map[string]string{"$x": "bad JSON path: '$x'", "": "bad JSON path: ''"} {
		t.Run("key="+key, func(t *testing.T) {
			t.Parallel()
			db := databaseAt(t, "0061_agent_setup_claude_settings.sql")
			config := `{"models":[{"pricing":{"entries":[{"rates":{"` + key + `":1}}]}}]}`
			if _, err := runStep(db, upstream("custom", row{"config_json": config})); err != nil {
				t.Fatal(err)
			}
			err := applyThrough(db, "0062_usage_billing_metrics.sql")
			if diff := diffError(&vectorError{Code: 1, Message: message}, err); diff != "" {
				t.Error(diff)
			}
			if got := queryRows(t, db, "SELECT config_json FROM upstreams")[0]["config_json"]; got != config {
				t.Errorf("stored %q", got)
			}
		})
	}
}

func TestRebuildWithAdditionalColumns(t *testing.T) {
	for _, tc := range []struct {
		from, to, tables string
	}{
		{"0009_provider_accounting_identity.sql", "0010_unified_upstreams.sql", "usage performance_summary performance_latency_buckets"},
		{"0033_proxy_fallback_entries.sql", "0034_ollama_provider.sql", "upstreams"},
		{"0034_ollama_provider.sql", "0035_usage_input_cache_write_1h.sql", "usage"},
		{"0037_copilot_drop_legacy_state_shape.sql", "0038_claude_code_provider.sql", "upstreams"},
		{"0042_custom_apikey_rename.sql", "0043_jina_provider.sql", "search_usage"},
		{"0062_usage_billing_metrics.sql", "0063_model_alias_kind.sql", "model_aliases"},
		{"0063_model_alias_kind.sql", "0064_performance_operation.sql", "performance_summary performance_buckets"},
		{"0064_performance_operation.sql", "0065_responses_state.sql", "api_keys"},
		{"0070_drop_retry_cyber_policy_flag.sql", "0071_model_alias_id.sql", "model_aliases"},
		{"0098_chatgpt_provider.sql", "0099_kimi_code_provider.sql", "upstreams"},
		{"0100_custom_protocol_auth.sql", "0101_proxy_backoff_references.sql", "proxy_upstream_backoffs"},
		{"0101_proxy_backoff_references.sql", "0102_upstream_models_table.sql", "proxy_upstream_backoffs"},
		{"0104_drop_vendor_kimi_flag.sql", "0105_drop_upstream_kind_check.sql", "upstreams proxy_upstream_backoffs upstream_models upstream_manual_models"},
	} {
		t.Run(tc.to, func(t *testing.T) {
			t.Parallel()
			db := databaseAt(t, tc.from)
			for table := range strings.FieldsSeq(tc.tables) {
				if _, err := db.Exec("ALTER TABLE " + table + " ADD COLUMN extra TEXT"); err != nil {
					t.Fatal(err)
				}
			}
			if err := applyThrough(db, tc.to); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSearchUsageReclaimsIndex(t *testing.T) {
	for _, tc := range []struct{ from, to string }{
		{"0016_custom_drop_embeddings_endpoint.sql", "0017_search_usage_action.sql"},
		{"0042_custom_apikey_rename.sql", "0043_jina_provider.sql"},
		{"0068_agent_setup_fable_model.sql", "0069_microsoft_web_iq.sql"},
	} {
		t.Run(tc.to, func(t *testing.T) {
			t.Parallel()
			db := databaseAt(t, tc.from)
			if _, err := db.Exec("DROP INDEX idx_search_usage_hour; CREATE INDEX idx_search_usage_hour ON upstreams(name)"); err != nil {
				t.Fatal(err)
			}
			if err := applyThrough(db, tc.to); err != nil {
				t.Fatal(err)
			}
			var owner string
			if err := db.QueryRow("SELECT tbl_name FROM sqlite_schema WHERE name='idx_search_usage_hour'").Scan(&owner); err != nil || owner != "search_usage" {
				t.Errorf("owner = %q, err = %v", owner, err)
			}
		})
	}
}

func TestResponsesFirstFailingCheck(t *testing.T) {
	db := databaseAt(t, "0065_responses_state.sql")
	for _, tc := range []struct{ sql, check string }{
		{"INSERT INTO spilled_files VALUES('','k','v','bad',1,NULL,NULL)", "state IN ('staged', 'owned', 'retired')"},
		{"INSERT INTO responses_snapshots VALUES('','k','[]',1)", "refreshed_at >= 0 AND refreshed_at % 86400000 = 0"},
		{"INSERT INTO responses_items VALUES('','k','{}','a','b',NULL,1)", "refreshed_at >= 0 AND refreshed_at % 86400000 = 0"},
	} {
		_, err := runStep(db, seedStep{SQL: tc.sql})
		if err == nil || err.Error() != "CHECK constraint failed: "+tc.check {
			t.Errorf("%s: %v", tc.sql, err)
		}
	}
}

func TestRateValues(t *testing.T) {
	for _, tc := range []struct{ rates, want string }{
		{`{"input":0x10000000000000000,"input":1}`, `{"input_tokens":"18446744073709.552","input_tokens":"18446744073709.552"}`},
		{`"{\"input\":0x10000000000000000,\"input\":1}"`, `{"input_tokens":"18446744073709.552","input_tokens":"18446744073709.552"}`},
		{`{"input":1,"input":0xFFFFFFFFFFFFFFFF}`, `{"input_tokens":"0.000001","input_tokens":"0.000001"}`},
		{`"{\"input\":1,\"input\":0xFFFFFFFFFFFFFFFF}"`, `{"input_tokens":"0.000001","input_tokens":"0.000001"}`},
		{`{"input":1,"input":0x10000000000000000}`, `{"input_tokens":"0.000001","input_tokens":"0.000001"}`},
		{`"{\"input\":1,\"input\":0x10000000000000000}"`, `{"input_tokens":"0.000001","input_tokens":"0.000001"}`},
		{`{"\u0069nput":0x8000000000000000}`, `{"input_tokens":"9223372036854.7758"}`},
		{`"{\"\\u0069nput\":0x8000000000000000}"`, `{"input_tokens":"9223372036854.7758"}`},
		{`{"\u0069nput":0xFFFFFFFFFFFFFFFF}`, `{"input_tokens":"18446744073709.552"}`},
		{`"{\"\\u0069nput\":0xFFFFFFFFFFFFFFFF}"`, `{"input_tokens":"18446744073709.552"}`},
		{`{"$":0x10000000000000000}`, `{}`},
		{`"{\"$\":0x10000000000000000}"`, `{}`},
		{`"{\"input\":0x10000000000000000}"`, `{"input_tokens":"18446744073709.552"}`},
		{`{"input":0x10000000000000000}`, `{"input_tokens":"18446744073709.552"}`},
		{`"{\"input\":0xFFFFFFFFFFFFFFFF}"`, `{"input_tokens":"18446744073709.552"}`},
		{`{"input":0xFFFFFFFFFFFFFFFF}`, `{"input_tokens":"18446744073709.552"}`},
		{`"{\"input\":0x8000000000000000}"`, `{"input_tokens":"9223372036854.7758"}`},
		{`{"input":0x8000000000000000}`, `{"input_tokens":"9223372036854.7758"}`},
		{`{"$.x":1}`, `{}`}, {`{"$[0]":1}`, `{}`},
		{`{"input":1.5,"$.x":1.0}`, `{"input_tokens":"0.0000015"}`},
		{`{"input":-1e-324}`, `{"input_tokens":"-0.` + strings.Repeat("0", 329) + `1"}`},
		{`{"input":-1e-330}`, `{"input_tokens":"-0.` + strings.Repeat("0", 335) + `1"}`},
		{`{"input":-1e-350}`, `{"input_tokens":"-0.` + strings.Repeat("0", 355) + `1"}`},
	} {
		t.Run(tc.rates, func(t *testing.T) {
			t.Parallel()
			db := databaseAt(t, "0061_agent_setup_claude_settings.sql")
			config := `{"models":[{"pricing":{"entries":[{"rates":` + tc.rates + `}]}}]}`
			if _, err := runStep(db, upstream("custom", row{"config_json": config})); err != nil {
				t.Fatal(err)
			}
			if err := applyThrough(db, "0062_usage_billing_metrics.sql"); err != nil {
				t.Fatal(err)
			}
			got := queryRows(t, db, "SELECT config_json -> '$.models[0].pricing.entries[0].rates' AS rates FROM upstreams")[0]["rates"]
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBillingMetricInputs(t *testing.T) {
	const insert = `INSERT INTO usage(key_id,model,model_key,hour,dimension,tokens,unit_price) VALUES('k','m','x','h','input',1,2);`
	const invalidRate = `INSERT INTO upstreams(id,provider,name,created_at,updated_at,config_json)
		VALUES('u','custom','n','','','{"models":[{"pricing":{"entries":[{"rates":{"input":-1}}]}}]}');`
	for _, tc := range []struct{ name, setup, wantError string }{
		{"integer price", "ALTER TABLE usage DROP COLUMN unit_price; ALTER TABLE usage ADD COLUMN unit_price INTEGER;" + insert, ""},
		{"unknown metric", insert + "PRAGMA ignore_check_constraints=ON; UPDATE usage SET dimension='foo'; PRAGMA ignore_check_constraints=OFF;", "NOT NULL constraint failed: usage_new.metric"},
		{"existing table", invalidRate + "CREATE TABLE usage_new(x);", "table usage_new already exists"},
		{"dependent view", invalidRate + "CREATE VIEW v AS SELECT * FROM usage;", "error in view v: no such table: main.usage"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := databaseAt(t, "0061_agent_setup_claude_settings.sql")
			if _, err := db.Exec(tc.setup); err != nil {
				t.Fatal(err)
			}
			err := applyThrough(db, "0062_usage_billing_metrics.sql")
			if tc.wantError != "" {
				if err == nil || err.Error() != tc.wantError {
					t.Fatalf("got %v, want %s", err, tc.wantError)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := queryRows(t, db, "SELECT unit_price FROM usage")[0]["unit_price"]; got != "0.000002" {
				t.Errorf("got %v", got)
			}
		})
	}
}

func TestLargeJSON5Integers(t *testing.T) {
	const document = `{"other":0x10000000000000000,"models":[{"cost":{"input":0x10000000000000000}}],"deployments":[{}],"label":"0x10000000000000000"}`
	const number = "1.8446744073709552e+19"
	for _, tc := range []struct{ from, to, provider string }{
		{"0013_flag_overrides.sql", "0014_azure_deployment_limits_flatten.sql", "azure"},
		{"0020_migrate_azure_pricing_keys.sql", "0021_unified_model_list.sql", "azure"},
		{"0023_responses_items.sql", "0024_structured_model_endpoints.sql", "custom"},
		{"0024_structured_model_endpoints.sql", "0025_drop_messages_count_tokens.sql", "custom"},
		{"0053_usage_pricing_selector.sql", "0054_model_pricing.sql", "custom"},
		{"0061_agent_setup_claude_settings.sql", "0062_usage_billing_metrics.sql", "custom"},
		{"0082_expiration_sweep_integrity.sql", "0083_canonical_protocol_names.sql", "custom"},
		{"0099_kimi_code_provider.sql", "0100_custom_protocol_auth.sql", "custom"},
	} {
		t.Run(tc.to, func(t *testing.T) {
			t.Parallel()
			db := databaseAt(t, tc.from)
			columns := row{"config_json": document}
			if tc.from >= "0074" {
				columns["hue"] = int64(0)
			}
			if _, err := runStep(db, upstream(tc.provider, columns)); err != nil {
				t.Fatal(err)
			}
			if err := applyThrough(db, tc.to); err != nil {
				t.Fatal(err)
			}
			got := queryRows(t, db, "SELECT config_json FROM upstreams")[0]["config_json"].(string)
			if !strings.Contains(got, `"other":`+number) || !strings.Contains(got, `"label":"0x10000000000000000"`) {
				t.Errorf("config = %s", got)
			}
			if strings.HasPrefix(tc.to, "0054") {
				for _, dimension := range []string{"input", "input_cache_read", "input_cache_write", "input_cache_write_1h", "input_image"} {
					if !strings.Contains(got, `"`+dimension+`":`+number) {
						t.Errorf("price for %s in %s", dimension, got)
					}
				}
			}
		})
	}
}
