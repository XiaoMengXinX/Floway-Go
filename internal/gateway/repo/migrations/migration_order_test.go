package migrations_test

import (
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
)

func TestMigrationStatementOrder(t *testing.T) {
	const model = `INSERT INTO upstreams(id,kind,name,created_at,updated_at,config_json,hue)
		VALUES('u','custom','n','','','{}',0);
		INSERT INTO upstream_models VALUES('u','m','m','chat','manual',0,'{"enabledFlags":[]}');`
	const rates = `INSERT INTO upstreams(id,provider,name,created_at,updated_at,config_json)
		VALUES('u','custom','n','','','{"models":[{"pricing":{"entries":[{"rates":{"input":5}}]}}]}');`
	for _, tc := range []struct{ from, to, setup, query, want string }{
		{
			"0009_provider_accounting_identity.sql", "0010_unified_upstreams.sql",
			`INSERT INTO config VALUES('github_account_order','[]');
			CREATE TABLE audit(n);
			CREATE TRIGGER log AFTER DELETE ON config BEGIN INSERT INTO audit SELECT count(*) FROM github_accounts; END;
			INSERT INTO usage(key_id,model,model_key,hour) VALUES('k','m','x','h');
			CREATE TRIGGER record AFTER DELETE ON usage BEGIN
				INSERT INTO performance_summary(hour,metric_scope,key_id,model,upstream,model_key,source_api,target_api,stream)
				VALUES('h','request_total','k','m','openai:test','x','messages','messages',0);
			END;`,
			"SELECT n||':'||upstream FROM audit,performance_summary", "0:test",
		},
		{
			"0011_drop_models_cache_v2.sql", "0011_usage_cost_snapshot.sql",
			`ALTER TABLE usage ADD COLUMN name TEXT;
			INSERT INTO usage(key_id,model,model_key,hour,name) VALUES('k','m','gpt-4','h','extra');`,
			"SELECT cost_json FROM usage", `{"input":30,"output":60}`,
		},
		{
			"0011_usage_cost_snapshot.sql", "0013_flag_overrides.sql",
			`INSERT INTO upstreams(id,provider,name,created_at,updated_at,config_json,enabled_fixes)
			VALUES('u','custom','n','','','{}','1'),('v','custom','n','','','{}','[]');
			CREATE TABLE audit(id);
			CREATE TRIGGER log AFTER UPDATE ON upstreams BEGIN
				INSERT INTO audit VALUES(new.id);
				UPDATE upstreams SET enabled_fixes='1' WHERE id=new.id AND old.enabled_fixes='[]' AND new.enabled_fixes='{}';
			END;`,
			"SELECT group_concat(id ORDER BY rowid)||':'||(SELECT flag_overrides FROM upstreams WHERE id='v') FROM audit", "v,u,v:{}",
		},
		{
			"0025_drop_messages_count_tokens.sql", "0025_responses_item_metadata.sql",
			`INSERT INTO responses_items(id,upstream_id,item_type,created_at) VALUES('a','u','t',10);
			CREATE TABLE audit(id);
			CREATE TRIGGER log AFTER UPDATE ON responses_items BEGIN INSERT INTO audit VALUES(new.id); END;
			CREATE TRIGGER child AFTER UPDATE OF refreshed_at ON responses_items WHEN new.id='a' BEGIN
				INSERT INTO responses_items(id,item_type,created_at) VALUES('b','t',42);
			END;`,
			"SELECT count(*)||':'||(SELECT refreshed_at FROM responses_items WHERE id='b') FROM audit WHERE id='a'", "2:42",
		},
		{
			"0053_usage_pricing_selector.sql", "0054_model_pricing.sql",
			`INSERT INTO upstreams(id,provider,name,created_at,updated_at,config_json)
			VALUES('u','custom','n','','','{"models":[{"cost":{"input":2}}]}');
			CREATE TABLE audit(n);
			CREATE TRIGGER log AFTER UPDATE ON upstreams BEGIN INSERT INTO audit VALUES(last_insert_rowid()); END;
			INSERT INTO audit(rowid) VALUES(100);`,
			"SELECT n FROM audit WHERE n IS NOT NULL", "100",
		},
		{
			"0061_agent_setup_claude_settings.sql", "0062_usage_billing_metrics.sql",
			rates + `CREATE TABLE audit(n);
			CREATE TRIGGER log AFTER UPDATE ON upstreams BEGIN
				INSERT INTO audit SELECT count(*) FROM pragma_table_info('usage') WHERE name='metric';
			END;`,
			"SELECT n FROM audit", "1",
		},
		{
			"0094_user_preferences.sql", "0096_access_control.sql",
			`DELETE FROM users;
			INSERT INTO users(id,username,upstream_ids,created_at) VALUES
			(1,'z',NULL,''),(2,'a',NULL,''),(3,'y','["one","two"]',''),(4,'b','["one","two"]','');`,
			"SELECT group_concat(principal_id ORDER BY id) FROM access_records", "2,1,4,4,3,3",
		},
		{
			"0102_upstream_models_table.sql", "0103_rename_upstream_kind_and_search_backend.sql",
			`INSERT INTO upstreams(id,provider,name,created_at,updated_at,config_json,hue) VALUES('u','custom','n','','','{}',0);
			INSERT INTO upstream_models VALUES('u','m','m','chat','auto',0,'{"providerData":true}');
			CREATE TABLE audit(n);
			CREATE TRIGGER log AFTER UPDATE ON upstream_models BEGIN
				INSERT INTO audit SELECT count(*) FROM pragma_table_info('search_config') WHERE name='provider';
			END;`,
			"SELECT n FROM audit", "1",
		},
		{
			"0106_drop_usage_model_key.sql", "0107_rename_custom_tool_shim_flag.sql",
			model + `INSERT INTO upstream_manual_models VALUES
			('u',2,'m','m','chat','{"flagOverrides":{"custom-tool-shim":true}}'),
			('u',1,'m','m','chat','{"flagOverrides":{"custom-tool-shim":false}}');
			CREATE INDEX reverse_position ON upstream_manual_models(upstream_id,public_model_id,kind,position DESC);`,
			"SELECT model_json FROM upstream_models", `{"enabledFlags":["custom-tool-shim"]}`,
		},
		{
			"0108_api_key_enabled.sql", "0109_upstream_options.sql",
			model + `UPDATE upstream_models SET model_json='{"flagOverrides":{}}';
			INSERT INTO upstream_manual_models VALUES('u',1,'m','m','chat','{"flagOverrides":{}}');
			CREATE TRIGGER cascade_flags AFTER UPDATE ON upstream_manual_models BEGIN
				UPDATE upstreams SET flag_overrides='{"vendor-qwen":true}';
				UPDATE upstream_models SET model_json='{"flagOverrides":{"vendor-qwen":true}}';
			END;`,
			"SELECT model_json||':'||option_overrides FROM upstreams,upstream_models",
			`{"optionOverrides":{"vendorDialect":"qwen"}}:{"vendorDialect":"qwen"}`,
		},
	} {
		t.Run(tc.to, func(t *testing.T) {
			t.Parallel()
			db := databaseAt(t, tc.from)
			if _, err := db.Exec(tc.setup); err != nil {
				t.Fatal(err)
			}
			if err := applyThrough(db, tc.to); err != nil {
				t.Fatal(err)
			}
			var got string
			if err := db.QueryRow(tc.query).Scan(&got); err != nil || got != tc.want {
				t.Errorf("got %q, %v, want %q", got, err, tc.want)
			}
		})
	}
}

func TestMigrationConnectionState(t *testing.T) {
	for _, tc := range []struct {
		from, to, names string
		changes, lastID int
	}{
		{"0009_provider_accounting_identity.sql", "0010_unified_upstreams.sql", "telemetry_upstreams", 1, 1},
		{"0053_usage_pricing_selector.sql", "0054_model_pricing.sql", "cost_entries cost_rates model_pricing", 0, 100},
		{"0061_agent_setup_claude_settings.sql", "0062_usage_billing_metrics.sql", "usage_prices model_rates shifted_decimals per_token_prices", 0, 100},
		{"0082_expiration_sweep_integrity.sql", "0083_canonical_protocol_names.sql", "renamed_endpoints renamed_flags", 0, 100},
		{"0108_api_key_enabled.sql", "0109_upstream_options.sql", "option_flags override_sources converted_overrides", 0, 100},
	} {
		for _, kind := range []string{"TABLE", "VIEW"} {
			t.Run(tc.to+"/"+kind, func(t *testing.T) {
				t.Parallel()
				db := databaseAt(t, tc.from)
				for name := range strings.FieldsSeq(tc.names) {
					ddl := "CREATE TEMP TABLE " + name + "(x)"
					if kind == "VIEW" {
						ddl = "CREATE TEMP VIEW " + name + " AS SELECT 1 AS x"
					}
					if _, err := db.Exec(ddl); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := db.Exec("CREATE TABLE audit(x); INSERT INTO audit(rowid) VALUES(100); BEGIN"); err != nil {
					t.Fatal(err)
				}
				var before, changes, lastID int
				if err := db.QueryRow("SELECT total_changes()").Scan(&before); err != nil {
					t.Fatal(err)
				}
				script, err := migrations.Files.ReadFile(tc.to)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := db.Exec(string(script)); err != nil {
					t.Fatal(err)
				}
				if err := db.QueryRow("SELECT total_changes()-?,last_insert_rowid()", before).Scan(&changes, &lastID); err != nil {
					t.Fatal(err)
				}
				if changes != tc.changes || lastID != tc.lastID {
					t.Errorf("got %d/%d, want %d/%d", changes, lastID, tc.changes, tc.lastID)
				}
				if _, err := db.Exec("ROLLBACK"); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}
