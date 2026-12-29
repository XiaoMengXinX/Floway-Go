package runtime

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func optionalString(v any) *string {
	if s, ok := v.(string); ok {
		return &s
	}
	return nil
}

func recordFromObject(o *jsonx.Object) *repo.Plugin {
	r := reportMetadata(o)
	r.ArchiveKey = str(o, "archiveKey")
	r.ManifestJSON = str(o, "manifestJson")
	r.ArchiveIncompatible = o.Field("archiveIncompatible") == true
	r.ArchiveDiagnosticsJSON = optionalString(o.Field("archiveDiagnosticsJson"))
	r.ServerStatus = (*repo.PluginServerStatus)(optionalString(o.Field("serverStatus")))
	r.ServerDiagnosticsJSON = optionalString(o.Field("serverDiagnosticsJson"))
	r.ServerCompatFingerprint = optionalString(o.Field("serverCompatFingerprint"))
	return r
}

func TestReportVectors(t *testing.T) {
	object := testvec.Arg[*jsonx.Object]
	array := testvec.Arg[*jsonx.Array]
	handlers := testvec.Handlers{
		"parseStoredManifest": func(c *testvec.Case) {
			m, ds, err := ParseStoredManifest(testvec.Arg[string](c, 0))
			c.Check(jsonx.NewObject(jsonx.M("manifest", nullable(m)), jsonx.M("diagnostics", ds)), err)
		},
		"parsePersistedDiagnostics": func(c *testvec.Case) { c.Check(ParsePersistedDiagnostics(optionalString(c.Arg(0)))) },
		"evaluateWebStatus": func(c *testvec.Case) {
			s, ds := EvaluateWebStatus(testvec.Arg[bool](c, 0), object(c, 1), object(c, 2))
			c.Check(jsonx.NewObject(jsonx.M("status", s), jsonx.M("diagnostics", ds)), nil)
		},
		"buildReport": func(c *testvec.Case) {
			o := object(c, 1)
			var partial *bool
			if x, ok := o.Bool("hasPartialErrors"); ok {
				partial = &x
			}
			c.Check(BuildReport(reportMetadata(object(c, 0)), ReportFields{obj(o, "manifest"), str(o, "serverStatus"), str(o, "webStatus"), arr(o, "inUse"), arr(o, "diagnostics"), partial}), nil)
		},
		"buildStoredReport": func(c *testvec.Case) {
			c.Check(BuildStoredReport(recordFromObject(object(c, 0)), object(c, 1), array(c, 2)))
		},
		"PluginWebAssetCache": checkCache,
		"PluginOperationError": func(c *testvec.Case) {
			var o *jsonx.Object
			if len(c.Args()) > 2 {
				o = object(c, 2)
			}
			e := NewPluginOperationError(testvec.Arg[string](c, 0), testvec.Arg[string](c, 1), arr(o, "inUse"), arr(o, "diagnostics"))
			c.Check(jsonx.NewObject(jsonx.M("name", e.ErrorName()), jsonx.M("message", e.Error()), jsonx.M("code", e.Code), jsonx.M("keys", e.OwnFields().Keys())), nil)
		},
	}
	for name, build := range map[string]func(*repo.Plugin, *jsonx.Object, *jsonx.Array, *jsonx.Array) *jsonx.Object{"buildArchiveIncompatibleReport": BuildArchiveIncompatibleReport, "buildLoadFailureReport": BuildLoadFailureReport} {
		handlers[name] = func(c *testvec.Case) {
			m, _ := c.Arg(1).(*jsonx.Object)
			c.Check(build(reportMetadata(object(c, 0)), m, array(c, 2), array(c, 3)), nil)
		}
	}
	for name, h := range handlers {
		testvec.RunFile(t, "testdata/vectors/"+name+".json", testvec.Options{Parallel: true}, h)
	}
}

func numberOption(o *jsonx.Object, key string) *float64 {
	if n, ok := o.Number(key); ok {
		v := n.Float64()
		return &v
	}
	return nil
}

func checkCache(c *testvec.Case) {
	cache := NewPluginWebAssetCache(numberOption(c.Raw, "maxCachedPlugins"))
	for _, v := range arr(c.Raw, "steps").All() {
		step := v.(*jsonx.Object)
		op := arr(step, "op")
		var id, sha string
		if op.Len() > 1 {
			id = op.At(1).(string)
		}
		if op.Len() > 2 {
			sha = op.At(2).(string)
		}
		var result any
		var err error
		switch op.At(0) {
		case "populate":
			paths := op.At(3).(*jsonx.Array)
			entries := jsonx.NewObject()
			for _, v := range paths.All() {
				if v != "missing" {
					path := v.(string)
					entries.Set(path, []byte(id+":"+sha+":"+path))
				}
			}
			web := jsonx.NewObject(jsonx.M("entry", paths.At(0)), jsonx.M("styles", jsonx.NewArray(paths.Items()[1:]...)))
			files, e := cache.Populate(id, sha, jsonx.NewObject(jsonx.M("web", web)), entries)
			result, err = files.Keys(), e
		case "get":
			if data := cache.Get(id, sha, op.At(3).(string)); data != nil {
				result = string(data)
			}
		case "delete":
			cache.Delete(id, sha)
		case "evictPlugin":
			cache.EvictPlugin(id)
		case "clear":
			cache.Clear()
		default:
			c.Fatal(op.At(0))
		}
		if want, ok := step.Object("error"); ok {
			if err == nil {
				c.Fatal("expected error")
			}
			c.Diff("message", want.Field("message"), err.Error())
		} else if err != nil {
			c.Fatal(err)
		} else if want, ok := step.Get("result"); ok {
			c.Diff("result", want, result)
		}
	}
}

func TestLoaderVector(t *testing.T) {
	ResetPluginServerLoaderForTesting()
	testvec.RunFile(t, "testdata/vectors/getPluginServerLoader.json", testvec.Options{}, func(c *testvec.Case) { c.Check(GetPluginServerLoader()) })
}
