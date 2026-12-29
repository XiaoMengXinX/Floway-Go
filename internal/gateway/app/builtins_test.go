package app

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestBuiltinUpstreams(t *testing.T) {
	testvec.RunFile(t, "testdata/vectors/BUILTIN_UPSTREAM_REGISTRATIONS.json", testvec.Options{}, func(c *testvec.Case) {
		want, _ := c.Raw.Array("result")
		if len(BuiltinUpstreamRegistrations) != want.Len() {
			c.Fatal("incorrect built-in count")
		}
		for i, reg := range BuiltinUpstreamRegistrations {
			spec := want.At(i).(*jsonx.Object)
			runtime, err := core.Registry.Get(reg.Kind)
			if err != nil {
				c.Fatal(err)
			}
			c.Diff("kind", spec.Field("kind"), reg.Kind)
			c.Diff("mode", spec.Field("mode"), string(runtime.CatalogMode))
			c.Diff("builtin", spec.Field("builtin"), core.Registry.IsBuiltin(reg.Kind))
			c.Diff("same", spec.Field("same"), reg.Runtime == runtime)
			owner, owned := core.Registry.PluginOwner(reg.Kind)
			if owned || spec.Field("owner") != nil {
				c.Errorf("unexpected owner %q for %s", owner, reg.Kind)
			}
			// The registry indexes pipelines by operation. Check the full key set.
			ops, _ := spec.Array("ops")
			if len(runtime.Pipelines) != ops.Len() {
				c.Errorf("%s: got %d ops, want %d", reg.Kind, len(runtime.Pipelines), ops.Len())
			}
			for _, name := range ops.All() {
				if runtime.Pipelines[core.ProtocolOp(name.(string))] == nil {
					c.Errorf("%s: no pipeline for %s", reg.Kind, name)
				}
			}
			hooks := jsonx.NewArray()
			v := reflect.ValueOf(reg).Elem()
			for index := range v.NumField() {
				f := v.Field(index)
				if f.Kind() != reflect.Func || f.IsNil() {
					continue
				}
				name := v.Type().Field(index).Name
				hooks.Append(strings.ToLower(name[:1]) + name[1:])
			}
			c.Diff(reg.Kind+" hooks", spec.Field("hooks"), hooks)
		}
		if !slices.Equal(core.Registry.Kinds(), builtinKinds()) {
			c.Error("runtime registry order differs from control registry")
		}
	})
}

func builtinKinds() []string {
	kinds := make([]string, len(BuiltinUpstreamRegistrations))
	for i, r := range BuiltinUpstreamRegistrations {
		kinds[i] = r.Kind
	}
	return kinds
}
