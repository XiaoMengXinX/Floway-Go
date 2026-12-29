package migrations_test

import (
	"reflect"
	"testing"
)

const stamp = "2026-01-01T00:00:00.000Z"

// upstream is a stored upstream with the given kind and the columns under test.
func upstream(provider string, columns row) seedStep {
	values := row{"id": "u", "provider": provider, "name": "n", "created_at": stamp, "updated_at": stamp, "config_json": "{}"}
	for column, cell := range columns {
		values[column] = cell
	}
	return seedStep{Insert: "upstreams", Rows: []row{values}}
}

func with(values row, column string, cell any) row {
	result := row{column: cell}
	for name, value := range values {
		if name != column {
			result[name] = value
		}
	}
	return result
}

// TestUnusualVectors compares with results measured on the reference.
func TestUnusualVectors(t *testing.T) {
	type vector struct {
		Name  string     `json:"name"`
		From  string     `json:"from"`
		To    string     `json:"to"`
		Seed  []seedStep `json:"seed"`
		Query string     `json:"query"`
		Rows  []row      `json:"rows"`
		Error *string    `json:"error"`
	}
	var cases, types []vector
	readVectors(t, "unusual.json", &cases)
	readVectors(t, "unusual_types.json", &types)
	for _, test := range append(cases, types...) {
		t.Run(test.Name, func(t *testing.T) {
			t.Parallel()
			db := databaseAt(t, test.From)
			for _, step := range test.Seed {
				if _, err := runStep(db, step); err != nil {
					t.Fatal(err)
				}
			}
			err := applyThrough(db, test.To)
			if test.Error != nil {
				if err == nil || err.Error() != *test.Error {
					t.Fatalf("got error %v, want %s", err, *test.Error)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			// The rows of each query come in a fixed order.
			got := queryRows(t, db, test.Query)
			if len(got) != len(test.Rows) {
				t.Fatalf("\ngot  %s\nwant %s", dump(got), dump(test.Rows))
			}
			for i, want := range test.Rows {
				if !newMatcher().row(want, got[i]) {
					t.Errorf("row %d\ngot  %s\nwant %s", i, dump(got[i]), dump(want))
				}
			}
		})
	}
}

// TestUnusualStoredData covers stored values that are valid for the database but
// that the gateway itself does not write, one migration at a time.
func TestUnusualStoredData(t *testing.T) {
	usage := row{
		"key_id": "k", "model": "m", "upstream": nil, "model_key": "mk", "hour": "h", "input_tokens": int64(1),
		"output_tokens": int64(2), "cache_read_tokens": int64(3), "cache_creation_tokens": int64(4),
	}
	summary := row{
		"hour": "h", "metric_scope": "request_total", "key_id": "k", "model": "m", "upstream": nil, "model_key": "mk",
		"source_api": "messages", "target_api": "messages", "stream": int64(0), "runtime_location": "X",
		"requests": int64(1), "errors": int64(1), "total_ms_sum": int64(5),
	}
	bucket := row{
		"hour": "h", "metric_scope": "request_total", "key_id": "k", "model": "m", "upstream": nil, "model_key": "mk",
		"source_api": "messages", "target_api": "messages", "stream": int64(0), "runtime_location": "X",
		"lower_ms": int64(0), "upper_ms": int64(10), "count": int64(1),
	}
	account := func(order string) []seedStep {
		return []seedStep{
			{Insert: "github_accounts", Rows: []row{{"user_id": int64(10), "token": "t", "login": "l"}}},
			{Insert: "config", Rows: []row{{"key": "github_account_order", "value": order}}},
		}
	}
	model := func(columns row) seedStep {
		values := row{"upstream_id": "u", "model_id": "m", "upstream_model_id": "m", "kind": "chat", "source": "auto"}
		for column, cell := range columns {
			values[column] = cell
		}
		return seedStep{Insert: "upstream_models", Rows: []row{values}}
	}
	const (
		effortsWithNone    = `{"generation":{"reasoning":{"effort":{"supported":["none",null,"low"],"default":"none"}}}}`
		effortsWithoutNone = `{"generation":{"reasoning":{"effort":{"supported":["low"],"default":"low"},"can_disable":true}}}`
	)

	for _, test := range []struct {
		name  string
		from  string
		to    string
		seed  []seedStep
		query string
		want  []row
	}{
		{
			name: "0010 usage of a nameless upstream merges with usage of none",
			from: "0009_provider_accounting_identity.sql", to: "0010_unified_upstreams.sql",
			seed: []seedStep{{Insert: "usage", Rows: []row{
				with(usage, "requests", int64(1)), with(with(usage, "requests", int64(2)), "upstream", "openai:"),
			}}},
			query: "SELECT upstream, requests, input_tokens, cache_creation_tokens FROM usage",
			want:  []row{{"upstream": nil, "requests": int64(3), "input_tokens": int64(2), "cache_creation_tokens": int64(8)}},
		},
		{
			name: "0010 performance of a nameless upstream merges with performance of none",
			from: "0009_provider_accounting_identity.sql", to: "0010_unified_upstreams.sql",
			seed: []seedStep{
				{Insert: "performance_summary", Rows: []row{summary, with(summary, "upstream", "openai:")}},
				{Insert: "performance_latency_buckets", Rows: []row{bucket, with(bucket, "upstream", "openai:")}},
			},
			query: `SELECT upstream, requests, errors, total_ms_sum FROM performance_summary
				UNION ALL SELECT upstream, count, NULL, NULL FROM performance_latency_buckets`,
			want: []row{
				{"upstream": nil, "requests": int64(2), "errors": int64(2), "total_ms_sum": int64(10)},
				{"upstream": nil, "requests": int64(2), "errors": nil, "total_ms_sum": nil},
			},
		},
		{
			name: "0010 account order stored as an object",
			from: "0009_provider_accounting_identity.sql", to: "0010_unified_upstreams.sql",
			seed:  account(`{"z": 10}`),
			query: "SELECT sort_order FROM upstreams",
			want:  []row{{"sort_order": int64(0)}},
		},
		{
			name: "0016 endpoints lose nulls",
			from: "0015_api_key_upstreams.sql", to: "0016_custom_drop_embeddings_endpoint.sql",
			seed:  []seedStep{upstream("custom", row{"config_json": `{"supportedEndpoints":["/embeddings",null,"/chat/completions"]}`})},
			query: "SELECT config_json FROM upstreams",
			want:  []row{{"config_json": `{"supportedEndpoints":["/chat/completions"]}`}},
		},
		{
			name: "0016 endpoints pass through SQL values",
			from: "0015_api_key_upstreams.sql", to: "0016_custom_drop_embeddings_endpoint.sql",
			seed:  []seedStep{upstream("custom", row{"config_json": `{"supportedEndpoints":["/embeddings",true,{"a":null},[false]]}`})},
			query: "SELECT config_json FROM upstreams",
			want:  []row{{"config_json": `{"supportedEndpoints":[1,{"a":null},[false]]}`}},
		},
		{
			name: "0021 an existing upstreamModelId keeps its position",
			from: "0020_migrate_azure_pricing_keys.sql", to: "0021_unified_model_list.sql",
			seed: []seedStep{upstream("azure", row{
				"config_json": `{"deployments":[{"deployment":"d1","upstreamModelId":"old","x":1},{"upstreamModelId":"old","x":2}]}`,
			})},
			query: "SELECT config_json FROM upstreams",
			want: []row{{
				"config_json": `{"models":[{"upstreamModelId":"d1","x":1},{"upstreamModelId":null,"x":2}]}`,
			}},
		},
		{
			name: "0033 fallbacks pass through SQL values",
			from: "0032_image_cache_refresh_tracking.sql", to: "0033_proxy_fallback_entries.sql",
			seed:  []seedStep{upstream("custom", row{"proxy_fallback_list_json": `["p1",{"id":"p2"},true,null]`})},
			query: "SELECT proxy_fallback_list_json FROM upstreams",
			want:  []row{{"proxy_fallback_list_json": `[{"id":"p1"},{"id":{"id":"p2"}},{"id":1},{"id":null}]`}},
		},
		{
			name: "0090 repeated quota names keep their own values",
			from: "0089_upstream_usage_refresh.sql", to: "0090_copilot_quota_unlimited.sql",
			seed: []seedStep{upstream("copilot", row{
				"hue": int64(0), "state_json": `{"quotaSnapshot":{"data":{"quotas":{"a":{"entitlement":5},"a":{"entitlement":-1}}}}}`,
			})},
			query: "SELECT state_json FROM upstreams",
			want: []row{{
				"state_json": `{"quotaSnapshot":{"data":{"quotas":{"a":{"entitlement":5},"a":{"entitlement":-1,"unlimited":true}}}}}`,
			}},
		},
		{
			name: "0102 models configured as an object make no model manual",
			from: "0101_proxy_backoff_references.sql", to: "0102_upstream_models_table.sql",
			seed: []seedStep{upstream("custom", row{
				"hue": int64(0), "config_json": `{"models":{"not_array":{"upstreamModelId":"m_obj"}}}`,
				"models_cache_json": `{"fetchedAt":1,"models":[{"id":"m","upstreamModelId":"m_obj","kind":"chat"}]}`,
			})},
			query: `SELECT source, (SELECT count(*) FROM upstream_manual_models) AS manual_models,
				(SELECT config_json FROM upstreams) AS config_json FROM upstream_models`,
			want: []row{{"source": "auto", "manual_models": int64(0), "config_json": "{}"}},
		},
		{
			name: "0104 enabled flags lose nulls and pass through SQL values",
			from: "0103_rename_upstream_kind_and_search_backend.sql", to: "0104_drop_vendor_kimi_flag.sql",
			seed: []seedStep{
				{SQL: "INSERT INTO upstreams (id, kind, name, created_at, updated_at, config_json, hue) VALUES ('u', 'custom', 'n', '', '', '{}', 0)"},
				model(row{"model_json": `{"enabledFlags":["vendor-kimi",null,true,"other"]}`}),
			},
			query: "SELECT model_json FROM upstream_models",
			want:  []row{{"model_json": `{"enabledFlags":[1,"other"]}`}},
		},
		{
			name: "0122 supported efforts lose nulls in all three documents",
			from: "0121_drop_disable_reasoning_on_forced_tool_choice.sql",
			to:   "0122_replace_reasoning_mandatory_with_can_disable.sql",
			seed: []seedStep{
				{SQL: "INSERT INTO upstreams (id, kind, name, created_at, updated_at, config_json, hue) VALUES ('u', 'custom', 'n', '', '', '{}', 0)"},
				model(row{"model_json": effortsWithNone, "kind": "generation"}),
				{Insert: "upstream_manual_models", Rows: []row{{
					"upstream_id": "u", "position": int64(0), "upstream_model_id": "m", "public_model_id": "m",
					"kind": "generation", "config_json": effortsWithNone,
				}}},
				{Insert: "model_aliases", Rows: []row{{
					"id": "a", "name": "a", "kind": "generation", "selection": "random", "targets": "[]",
					"announced_metadata_json": effortsWithNone, "created_at": stamp, "updated_at": stamp,
				}}},
			},
			query: `SELECT model_json AS document FROM upstream_models
				UNION ALL SELECT config_json FROM upstream_manual_models
				UNION ALL SELECT announced_metadata_json FROM model_aliases`,
			want: []row{{"document": effortsWithoutNone}, {"document": effortsWithoutNone}, {"document": effortsWithoutNone}},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			db := databaseAt(t, test.from)
			for _, step := range test.seed {
				if _, err := runStep(db, step); err != nil {
					t.Fatal(err)
				}
			}
			if err := applyThrough(db, test.to); err != nil {
				t.Fatal(err)
			}
			if got := queryRows(t, db, test.query); !reflect.DeepEqual(got, test.want) {
				t.Errorf("\ngot  %s\nwant %s", dump(got), dump(test.want))
			}
		})
	}
}

func TestMalformedRates(t *testing.T) {
	for _, rates := range []string{
		`{"input":null}`, `{"input":"1"}`, `{"input":true}`, `{"unknown":"x"}`,
		`-1`, `2e308`, `"null"`, `"true"`, `"false"`, `"-1"`,
		`{"$x":null}`, `{"$x":-1}`, `{"input":-1,"$x":1}`,
	} {
		t.Run(rates, func(t *testing.T) {
			t.Parallel()
			db := databaseAt(t, "0061_agent_setup_claude_settings.sql")
			seed := upstream("custom", row{"config_json": `{"models":[{"pricing":{"entries":[{"rates":` + rates + `}]}}]}`})
			if _, err := runStep(db, seed); err != nil {
				t.Fatal(err)
			}
			err := applyThrough(db, "0062_usage_billing_metrics.sql")
			if diff := diffError(&vectorError{Code: 1, Message: "malformed JSON"}, err); diff != "" {
				t.Error(diff)
			}
		})
	}
}

func TestDumpBlobOwnership(t *testing.T) {
	db := databaseAt(t, "0122_replace_reasoning_mandatory_with_can_disable.sql")
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	assertRows := func(query string, want ...row) {
		t.Helper()
		if got := queryRows(t, db, query); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %s, want %s", query, dump(got), dump(want))
		}
	}
	const add = `INSERT INTO dump_records
		(key_id, id, created_at, meta_json, request_headers_json, response_upstream_body_descriptor)
		VALUES ('k', ?, 0, '{}', '[]', ?)`
	exec(add, "plain", nil)
	exec(add, "old", `{"type":"capture","key":"dumps/v1/k/1970010100/old.resp.up.gz"}`)
	exec(add, "keep", `{"type":"bytes","key":"dumps/v1/k/1970010100/keep.resp.up.gz"}`)
	const target = "0123_dump_record_blobs.sql"
	if err := applyThrough(db, target); err != nil {
		t.Fatal(err)
	}
	assertRows("SELECT id FROM dump_records ORDER BY id", row{"id": "keep"}, row{"id": "plain"})
	assertRows("SELECT state FROM spilled_files ORDER BY file_key", row{"state": "owned"}, row{"state": "retired"})

	exec(add, "new", `{"type":"capture","key":"dumps/v1/k/1970010100/new.resp.up.gz"}`)
	exec(`INSERT INTO spilled_files (file_key, owner_kind, owner_key, state, collect_after)
		VALUES ('blob', 'dump-blob', json_array('k', 'new', 1), 'staged', 123)`)
	const link = "INSERT INTO dump_record_blobs VALUES ('k', 'new', ?, 'blob')"
	if _, err := db.Exec(link, 0); err == nil {
		t.Fatal("adopted a blob staged for a different index")
	}
	exec(link, 1)
	if err := applyThrough(db, target); err != nil {
		t.Fatal(err)
	}
	const state = "SELECT state, collect_after FROM spilled_files WHERE file_key = 'blob'"
	assertRows(state, row{"state": "owned", "collect_after": nil})
	exec("DELETE FROM dump_records WHERE id = 'new'")
	assertRows(state, row{"state": "retired", "collect_after": int64(0)})
	assertRows("SELECT count(*) AS n FROM dump_record_blobs", row{"n": int64(0)})
}

func TestActiveUserEmail(t *testing.T) {
	db := databaseAt(t, "0123_dump_record_blobs.sql")
	const insert = "INSERT INTO users (id, username, created_at) VALUES (31, 'alice', ?), (32, 'bob', ?)"
	if _, err := db.Exec(insert, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	if err := applyThrough(db, "0124_user_email.sql"); err != nil {
		t.Fatal(err)
	}
	if got := queryRows(t, db, "SELECT email FROM users WHERE email IS NOT NULL"); len(got) != 0 {
		t.Fatalf("unexpected email after migration: %v", got)
	}
	if _, err := db.Exec("UPDATE users SET email = 'Alice@example.org' WHERE id = 31"); err != nil {
		t.Fatal(err)
	}
	const claim = "UPDATE users SET email = 'alice@example.org' WHERE id = 32"
	if _, err := db.Exec(claim); err == nil {
		t.Fatal("duplicate email accepted")
	}
	if _, err := db.Exec("UPDATE users SET deleted_at = ? WHERE id = 31", stamp); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(claim); err != nil {
		t.Fatal(err)
	}
}

func TestSiteSettingsUpgrade(t *testing.T) {
	db := databaseAt(t, "0124_user_email.sql")
	if _, err := db.Exec("UPDATE site_settings SET site_name = 'Acme', updated_at = ?", stamp); err != nil {
		t.Fatal(err)
	}
	if err := applyThrough(db, "0125_site_settings_offload_large_request_fields.sql"); err != nil {
		t.Fatal(err)
	}
	want := []row{{"id": int64(1), "site_name": "Acme", "updated_at": stamp, "offload_large_request_fields": nil}}
	if got := queryRows(t, db, "SELECT * FROM site_settings"); !reflect.DeepEqual(got, want) {
		t.Fatalf("site settings after upgrade: %v", got)
	}
}
