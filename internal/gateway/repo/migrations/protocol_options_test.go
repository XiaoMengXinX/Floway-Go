package migrations_test

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestProtocolOptionMigrations(t *testing.T) {
	db := databaseAt(t, "0131_unify_chatgpt_quota_metric_labels.sql")
	type item struct {
		old    string
		sparse map[string]any
	}
	const max = "openaiChatCompletionsMaxTokensParam"
	const thinking = "openaiChatCompletionsDisableThinkingStyle"
	const schema = "openaiChatCompletionsJsonSchemaFallback"
	const whitelist = "openaiChatCompletionsStrictFieldWhitelist"
	const resp = "openaiResponsesDisableThinkingStyle"
	items := []item{
		{"deepseek", map[string]any{max: "max_tokens", thinking: "deepseek-thinking-disabled", schema: "downgrade-json-object", whitelist: "none", resp: "effort-none"}},
		{"qwen", map[string]any{max: "max_tokens", thinking: "qwen-enable-thinking-false", schema: "native", whitelist: "none", resp: "enable-thinking-false"}},
		{"mistral", map[string]any{max: "max_tokens", thinking: "effort-none", schema: "native", whitelist: "mistral", resp: "effort-none"}},
		{"standard", map[string]any{max: "max_completion_tokens", thinking: "effort-none", schema: "native", whitelist: "none", resp: "effort-none"}},
		{"unknown", map[string]any{}},
	}
	marshal := func(v any) string {
		b, e := json.Marshal(v)
		if e != nil {
			t.Fatal(e)
		}
		return string(b)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range items {
		input := map[string]any{"vendorDialect": c.old, "stripPromptCacheKey": true}
		exec("INSERT INTO upstreams (id,kind,name,created_at,updated_at,config_json,hue,option_overrides) VALUES (?,'custom',?,'','','{}',0,?)", c.old, c.old, marshal(input))
		exec("INSERT INTO upstream_manual_models VALUES (?,0,'m','m','generation',?)", c.old, marshal(map[string]any{"optionOverrides": input, "keep": true}))
		cache := map[string]any{"vendorDialect": c.old, "openaiChatCompletionsTargetProtocol": "anthropicMessages", "stripPromptCacheKey": true}
		exec("INSERT INTO upstream_models VALUES (?,'m','m','generation','manual',0,?)", c.old, marshal(map[string]any{"options": cache, "optionOverrides": input, "keep": true}))
	}
	exec("INSERT INTO upstream_manual_models VALUES ('unknown',1,'empty','empty','generation','{\"optionOverrides\":{\"vendorDialect\":\"unknown\"}}')")
	exec("INSERT INTO upstreams(id,kind,name,created_at,updated_at,config_json,hue,option_overrides) VALUES ('layered','custom','layered','','','{}',0,?)", marshal(map[string]any{"vendorDialect": "mistral"}))
	exec("INSERT INTO upstream_manual_models VALUES ('layered',0,'m','m','generation',?)", marshal(map[string]any{"optionOverrides": map[string]any{"vendorDialect": "deepseek"}}))
	exec("INSERT INTO upstream_manual_models VALUES ('layered',1,'mixed','mixed','generation',?)", marshal(map[string]any{"optionOverrides": map[string]any{"vendorDialect": "qwen", schema: "downgrade-json-object"}}))
	exec("INSERT INTO upstream_models VALUES ('unknown','bad','bad','generation','auto',0,'not-json')")
	exec("INSERT INTO upstream_models VALUES ('unknown','missing','missing','generation','auto',0,'{\"keep\":true}')")
	if err := applyThrough(db, "0133_add_protocol_target_options.sql"); err != nil {
		t.Fatal(err)
	}
	check := func(q string, want any, args ...any) {
		t.Helper()
		var raw string
		if err := db.QueryRow(q, args...).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var actual, expected any
		if err := json.Unmarshal([]byte(raw), &actual); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(marshal(want)), &expected); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(actual, expected) {
			t.Fatalf("%s got %s want %s", q, raw, marshal(want))
		}
	}
	for _, c := range items {
		sparse := map[string]any{"stripPromptCacheKey": true}
		for k, v := range c.sparse {
			sparse[k] = v
		}
		check("SELECT option_overrides FROM upstreams WHERE id=?", sparse, c.old)
		check("SELECT config_json FROM upstream_manual_models WHERE upstream_id=? AND position=0", map[string]any{"optionOverrides": sparse, "keep": true}, c.old)
		resolved := map[string]any{max: "max_completion_tokens", thinking: "effort-none", schema: "native", whitelist: "none", resp: "effort-none", "openaiChatCompletionsContinuousUsageStats": false, "openaiChatCompletionsTargetProtocol": "anthropicMessages", "openaiResponsesTargetProtocol": "auto", "anthropicMessagesTargetProtocol": "auto", "geminiGenerateContentTargetProtocol": "auto", "stripPromptCacheKey": true}
		for k, v := range c.sparse {
			resolved[k] = v
		}
		check("SELECT model_json FROM upstream_models WHERE upstream_id=? AND model_id='m'", map[string]any{"options": resolved, "optionOverrides": sparse, "keep": true}, c.old)
	}
	// Explicit old model dialect must replace all inherited dialect dimensions.
	check("SELECT option_overrides FROM upstreams WHERE id='layered'", items[2].sparse)
	check("SELECT config_json FROM upstream_manual_models WHERE upstream_id='layered' AND position=0", map[string]any{"optionOverrides": items[0].sparse})
	mixed := map[string]any{}
	for k, v := range items[1].sparse {
		mixed[k] = v
	}
	mixed[schema] = "downgrade-json-object"
	check("SELECT config_json FROM upstream_manual_models WHERE upstream_id='layered' AND position=1", map[string]any{"optionOverrides": mixed})
	check("SELECT config_json FROM upstream_manual_models WHERE upstream_id='unknown' AND position=1", map[string]any{})
	check("SELECT model_json FROM upstream_models WHERE upstream_id='unknown' AND model_id='missing'", map[string]any{"keep": true})
	var bad string
	if err := db.QueryRow("SELECT model_json FROM upstream_models WHERE upstream_id='unknown' AND model_id='bad'").Scan(&bad); err != nil || bad != "not-json" {
		t.Fatalf("malformed row changed: %q %v", bad, err)
	}
}
