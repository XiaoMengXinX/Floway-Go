package contracts_test

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func TestDumpClientDisconnected(t *testing.T) {
	raw, err := jsonx.Parse(`{"id":"r","startedAt":1,"completedAt":2,"method":"POST","path":"/","status":200,"model":null,"inputTokens":null,"outputTokens":null,"requestBytes":0,"responseBytes":0,"durationMs":1,"error":null}`)
	if err != nil {
		t.Fatal(err)
	}
	meta := raw.(*jsonx.Object)
	for _, schema := range []zodx.Schema{contracts.PersistedDumpMetadataSchema, contracts.DumpMetadataSchema} {
		for _, value := range []any{true, false, nil, jsonx.Undefined, "true"} {
			input := meta.ShallowCopy()
			input.Define("clientDisconnected", value)
			_, err := zodx.Parse(t.Context(), schema, input)
			if _, valid := value.(bool); valid != (err == nil) {
				t.Fatalf("value=%v err=%v", value, err)
			}
		}
		meta.Set("upstream", nil)
	}
}
