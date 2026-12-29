package anthropicmessages

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/anthropicmessages"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols/geminigeneratecontent"
	tt "github.com/XiaoMengXinX/Floway-Go/internal/translate/translatetest"
)

func TestGeminiCollectedMessages(t *testing.T) {
	const request = `{"stream":true,"max_tokens":100,"messages":[{"role":"user","content":"question"}],
		"tools":[{"name":"lookup","input_schema":{"type":"object"}},{"name":"ping","input_schema":{"type":"object"}}]}`
	const sidecar = `{"type":"redacted_thinking","data":"sc"}`
	const opaque = `{"executableCode":{"language":"PYTHON","code":"print(1)"}}`
	route := composition.Compose(Source, geminigeneratecontent.Target)
	for _, tc := range []struct {
		name, parts, finish, stop, content string
	}{
		{"empty text", `{"text":""}`, "STOP", "end_turn", sidecar},
		{"opaque only", opaque, "STOP", "end_turn", sidecar},
		{"opaque and text", opaque + `,{"text":"answer"}`, "STOP", "end_turn", `{"type":"text","citations":null,"text":"answer"},` + sidecar},
		{"refusal with text", `{"text":"declined"}`, "SAFETY", "refusal", `{"type":"text","citations":null,"text":"declined"},` + sidecar},
		{"refusal wording with normal stop", `{"text":"I cannot help with that request."}`, "STOP", "end_turn",
			`{"type":"text","citations":null,"text":"I cannot help with that request."},` + sidecar},
		{"text then two calls with distinct inputs", `{"text":"checking"},
			{"functionCall":{"name":"lookup","id":"call-D","args":{"query":"example.org"}}},
			{"functionCall":{"name":"ping","id":"call-E","args":{"host":"example.net","count":2}}}`, "STOP", "tool_use",
			`{"type":"text","citations":null,"text":"checking"},
			{"type":"tool_use","name":"lookup","id":"call-D","input":{"query":"example.org"}},
			{"type":"tool_use","name":"ping","id":"call-E","input":{"host":"example.net","count":2}},` + sidecar},
		{"text then two calls", `{"text":"checking"},
			{"functionCall":{"name":"lookup","id":"call-A","args":{"__proto__":{"q":"x"},"constructor":"data"}}},
			{"functionCall":{"name":"ping","id":"call-B","args":{}}}`, "STOP", "tool_use",
			`{"type":"text","citations":null,"text":"checking"},
			{"type":"tool_use","name":"lookup","id":"call-A","input":{"__proto__":{"q":"x"},"constructor":"data"}},
			{"type":"tool_use","name":"ping","id":"call-B","input":{}},` + sidecar},
		{"omitted args", `{"functionCall":{"name":"ping","id":"call-C"}}`, "STOP", "tool_use",
			`{"type":"tool_use","name":"ping","id":"call-C","input":{}},` + sidecar},
	} {
		t.Run(tc.name, func(t *testing.T) {
			trip, err := route(t.Context(), parsedObject(t, request), composition.Options{
				SidecarCodec: &tt.HandleCodec{Handle: func(int) string { return "sc" }},
			})
			if err != nil {
				t.Fatal(err)
			}
			event := parsedObject(t, `{"modelVersion":"gemini","candidates":[{"content":{"role":"model","parts":[`+tc.parts+`]},"finishReason":"`+tc.finish+`"}],
				"usageMetadata":{"promptTokenCount":10,"cachedContentTokenCount":3,"candidatesTokenCount":2,"totalTokenCount":12}}`)
			result, err := wire.CollectResult(trip.Events(func(yield func(common.ProtocolFrame[*jsonx.Object], error) bool) {
				yield(common.EventFrame(event), nil)
			}))
			if err != nil {
				t.Fatal(err)
			}
			want := parsedObject(t, `{"content":[`+tc.content+`],"stop_reason":"`+tc.stop+`"}`)
			for key, value := range want.All() {
				if !jsonx.Equal(result.Field(key), value) {
					got, _ := jsonx.Encode(result.Field(key))
					expected, _ := jsonx.Encode(value)
					t.Errorf("%s = %s, want %s", key, got, expected)
				}
			}
			if details, ok := result.Get("stop_details"); tc.finish == "STOP" && (!ok || details != nil) {
				t.Errorf("stop_details = %v (present %t), want explicit null", details, ok)
			}
			usage, _ := result.Object("usage")
			for key, count := range map[string]int64{"input_tokens": 7, "cache_read_input_tokens": 3, "output_tokens": 2} {
				if !jsonx.Equal(usage.Field(key), jsonx.Int(count)) {
					t.Errorf("usage.%s = %v, want %d", key, usage.Field(key), count)
				}
			}
		})
	}
}

func TestGeminiCollectedThoughtSignature(t *testing.T) {
	const request = `{"stream":true,"max_tokens":100,"messages":[{"role":"user","content":"question"}]}`
	const answer = `{"type":"text","citations":null,"text":"complete answer"}`
	route := composition.Compose(Source, geminigeneratecontent.Target)
	for _, tc := range []struct {
		name, part, visible string
	}{
		{"readable thought with signature", `{"thought":true,"text":"working","thoughtSignature":"b3BhcXVl"}`,
			`{"type":"thinking","thinking":"working","signature":"AA=="},` + answer},
		{"signature only", `{"thoughtSignature":"b3BhcXVl"}`, answer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			codec := tt.NewSignedCodec("000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f")
			trip, err := route(t.Context(), parsedObject(t, request), composition.Options{SidecarCodec: codec})
			if err != nil {
				t.Fatal(err)
			}
			turn := `{"role":"model","parts":[` + tc.part + `,{"text":"complete answer"}]}`
			event := parsedObject(t, `{"modelVersion":"gemini","candidates":[{"content":`+turn+`,"finishReason":"STOP"}],
				"usageMetadata":{"promptTokenCount":10,"cachedContentTokenCount":3,"candidatesTokenCount":2,"thoughtsTokenCount":4,"totalTokenCount":16}}`)
			result, err := wire.CollectResult(trip.Events(func(yield func(common.ProtocolFrame[*jsonx.Object], error) bool) {
				yield(common.EventFrame(event), nil)
			}))
			if err != nil {
				t.Fatal(err)
			}
			content, _ := result.Array("content")
			carrier, _ := content.At(content.Len() - 1).(*jsonx.Object)
			data, ok := carrier.String("data")
			if !ok || carrier.Field("type") != "redacted_thinking" {
				t.Fatalf("missing final carrier in %s", common.JSONText(content))
			}
			want := parsedObject(t, `{"content":[`+tc.visible+`]}`)
			blocks, _ := want.Array("content")
			blocks.Append(carrier)
			if !jsonx.Equal(content, blocks) {
				t.Errorf("content = %s, want %s", common.JSONText(content), common.JSONText(blocks))
			}
			payload, ok, err := codec.Decode(data)
			if err != nil || !ok {
				t.Fatalf("carrier decode: ok=%t err=%v", ok, err)
			}
			sidecar := payload.(*jsonx.Object)
			target := jsonx.NewArray(parsedObject(t, turn))
			if !jsonx.Equal(sidecar.Field("targetTurn"), target) {
				t.Errorf("targetTurn = %s, want %s", common.JSONText(sidecar.Field("targetTurn")), common.JSONText(target))
			}
			usage, _ := result.Object("usage")
			counts := parsedObject(t, `{"input_tokens":7,"cache_read_input_tokens":3,"output_tokens":6,"output_tokens_details":{"thinking_tokens":4}}`)
			for key, value := range counts.All() {
				if !jsonx.Equal(usage.Field(key), value) {
					t.Errorf("usage.%s = %s, want %s", key, common.JSONText(usage.Field(key)), common.JSONText(value))
				}
			}
		})
	}
}
