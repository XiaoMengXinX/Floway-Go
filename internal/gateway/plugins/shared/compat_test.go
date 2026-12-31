package shared

import (
	"crypto/sha256"
	"fmt"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestClientProfileContract(t *testing.T) {
	for _, tc := range []struct{ name, signature, fingerprint string }{
		{"CLAUDE_CLI_VERSION", "9c99ef078e", "cc4dec2c862d6f86"},
		{"*", "58757fa3b8", "bbea18bbe324343f"},
	} {
		symbols := jsonx.NewObject(jsonx.M(tc.name, tc.signature))
		server := jsonx.NewObject(jsonx.M("@floway-dev/upstream/client-profiles", symbols))
		host := jsonx.NewObject(jsonx.M("hostContractEpoch", jsonx.Int(HostContractEpoch)), jsonx.M("server", server))
		compat := jsonx.NewObject(jsonx.M("hostCompat", host))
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
		"internalHostModules":{"server":["@floway-dev/gateway-repo","@floway-dev/platform"]},
		"hostCompat":{
			"hostContractEpoch":2,
			"server":{
				"@floway-dev/gateway-repo":{"*":"ebd6019679","SqlRepo":"24f8f95ca2"},
				"@floway-dev/platform":{"*":"b82ae7ca95","sha256Hex":"21c42f0ff2"}
			},
			"web":{
				"@floway-dev/web-lib":{"*":"3361b95c0e","holdLayoutReaders":"1bc2c23f06","whenLayoutRests":"0ad55283aa"},
				"@floway-dev/web-ui":{"*":"c214bed8f5","InfoTooltipButton":"ca2e217934","TagCombobox":"f553b13fe5","SETTINGS_COLUMN_MAX_WIDTH_CLASS":"9fa2842f1c"},
				"@floway-dev/web-winui":{"*":"bfcb48291c","SPLIT_VIEW_INLINE_EASING":"51cd602428","SPLIT_VIEW_INLINE_MS":"1d5e44835d"}
			}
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

func TestHostContractTypes(t *testing.T) {
	packages, _ := HostCompatTable.Object("packages")
	for _, side := range []string{"server", "web"} {
		for pkg, symbols := range CollectDeclaredHostContractTypes(side) {
			hashes, _ := packages.Object(pkg)
			for _, symbol := range symbols {
				if !hashes.Has(symbol) {
					t.Errorf("%s %s missing %s", side, pkg, symbol)
				}
			}
		}
	}
	contributions := jsonx.NewObject(jsonx.M("upstreams", jsonx.NewArray()), jsonx.M("controlRoutes", jsonx.NewObject()), jsonx.M("panel", jsonx.NewObject()))
	for side, want := range map[string]int{"server": 9, "web": 6} {
		got := CollectRequiredHostContractTypes(side, contributions)
		if len(got) != 1 || len(got["@floway-dev/gateway-plugins-shared"]) != want {
			t.Errorf("%s: %v", side, got)
		}
	}
}

func TestHostModuleLevels(t *testing.T) {
	for _, tc := range []struct{ side, pkg, want string }{
		{"server", "@floway-dev/http", "internal"},
		{"web", "@floway-dev/http", ""},
		{"server", "@floway-dev/plugin-contracts", "standard"},
		{"web", "@floway-dev/plugin-contracts", "standard"},
		{"server", "@floway-dev/gateway-data-plane/pipeline-stages", "standard"},
		{"server", "@floway-dev/gateway-data-plane/models-catalog", ""},
		{"server", "@floway-dev/gateway-plugins-shared", ""},
		{"server", "@floway-dev/upstream-custom-shared", ""},
	} {
		if got := GetHostModuleLevel(tc.side, tc.pkg); got != tc.want {
			t.Errorf("%s %s: got %q, want %q", tc.side, tc.pkg, got, tc.want)
		}
	}
}

func TestHostCompatTable(t *testing.T) {
	encoded, err := jsonx.Encode(HostCompatTable)
	if err != nil {
		t.Fatal(err)
	}
	const want = "69263c7c70aad8dad5405920990633fdffea3cac905670983dc814ffff356556"
	if digest := fmt.Sprintf("%x", sha256.Sum256(encoded)); digest != want {
		t.Errorf("host compatibility table SHA-256 %s, want %s", digest, want)
	}
}
