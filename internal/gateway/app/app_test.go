package app

import (
	"maps"
	"reflect"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/host"
	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func limit(o *j.Object, key string) *float64 {
	if n, ok := o.Number(key); ok {
		value := n.Float64()
		return &value
	}
	return nil
}

// Separate handlers implement setup and dynamic actions. The router folds
// middleware and validation into a single handler per fixed method and path.
func fixedPatterns(routes *j.Array) map[string]bool {
	patterns := map[string]bool{}
	for _, item := range routes.All() {
		pair := item.(*j.Array)
		method, path := pair.At(0).(string), pair.At(1).(string)
		if (method == "ALL" && !strings.HasPrefix(path, "/api/plugins/:id/ext")) || strings.HasPrefix(path, "/api/setup/:token") {
			continue
		}
		patterns[method+" "+path] = true
	}
	return patterns
}

func registeredPatterns(a *App) map[string]bool {
	router := reflect.ValueOf(a.Mux).Elem()
	patterns := map[string]bool{}
	for _, key := range []string{"public", "protected"} {
		list := router.FieldByName(key)
		for i := range list.Len() {
			r := list.Index(i)
			segments := r.FieldByName("segments")
			parts := make([]string, segments.Len())
			for k := range parts {
				parts[k] = segments.Index(k).String()
			}
			patterns[r.FieldByName("method").String()+" "+strings.Join(parts, "/")] = true
		}
	}
	return patterns
}

func TestCreateApp(t *testing.T) {
	var patterns map[string]bool
	testvec.RunFile(t, "testdata/vectors/createApp.json", testvec.Options{}, func(c *testvec.Case) {
		var raw *j.Object
		if len(c.Args()) != 0 {
			raw, _ = testvec.Arg[*j.Object](c, 0).Object("pluginManagerOptions")
		}
		mode, _ := raw.String("activationMode")
		table, _ := raw.Object("hostCompatTable")
		opts := Options{Repo: repo.New(nil, repo.Options{}), PluginManagerOptions: plugins.PluginManagerOptions{
			HostCompatTable: table, ActivationMode: mode, MaxActiveServerPlugins: limit(raw, "maxActiveServerPlugins"), MaxCachedWebAssetPlugins: limit(raw, "maxCachedWebAssetPlugins"),
		}}
		a, err := CreateApp(opts)
		if err != nil {
			c.Fatal(err)
		}
		defer a.Close()
		next, err := CreateApp(opts)
		if err != nil {
			c.Fatal(err)
		}
		defer next.Close()
		want, _ := c.Raw.Object("result")
		if routes, ok := want.Array("routes"); ok {
			patterns = fixedPatterns(routes)
		}
		actual := registeredPatterns(a)
		if !maps.Equal(actual, patterns) {
			for k := range patterns {
				if !actual[k] {
					c.Errorf("missing route %s", k)
				}
			}
			for k := range actual {
				if !patterns[k] {
					c.Errorf("unexpected route %s", k)
				}
			}
		}
		c.Diff("matches", want.Field("matches"), maps.Equal(actual, patterns) && a.Setup != nil && a.Actions != nil)
		c.Diff("fresh", want.Field("fresh"), next.Mux != a.Mux && next.PluginManager != a.PluginManager)
		m := reflect.ValueOf(a.PluginManager).Elem()
		activation := "eager"
		if m.FieldByName("lazy").Bool() {
			activation = "lazy"
		}
		c.Diff("mode", want.Field("mode"), activation)
		c.Diff("limit", want.Field("limit"), m.FieldByName("limit").Float())
		c.Diff("webLimit", want.Field("webLimit"), m.FieldByName("web").Elem().FieldByName("capacity").Float())
		if table == nil {
			table = shared.HostCompatTable
		}
		if m.FieldByName("table").Pointer() != reflect.ValueOf(table).Pointer() {
			c.Fatal("unexpected compatibility table")
		}
		c.Diff("epoch", want.Field("epoch"), table.Field("hostContractEpoch"))
		c.Diff("host", want.Field("host"), m.FieldByName("hostImport").Pointer() == reflect.ValueOf(host.ServerImport).Pointer())
		drivers := m.FieldByName("drivers")
		expected := []plugins.PluginContributionDriver{&UpstreamPluginDriver{}, &customMetadataDriver{}, &ModelsCatalogPluginDriver{}, &PipelineStagesDriver{}, &ScheduledJobsDriver{}, &ControlRoutesDriver{}}
		if drivers.Len() != len(expected) {
			c.Fatalf("unexpected plugin driver count: %d", drivers.Len())
		}
		kinds := j.NewArray()
		for i, driver := range expected {
			if got := drivers.Index(i).Elem().Type(); got != reflect.TypeOf(driver) {
				c.Fatalf("unexpected plugin driver %d: %s", i, got)
			}
			kinds.Append(driver.Type())
		}
		c.Diff("drivers", want.Field("drivers"), kinds)
		c.Diff("active", want.Field("active"), a.PluginManager.GetActiveServerPluginIDsForTesting())
		c.Diff("kinds", want.Field("kinds"), builtinKinds())
	})
}
