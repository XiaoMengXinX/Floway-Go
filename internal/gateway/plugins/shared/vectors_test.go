package shared

import (
	"maps"
	"slices"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func TestVectors(t *testing.T) {
	str := testvec.Arg[string]
	obj := testvec.Arg[*jsonx.Object]
	arr := testvec.Arg[*jsonx.Array]
	handlers := testvec.Handlers{
		"getHostModuleLevel": func(c *testvec.Case) {
			level := GetHostModuleLevel(str(c, 0), str(c, 1))
			if level == "" {
				c.Check(nil, nil)
			} else {
				c.Check(level, nil)
			}
		},
		"isInternalHostModule": func(c *testvec.Case) { c.Check(IsInternalHostModule(str(c, 0), str(c, 1)), nil) },
		"constants": func(c *testvec.Case) {
			c.Check(jsonx.NewObject(
				jsonx.M("PLUGIN_ARCHIVE_EXTENSION", PluginArchiveExtension), jsonx.M("PLUGIN_MANIFEST_SCHEMA_VERSION", PluginManifestSchemaVersion),
				jsonx.M("HOST_CONTRACT_EPOCH", HostContractEpoch), jsonx.M("PLUGIN_ID_PATTERN", PluginIDPattern.String()),
				jsonx.M("HOST_SERVER_MODULE_SPECIFIERS", HostServerModuleSpecifiers), jsonx.M("HOST_WEB_MODULE_SPECIFIERS", HostWebModuleSpecifiers)), nil)
		},
		"isValidPluginArchivePath":             func(c *testvec.Case) { c.Check(IsValidPluginArchivePath(str(c, 0)), nil) },
		"isValidPluginSdkAssetPath":            func(c *testvec.Case) { c.Check(IsValidPluginSDKAssetPath(str(c, 0)), nil) },
		"isValidPluginSdkTarballFilename":      func(c *testvec.Case) { c.Check(IsValidPluginSDKTarballFilename(str(c, 0)), nil) },
		"formatPluginArchiveFilename":          func(c *testvec.Case) { c.Check(FormatPluginArchiveFilename(str(c, 0), str(c, 1)), nil) },
		"readUnsupportedManifestSchemaVersion": func(c *testvec.Case) { c.Check(ReadUnsupportedManifestSchemaVersion(c.JSArg(0)), nil) },
		"pluginArchivePathSchema":              checkSchema(PluginArchivePathSchema),
		"pluginManifestSchema":                 checkSchema(PluginManifestSchema),
		"parsePluginManifest":                  func(c *testvec.Case) { c.Check(ParsePluginManifest(c.JSArg(0))) },
		"parsePluginSdkMeta":                   func(c *testvec.Case) { c.Check(ParsePluginSDKMeta(c.JSArg(0))) },
		"collectDeclaredWebAssetPaths":         func(c *testvec.Case) { c.Check(CollectDeclaredWebAssetPaths(obj(c, 0)), nil) },
		"computeServerCompatFingerprint":       func(c *testvec.Case) { c.Check(ComputeServerCompatFingerprint(obj(c, 0), obj(c, 1)), nil) },
		"evaluateHostCompatSide":               func(c *testvec.Case) { c.Check(EvaluateHostCompatSide(str(c, 0), obj(c, 1), obj(c, 2)), nil) },
		"arePluginDiagnosticsEqual": func(c *testvec.Case) {
			c.Check(ArePluginDiagnosticsEqual(c.JSArg(0).(*jsonx.Array), c.JSArg(1).(*jsonx.Array)), nil)
		},
		"mergePluginDiagnostics": func(c *testvec.Case) { c.Check(MergePluginDiagnostics(arr(c, 0), arr(c, 1)), nil) },
		"computePluginOverallStatus": func(c *testvec.Case) {
			c.Check(ComputePluginOverallStatus(testvec.Arg[bool](c, 0), str(c, 1), str(c, 2), testvec.Arg[bool](c, 3)), nil)
		},
	}
	for _, name := range slices.Sorted(maps.Keys(handlers)) {
		testvec.RunFile(t, "testdata/vectors/"+name+".json", testvec.Options{Parallel: true}, handlers[name])
	}
}

func checkSchema(schema zodx.Schema) func(*testvec.Case) {
	return func(c *testvec.Case) {
		data, err := zodx.Parse(c.Context(), schema, c.JSArg(0))
		if err != nil {
			issues := jsonx.NewArray()
			for _, issue := range err.(*zodx.Error).Issues {
				issues.Append(issue.Object())
			}
			c.Check(jsonx.NewObject(jsonx.M("success", false), jsonx.M("issues", issues), jsonx.M("errorMessage", err.Error())), nil)
			return
		}
		c.Check(jsonx.NewObject(jsonx.M("success", true), jsonx.M("data", data)), nil)
		if want, ok := c.Raw.String("json"); ok {
			b, err := jsonx.Encode(data)
			if err != nil {
				c.Fatal(err)
			}
			c.Diff("json", want, string(b))
		}
	}
}

func TestEpoch2(t *testing.T) {
	for _, file := range []string{"epoch2.json", "HOST_MODULE_PERMISSIONS.json"} {
		testvec.RunFile(t, "testdata/vectors/"+file, testvec.Options{}, checkEpoch2)
	}
}
func checkEpoch2(c *testvec.Case) {
	input := testvec.Arg[*jsonx.Object](c, 0)
	switch c.Raw.Field("symbol") {
	case "manifest":
		data, err := ParsePluginManifest(input)
		if err == nil {
			c.Check(jsonx.NewObject(jsonx.M("output", data)), nil)
			return
		}
		issues := jsonx.NewArray()
		for _, issue := range err.(*zodx.Error).Issues {
			o := issue.Object()
			issues.Append(jsonx.NewObject(jsonx.M("code", o.Field("code")), jsonx.M("path", o.Field("path")), jsonx.M("message", o.Field("message"))))
		}
		c.Check(jsonx.NewObject(jsonx.M("issues", issues)), nil)
	case "compat":
		table := testvec.Arg[*jsonx.Object](c, 1)
		c.Check(jsonx.NewObject(jsonx.M("fingerprint", ComputeServerCompatFingerprint(input, table)), jsonx.M("server", EvaluateHostCompatSide("server", input, table)), jsonx.M("web", EvaluateHostCompatSide("web", input, table))), nil)
	case "localizedText":
		c.Check(ResolvePluginLocalizedText(input, testvec.Arg[string](c, 1)), nil)
	default:
		c.Fatal("unknown epoch 2 case")
	}
}
