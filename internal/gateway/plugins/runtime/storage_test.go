package runtime

import (
	"sync/atomic"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestPluginStorageSetupGates(t *testing.T) {
	var first, second atomic.Bool
	a, b := jsonx.NewObject(), jsonx.NewObject()
	attachStorage(a, "example", nil, nil, first.Load)
	attachStorage(b, "example", nil, nil, second.Load)
	first.Store(true)
	for _, kind := range []string{"kv", "files"} {
		x, y := a.Field(kind).(PluginStorage), b.Field(kind).(PluginStorage)
		if x.Kind != kind || x.PluginID != "example" || !x.Active() || y.Active() {
			t.Fatalf("unexpected setup binding for %s", kind)
		}
	}
}
