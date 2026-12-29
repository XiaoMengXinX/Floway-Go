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

func TestHostNamespaceContracts(t *testing.T) {
	compat, err := jsonx.Parse(`{
		"hostContractEpoch":1,
		"server":{
			"@floway-dev/gateway-repo":{"*":"df69960505","SqlRepo":"c036b10751"},
			"@floway-dev/platform":{"*":"b82ae7ca95","sha256Hex":"21c42f0ff2"}
		},
		"web":{
			"@floway-dev/web-lib":{"*":"cfedcf2825","holdLayoutReaders":"1bc2c23f06","whenLayoutRests":"0ad55283aa"},
			"@floway-dev/web-ui":{"*":"068432e9ea","InfoTooltipButton":"fe916edb1a","TagCombobox":"f553b13fe5","SETTINGS_COLUMN_MAX_WIDTH_CLASS":"9fa2842f1c"},
			"@floway-dev/web-winui":{"*":"9256bf5813","SPLIT_VIEW_INLINE_EASING":"51cd602428","SPLIT_VIEW_INLINE_MS":"1d5e44835d"}
		}
	}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, side := range []string{"server", "web"} {
		if got := EvaluateHostCompatSide(side, compat.(*jsonx.Object), HostCompatTable); got.Len() != 0 {
			t.Errorf("%s: unexpected diagnostics: %v", side, got)
		}
	}
}
