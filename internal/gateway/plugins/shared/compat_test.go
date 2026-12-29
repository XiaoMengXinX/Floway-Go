package shared

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestClientProfileContract(t *testing.T) {
	for _, tc := range []struct{ name, signature, fingerprint string }{
		{"CLAUDE_CLI_VERSION", "9c99ef078e", "1ee905988a341b9e"},
		{"*", "0b526bf78a", "cbc43b44e352fcce"},
	} {
		symbols := jsonx.NewObject(jsonx.M(tc.name, tc.signature))
		server := jsonx.NewObject(jsonx.M("@floway-dev/upstream/client-profiles", symbols))
		compat := jsonx.NewObject(jsonx.M("hostContractEpoch", jsonx.Int(HostContractEpoch)), jsonx.M("server", server))
		if got := EvaluateHostCompatSide("server", compat, HostCompatTable); got.Len() != 0 {
			t.Errorf("%s: unexpected diagnostics: %v", tc.name, got)
		}
		if got := ComputeServerCompatFingerprint(compat, HostCompatTable); got != tc.fingerprint {
			t.Errorf("%s: fingerprint %s, want %s", tc.name, got, tc.fingerprint)
		}
	}
}
