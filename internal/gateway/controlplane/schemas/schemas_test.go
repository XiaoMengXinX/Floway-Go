package schemas_test

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/cptest"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/schemas"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	z "github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func TestVectors(t *testing.T) {
	t.Parallel()
	all := map[string]z.Schema{
		"accessRecordBody":            schemas.AccessRecordBody,
		"authLoginBody":               schemas.AuthLoginBody,
		"changeOwnPasswordBody":       schemas.ChangeOwnPasswordBody,
		"clientSettingsOverridesBody": schemas.ClientSettingsOverridesBody,
		"createAliasBody":             schemas.CreateAliasBody,
		"createGroupBody":             schemas.CreateGroupBody,
		"createKeyBody":               schemas.CreateKeyBody,
		"createProxyBody":             schemas.CreateProxyBody,
		"createUserBody":              schemas.CreateUserBody,
		"exportQuery":                 schemas.ExportQuery,
		"importBody":                  schemas.ImportBody,
		"modelsQuery":                 schemas.ModelsQuery,
		"performanceQuery":            schemas.PerformanceQuery,
		"proxyOptionsQuery":           schemas.ProxyOptionsQuery,
		"reorderAccessRecordsBody":    schemas.ReorderAccessRecordsBody,
		"reorderUpstreamsBody":        schemas.ReorderUpstreamsBody,
		"resetBackoffBody":            schemas.ResetBackoffBody,
		"resolveAccessBody":           schemas.ResolveAccessBody,
		"rotateKeyBody":               schemas.RotateKeyBody,
		"siteSettingsBody":            schemas.SiteSettingsBody,
		"testProxyBody":               schemas.TestProxyBody,
		"tokenUsageOverviewQuery":     schemas.TokenUsageOverviewQuery,
		"tokenUsageQuery":             schemas.TokenUsageQuery,
		"updateAliasBody":             schemas.UpdateAliasBody,
		"updateGroupBody":             schemas.UpdateGroupBody,
		"updateKeyBody":               schemas.UpdateKeyBody,
		"updateOwnPreferencesBody":    schemas.UpdateOwnPreferencesBody,
		"updateProxyBody":             schemas.UpdateProxyBody,
		"updateUpstreamBody":          schemas.UpdateUpstreamBody,
		"updateUserBody":              schemas.UpdateUserBody,
		"upstreamMetricsQuery":        schemas.UpstreamMetricsQuery,
		"upstreamOptionsQuery":        schemas.UpstreamOptionsQuery,
		"webSearchConfigSchema":       schemas.WebSearchConfigSchema,
		"webSearchUsageQuery":         schemas.WebSearchUsageQuery,
	}
	check := func(c *testvec.Case) {
		name, _ := c.Raw.String("symbol")
		result, err := all[name].Run(c.Context(), c.JSArg(0))
		out := j.NewObject(j.M("success", len(result.Issues) == 0))
		if len(result.Issues) == 0 {
			data := result.Value.(*j.Object)
			for name, value := range data.All() {
				if value == j.Undefined {
					data.Delete(name)
				}
			}
			out.Set("data", data)
		} else {
			issues := j.NewArray()
			for _, issue := range result.Issues {
				issues.Append(issue.Object())
			}
			out.Set("issues", issues)
		}
		c.Check(out, err)
	}
	handlers := testvec.Handlers{
		"boundaries": check,
		"constants": func(c *testvec.Case) {
			name, _ := c.Raw.String("symbol")
			constants := map[string]any{"EXPORT_VERSION": schemas.ExportVersion, "SITE_NAME_MAX_LENGTH": schemas.SiteNameMaxLength, "USERNAME_PATTERN": "/" + schemas.UsernamePattern.String() + "/"}
			c.Check(constants[name], nil)
		},
	}
	for name := range all {
		handlers[name] = check
	}
	testvec.RunWith(t, testvec.Options{Markers: cptest.Markers, Parallel: true}, handlers)
}

func TestSafeguardSettingsSchema(t *testing.T) {
	const key = "anthropicMessagesSafeguardsModels"
	for _, pattern := range []string{"judge.*", "["} {
		input := j.NewObject(j.M(key, j.NewArray(pattern)))
		result, err := schemas.ClientSettingsOverridesBody.Run(t.Context(), input)
		if err != nil || (len(result.Issues) == 0) != (pattern == "judge.*") {
			t.Fatal(pattern, result.Issues, err)
		}
		if len(result.Issues) == 0 && !result.Value.(*j.Object).Has(key) {
			t.Fatal("missing model patterns")
		}
	}
}
