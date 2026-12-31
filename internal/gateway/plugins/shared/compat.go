package shared

import (
	_ "embed"
	"fmt"
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

//go:embed host-compat.json
var hostCompatJSON string
var HostCompatTable = func() *jsonx.Object {
	table, err := jsonx.Parse(hostCompatJSON)
	if err != nil {
		panic(err)
	}
	return table.(*jsonx.Object)
}()

const fnv1a32Prime = 0x01000193

func fnv1a32Hex(input string, hash uint32) string {
	for _, unit := range jsonx.UTF16Units(input) {
		hash = (hash ^ uint32(byte(unit))) * fnv1a32Prime
		if unit > 0xff {
			hash = (hash ^ uint32(unit>>8)) * fnv1a32Prime
		}
	}
	return fmt.Sprintf("%08x", hash)
}

func sortedKeys(o *jsonx.Object) []string {
	keys := o.Keys()
	slices.SortFunc(keys, jsonx.Compare)
	return keys
}

func ComputeServerCompatFingerprint(manifest, table *jsonx.Object) string {
	compat, _ := manifest.Object("hostCompat")
	var b strings.Builder
	fmt.Fprintf(&b, "epoch:%s", table.Field("hostContractEpoch"))
	server, _ := compat.Object("server")
	packages, _ := table.Object("packages")
	for _, name := range sortedKeys(server) {
		level := "standard"
		if IsInternalHostModule("server", name) {
			level = "internal:undeclared"
			if IsInternalHostModuleDeclared(manifest, "server", name) {
				level = "internal:declared"
			}
		}
		fmt.Fprintf(&b, "\nlevel:%d:%s\x00%s", jsonx.UTF16Len(name), name, level)
		wanted, _ := server.Object(name)
		host, exists := packages.Object(name)
		symbols := sortedKeys(wanted)
		if len(symbols) == 0 {
			symbols = []string{""}
		}
		for _, symbol := range symbols {
			hash, ok := host.String(symbol)
			switch {
			case !exists:
				hash = "<missing-package>"
			case wanted.Len() == 0:
				hash = "<present>"
			case !ok:
				hash = "<missing-symbol>"
			}
			fmt.Fprintf(&b, "\n%d:%s\x00%d:%s\x00%d:%s", jsonx.UTF16Len(name), name, jsonx.UTF16Len(symbol), symbol, jsonx.UTF16Len(hash), hash)
		}
	}
	input := b.String()
	return fnv1a32Hex(input, 0x811c9dc5) + fnv1a32Hex(input+"\x00v2", 0x050c5d1f)
}

func EvaluateHostCompatSide(side string, manifest, table *jsonx.Object) *jsonx.Array {
	compat, _ := manifest.Object("hostCompat")
	out := jsonx.NewArray()
	diagnostic := func(severity, code string) *jsonx.Object {
		d := jsonx.NewObject(jsonx.M("side", side), jsonx.M("severity", severity), jsonx.M("code", code))
		out.Append(d)
		return d
	}
	if target, epoch := compat.Field("hostContractEpoch"), table.Field("hostContractEpoch"); target != epoch {
		diagnostic("error", "CONTRACT_EPOCH_MISMATCH").Set("message", fmt.Sprintf("Plugin targets host contract epoch %s, but host requires epoch %s.", target, epoch))
	}
	required, _ := compat.Object(side)
	packages, _ := table.Object("packages")
	for name, v := range required.All() {
		host, ok := packages.Object(name)
		if !ok {
			d := diagnostic("error", "MISSING_HOST_PACKAGE")
			d.Set("packageName", name)
			d.Set("message", fmt.Sprintf("Host does not expose required %s package \"%s\".", side, name))
			continue
		}
		if IsInternalHostModule(side, name) && !IsInternalHostModuleDeclared(manifest, side, name) {
			d := diagnostic("error", "UNDECLARED_INTERNAL_HOST_MODULE")
			d.Set("packageName", name)
			d.Set("message", fmt.Sprintf(`Plugin imports internal %s host module "%s" without declaring it in internalHostModules.%s.`, side, name, side))
		}
		for symbol, expected := range v.(*jsonx.Object).All() {
			actual, exists := host.Get(symbol)
			if actual == expected {
				continue
			}
			var d *jsonx.Object
			if exists {
				d = diagnostic("warning", "HOST_SYMBOL_SIGNATURE_CHANGED")
			} else {
				d = diagnostic("error", "MISSING_HOST_SYMBOL")
			}
			d.Set("packageName", name)
			d.Set("symbolName", symbol)
			if exists {
				d.Set("message", fmt.Sprintf("Host symbol \"%s\" in \"%s\" changed signature since this plugin was built.", symbol, name))
				d.Set("detail", fmt.Sprintf("expected %s, host has %s", expected, actual))
			} else {
				d.Set("message", fmt.Sprintf("Host package \"%s\" does not export required symbol \"%s\".", name, symbol))
			}
		}
	}
	return out
}
