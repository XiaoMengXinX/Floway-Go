package app

import (
	"context"
	"slices"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane"
	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
)

const driverVectors = "testdata/vectors/UpstreamPluginDriver."

type driverUpstreams struct {
	rows  []*repo.UpstreamMeta
	calls int
}

func (s *driverUpstreams) ListMeta(context.Context) ([]*repo.UpstreamMeta, error) {
	s.calls++
	return s.rows, nil
}

func driverInputs(c *testvec.Case) ([]plugins.ManifestEntry, *driverUpstreams) {
	var entries []plugins.ManifestEntry
	for _, v := range testvec.Arg[*j.Array](c, 0).All() {
		o := v.(*j.Object)
		id, _ := o.String("id")
		manifest, _ := o.Object("manifest")
		entries = append(entries, plugins.ManifestEntry{ID: id, Manifest: manifest})
	}
	db := &driverUpstreams{}
	for _, v := range testvec.Arg[*j.Array](c, 1).All() {
		o := v.(*j.Object)
		row := &repo.UpstreamMeta{}
		row.ID, _ = o.String("id")
		row.Kind, _ = o.String("kind")
		row.Name, _ = o.String("name")
		row.Enabled, _ = o.Bool("enabled")
		db.rows = append(db.rows, row)
	}
	return entries, db
}

func TestUpstreamPluginDriver(t *testing.T) {
	registry, err := cp.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	driver := NewUpstreamPluginDriver(registry, dataplane.New())
	if driver.Type() != "upstreams" {
		t.Fatalf("driver type %q", driver.Type())
	}
	testvec.RunFile(t, driverVectors+"inspectUsage.json", testvec.Options{}, func(c *testvec.Case) {
		entries, db := driverInputs(c)
		refs, err := driver.InspectUsage(c.Context(), entries, plugins.Repository{Upstreams: db})
		if err != nil {
			c.Fatal(err)
		}
		if len(refs) != len(entries) {
			c.Fatalf("got %d usage lists for %d plugins", len(refs), len(entries))
		}
		// The Go map carries values, the manifest sequence carries insertion order.
		ordered := &testvec.Map{}
		for _, e := range entries {
			list := refs[e.ID]
			if list == nil {
				c.Fatalf("missing usage list for %q", e.ID)
			}
			ordered.Entries = append(ordered.Entries, [2]any{e.ID, list})
		}
		p, q := refs["p"], refs["q"]
		shared := p.Len() > 0 && q.Len() > 1 && p.At(0) != nil && p.At(0) == q.At(1)
		c.Check(j.NewObject(j.M("refs", ordered), j.M("count", db.calls), j.M("shared", shared)), nil)
	})
	testvec.RunFile(t, driverVectors+"resolveMatchingPluginIds.json", testvec.Options{}, func(c *testvec.Case) {
		entries, db := driverInputs(c)
		var req plugins.Requirements
		if arg := c.JSArg(2); arg != j.Undefined {
			req = plugins.Requirements{}
			for k, v := range arg.(*j.Object).All() {
				values := v.(*j.Array)
				kinds := make([]string, values.Len())
				for i, kind := range values.All() {
					kinds[i] = kind.(string)
				}
				req[k] = kinds
			}
		}
		ids, err := driver.ResolveMatchingPluginIDs(c.Context(), entries, plugins.Repository{Upstreams: db}, req)
		c.Check(j.NewObject(j.M("ids", ids), j.M("count", db.calls)), err)
	})
	testvec.RunFile(t, driverVectors+"validateUpdate.json", testvec.Options{}, func(c *testvec.Case) {
		usage := testvec.Arg[*j.Array](c, 1)
		original := slices.Clone(usage.Items())
		res, err := driver.ValidateUpdate(testvec.Arg[*j.Object](c, 0), usage)
		got := j.NewObject(j.M("ok", res.OK))
		if res.Error != "" {
			got.Set("error", res.Error)
		}
		if res.InUse != nil {
			got.Set("inUse", res.InUse)
			for i, ref := range res.InUse.All() {
				if !slices.Contains(original, ref) {
					c.Errorf("inUse[%d] is not an original usage reference", i)
				}
			}
		}
		c.Check(got, err)
	})
}
