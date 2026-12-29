package controlplane

import (
	"reflect"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx/zodtest"
)

func record(v any) *shared.UpstreamRecord {
	o := v.(*jsonx.Object)
	id, _ := o.String("id")
	kind, _ := o.String("kind")
	options, _ := o.Object("optionOverrides")
	state, _ := o.Get("state")
	return &shared.UpstreamRecord{ID: id, Kind: kind, Config: o.Field("config"), State: state, OptionOverrides: options}
}

func registrationKeys(reg any) *jsonx.Array {
	v := reflect.ValueOf(reg).Elem()
	keys := jsonx.NewArray()
	for i := 0; i < v.NumField(); i++ {
		if !v.Field(i).IsZero() {
			name := v.Type().Field(i).Name
			keys.Append(strings.ToLower(name[:1]) + name[1:])
		}
	}
	return keys
}

func TestVectors(t *testing.T) {
	r := Registration
	serializer := func(fn cp.RecordSerializer) func(*testvec.Case) {
		return func(c *testvec.Case) {
			a, _ := c.Arg(2).(*jsonx.Array)
			c.Check(fn(c.Arg(0).(*jsonx.Object), record(c.Arg(1)), a.Items()))
		}
	}
	testvec.RunWith(t, testvec.Options{Parallel: true}, testvec.Handlers{
		"constants": func(c *testvec.Case) {
			fields := jsonx.NewArray()
			for _, f := range r.CreateBodyFields {
				fields.Append(f.Name)
			}
			c.Check(jsonx.NewObject(jsonx.M("kind", r.Kind), jsonx.M("keys", registrationKeys(r)), jsonx.M("createBodyFields", fields)), nil)
		},
		"azureConfigSchema":       zodtest.SafeParse(ConfigSchema),
		"azureManualModelsSchema": zodtest.SafeParse(ManualModelsSchema),
		"normalizeConfig":         func(c *testvec.Case) { c.Check(r.NormalizeConfig(record(c.Arg(0)))) },
		"serializeBlueprint":      func(c *testvec.Case) { c.Check(r.SerializeBlueprint(c.Arg(0).(*jsonx.Object)), nil) },
		"serializeFull":           serializer(r.SerializeFull),
		"serializeRedacted":       serializer(r.SerializeRedacted),
	})
}
