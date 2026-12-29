package shared

import "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"

func isSamePluginDiagnostic(a, b *jsonx.Object) bool {
	for _, key := range []string{"side", "severity", "code", "message", "packageName", "symbolName", "detail"} {
		if a.Field(key) != b.Field(key) {
			return false
		}
	}
	return true
}

func ArePluginDiagnosticsEqual(a, b *jsonx.Array) bool {
	if a.Len() != b.Len() {
		return false
	}
	for i, v := range a.All() {
		if !isSamePluginDiagnostic(v.(*jsonx.Object), b.At(i).(*jsonx.Object)) {
			return false
		}
	}
	return true
}

func MergePluginDiagnostics(primary, secondary *jsonx.Array) *jsonx.Array {
	if secondary.Len() == 0 {
		return primary
	}
	if primary.Len() == 0 {
		return secondary
	}
	out := primary.ShallowCopy()
next:
	for _, item := range secondary.All() {
		for _, other := range out.All() {
			if isSamePluginDiagnostic(item.(*jsonx.Object), other.(*jsonx.Object)) {
				continue next
			}
		}
		out.Append(item)
	}
	return out
}

func ComputePluginOverallStatus(enabled bool, server, web string, partial bool) string {
	if !enabled {
		return "disabled"
	}
	serverOK := server == "active" || server == "standby"
	webOK := web == "compatible" || web == "warning"
	if !serverOK && !webOK {
		return "incompatible"
	}
	if partial || (!serverOK && server != "not-provided") || (!webOK && web != "not-provided") {
		return "partial"
	}
	return "active"
}
