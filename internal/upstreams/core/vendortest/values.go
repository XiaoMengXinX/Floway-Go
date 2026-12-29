// Package vendortest runs the common Ollama and Kimi Code vector formats.
package vendortest

import (
	"maps"
	"reflect"
	"strings"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	t "github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func Text(o *j.Object, k string) string    { v, _ := o.String(k); return v }
func Float(o *j.Object, k string) float64  { v, _ := o.Number(k); return v.Float64() }
func Obj(o *j.Object, k string) *j.Object  { v, _ := o.Object(k); return v }
func Array(o *j.Object, k string) *j.Array { v, _ := o.Array(k); return v }
func Arg(c *t.Case, i int) *j.Object       { return t.Arg[*j.Object](c, i) }
func Record(o *j.Object) *s.UpstreamRecord {
	return &s.UpstreamRecord{ID: Text(o, "id"), Kind: Text(o, "kind"), Name: Text(o, "name"), Enabled: o.Field("enabled") == true, Config: o.Field("config"), State: o.Field("state"), OptionOverrides: Obj(o, "optionOverrides"), UsageRefreshIntervalMinutes: Float(o, "usageRefreshIntervalMinutes")}
}

func Snapshot(o *j.Object) *s.UpstreamSnapshot {
	return s.ToUpstreamSnapshot(Record(o), int64(Float(o, "version")))
}

func Manual(raw any) []s.ModelConfig {
	list, _ := raw.(*j.Array)
	out := make([]s.ModelConfig, list.Len())
	for i, v := range list.All() {
		out[i] = v.(*j.Object)
	}
	return out
}

func AssertRecord(assert func(*s.UpstreamRecord) (*s.UpstreamRecord, error)) func(*t.Case) {
	return func(c *t.Case) {
		raw := Arg(c, 0)
		input := Record(raw)
		got, err := assert(input)
		if err != nil {
			c.Check(nil, err)
			return
		}
		if got == input || input.Config != raw.Field("config") {
			c.Fatal("record was not copied")
		}
		copy := *input
		copy.Config = got.Config
		if !reflect.DeepEqual(copy, *got) {
			c.Fatal("record fields changed")
		}
		out := raw.ShallowCopy()
		out.Set("config", got.Config)
		c.Check(out, nil)
	}
}

func Serialize(fn cp.RecordSerializer) func(*t.Case) {
	return func(c *t.Case) { a, _ := c.Arg(2).(*j.Array); c.Check(fn(Arg(c, 0), Record(Arg(c, 1)), a.Items())) }
}

func Runtime(r *core.Registration) *j.Object {
	ops := j.NewArray()
	for _, op := range core.ProtocolOps {
		if r.Pipelines[op] != nil {
			ops.Append(string(op))
		}
	}
	return j.NewObject(j.M("kind", r.Kind), j.M("catalogMode", string(r.CatalogMode)), j.M("pipelines", ops),
		j.M("sameRemoteConnection", r.SameRemoteConnection != nil), j.M("projectManualModels", r.ProjectManualModels != nil),
		j.M("runScheduledTask", r.RunScheduledTask != nil), j.M("requiresNetworkForModels", r.RequiresNetworkForModels != nil), j.M("optionDefaultsForRecord", r.OptionDefaultsForRecord != nil))
}

func Control(r *cp.Registration) *j.Object {
	keys := j.NewArray()
	value := reflect.ValueOf(r).Elem()
	for i := range value.NumField() {
		if !value.Field(i).IsZero() {
			key := value.Type().Field(i).Name
			keys.Append(strings.ToLower(key[:1]) + key[1:])
		}
	}
	return j.NewObject(j.M("kind", r.Kind), j.M("keys", keys))
}

func Ports(d p.StepDef) *j.Object {
	slots := func(spec p.Spec) *j.Array {
		a := j.NewArray()
		for _, slot := range spec {
			presence := "required"
			if slot.Presence == p.Optional {
				presence = "optional"
			}
			a.Append(j.NewArray(slot.Key, presence))
		}
		return a
	}
	edge := func(e p.Edge) *j.Object {
		keys := j.NewArray()
		for _, key := range e.Consumes {
			keys.Append(key.Name())
		}
		return j.NewObject(j.M("needs", slots(e.Needs)), j.M("provides", slots(e.Provides)), j.M("consumes", keys))
	}
	var short any
	if d.ShortCircuit != nil {
		short = slots(d.ShortCircuit)
	}
	return j.NewObject(j.M("kind", "step"), j.M("name", d.Name), j.M("request", edge(d.Request)), j.M("response", edge(d.Response)), j.M("shortCircuit", short))
}

func Options(dir string) t.Options {
	markers := maps.Clone(coretest.Markers)
	markers["$fn"] = func(_ *t.Decoder, m *j.Object) (any, error) { return m.Field("$fn"), nil }
	return t.Options{Dir: dir, Parallel: true, Markers: markers}
}

func Identity(o *j.Object) s.MetricIdentity {
	return s.MetricIdentity{Name: Text(o, "name"), Labels: Obj(o, "labels")}
}

func DisplayOptions(o *j.Object) s.MetricDisplayOptions {
	return s.MetricDisplayOptions{QuotaDisplay: s.QuotaDisplay(Text(o, "quotaDisplay"))}
}

func Display(d *s.MetricDisplay) any {
	if d == nil {
		return nil
	}
	points := j.NewArray()
	for _, x := range []float64{0, 30, 100, 120} {
		points.Append(j.NewArray(j.Float(x), j.Float(d.ToDisplayValue(x))))
	}
	o := j.NewObject(j.M("name", d.Name), j.M("labelKey", t.Normalize(d.LabelKey)))
	if d.Unit != "percent" {
		o.Set("unit", d.Unit)
	}
	o.Set("axisPriority", j.Int(int64(d.AxisPriority)))
	o.Set("windowSeconds", t.Normalize(d.WindowSeconds))
	o.Set("emptyValue", t.Normalize(d.EmptyValue))
	o.Set("form", d.Form)
	o.Set("unit", d.Unit)
	o.Set("toDisplayValue", points)
	return o
}

func identity(i s.MetricIdentity) *j.Object {
	return j.NewObject(j.M("name", i.Name), j.M("labels", i.Labels))
}

func Metrics(fn func(any) ([]s.MetricObservation, error)) func(*t.Case) {
	return func(c *t.Case) {
		data, err := fn(c.JSArg(0))
		out := j.NewArray()
		for _, m := range data {
			o := identity(m.MetricIdentity)
			o.Set("value", j.Float(m.Value))
			out.Append(o)
		}
		c.Check(out, err)
	}
}

func Displays(fn func([]s.MetricSample, s.MetricDisplayOptions) ([]s.DisplayedMetricSeries, error)) func(*t.Case) {
	return func(c *t.Case) {
		var samples []s.MetricSample
		for _, v := range t.Arg[*j.Array](c, 0).All() {
			o := v.(*j.Object)
			samples = append(samples, s.MetricSample{MetricIdentity: Identity(o), Timestamp: Float(o, "timestamp"), Value: Float(o, "value")})
		}
		groups, err := fn(samples, DisplayOptions(Arg(c, 1)))
		result := j.NewArray()
		for _, g := range groups {
			list := j.NewArray()
			for _, sample := range g.Samples {
				o := identity(sample.MetricIdentity)
				o.Set("value", j.Float(sample.Value))
				o.Set("timestamp", j.Float(sample.Timestamp))
				list.Append(o)
			}
			result.Append(j.NewObject(j.M("identity", identity(g.Identity)), j.M("samples", list), j.M("display", Display(&g.Display))))
		}
		c.Check(result, err)
	}
}
