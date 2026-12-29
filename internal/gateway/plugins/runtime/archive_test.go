package runtime

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"testing"
)

func TestArchiveVectors(t *testing.T) {
	opts := testvec.Options{Parallel: true}
	testvec.RunFile(t, "testdata/vectors/unpackPluginArchiveEntries.json", opts, func(c *testvec.Case) {
		files, err := UnpackPluginArchiveEntries(testvec.Arg[[]byte](c, 0))
		out := jsonx.NewObject(jsonx.M("ok", err == nil))
		if err != nil {
			out.Set("error", err.Error())
		} else {
			a := jsonx.NewArray()
			for k, v := range files.All() {
				a.Append(jsonx.NewArray(k, v))
			}
			out.Set("entries", a)
		}
		c.Check(out, nil)
	})
	testvec.RunFile(t, "testdata/vectors/unpackAndAuditPluginArchive.json", opts, func(c *testvec.Case) {
		r := UnpackAndAuditPluginArchive(c.Context(), testvec.Arg[[]byte](c, 0))
		out := jsonx.NewObject(jsonx.M("ok", r.Archive != nil))
		if a := r.Archive; a != nil {
			archive := jsonx.NewObject(jsonx.M("sha256", a.SHA256), jsonx.M("manifest", a.Manifest), jsonx.M("entries", a.Entries.Keys()))
			if a.ServerSource != nil {
				archive.Set("serverSource", *a.ServerSource)
			}
			archive.Set("manifestJson", stringify(a.Manifest))
			out.Set("archive", archive)
		} else {
			out.Set("kind", r.Kind)
			out.Set("error", r.Error)
			out.Set("sha256", r.SHA256)
			out.Set("manifest", nullable(r.Manifest))
			if r.Identity != nil {
				out.Set("identity", r.Identity)
				out.Set("manifestJson", r.ManifestJSON)
			}
			out.Set("diagnostics", r.Diagnostics)
		}
		c.Check(out, nil)
	})
}
