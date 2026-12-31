package migrations_test

import (
	"reflect"
	"testing"
)

func TestCommonShapingAndTranslationDefaults(t *testing.T) {
	db := databaseAt(t, "0133_add_protocol_target_options.sql")
	_, err := db.Exec(`INSERT INTO upstreams(id,kind,name,created_at,updated_at,config_json,hue) VALUES('u','custom','u','','','{}',0);
		INSERT INTO upstream_models(upstream_id, model_id, upstream_model_id, kind, source, model_json)
		VALUES('u','a','a','chat','manual','{"options":{"geminiGenerateContentMissingThoughtSignature":"omit","minMaxTokens":128,"forceBreakPrefixCache":true,"openaiChatCompletionsToolResultMedia":"inline"}}'),
		 ('u','b','b','chat','auto','{"options":{}}'),
		 ('u','c','c','chat','auto','{"options":null}'),
		 ('u','d','d','chat','auto','broken')`)
	if err != nil {
		t.Fatal(err)
	}
	if err := applyThrough(db, "0135_add_protocol_translation_options.sql"); err != nil {
		t.Fatal(err)
	}
	got := queryRows(t, db, `SELECT model_id,model_json FROM upstream_models ORDER BY model_id`)
	want := []row{
		{"model_id": "a", "model_json": `{"options":{"geminiGenerateContentMissingThoughtSignature":"omit","minMaxTokens":128,"forceBreakPrefixCache":true,"openaiChatCompletionsToolResultMedia":"inline","usageReasoningTokensAccounting":"auto","mergeConsecutiveSameRole":false,"budgetToEffortThresholds":{"lowMax":2048,"mediumMax":8192,"highMax":32768},"anthropicMessagesFallbackMaxTokens":{"preset":"auto"}}}`},
		{"model_id": "b", "model_json": `{"options":{"usageReasoningTokensAccounting":"auto","forceBreakPrefixCache":false,"mergeConsecutiveSameRole":false,"minMaxTokens":0,"budgetToEffortThresholds":{"lowMax":2048,"mediumMax":8192,"highMax":32768},"openaiChatCompletionsToolResultMedia":"hoist-to-user","anthropicMessagesFallbackMaxTokens":{"preset":"auto"},"geminiGenerateContentMissingThoughtSignature":"skip-sentinel"}}`},
		{"model_id": "c", "model_json": `{"options":null}`}, {"model_id": "d", "model_json": "broken"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}
