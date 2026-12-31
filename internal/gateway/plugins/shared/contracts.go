package shared

import "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"

type contractTypes struct {
	contribution string
	module       string
	symbols      []string
}

var serverContractTypes = []contractTypes{
	{"", "gateway-plugins-shared", []string{"PluginBaseContext", "PluginFileStore", "PluginKvStore", "PluginModule", "PluginServerContext"}},
	{"upstreams", "upstream", []string{"UpstreamGetModelsOptions", "UpstreamRegistration", "UpstreamScheduledOptions"}},
	{"upstreams", "upstream-control-plane", []string{"AnyUpstreamControlPlaneRegistration", "BlueprintUpstreamRecordBase", "SerializedUpstreamRecordBase", "UpstreamControlPlaneRouteDeps"}},
	{"customModelMetadata", "upstream-custom-shared", []string{"CustomModelMetadataContext", "CustomModelMetadataEnricher", "CustomModelMetadataEntry"}},
	{"modelsCatalog", "gateway-data-plane/models-catalog", []string{"CatalogUpstreamMeta", "ModelsCatalogApiKey", "ModelsCatalogContribution", "ModelsCatalogEntry", "ModelsCatalogFormatter", "ModelsCatalogRequestContext", "ModelsCatalogTransform", "ModelsCatalogUser", "PublicModel", "PublicModelAliasedFrom", "UpstreamModel"}},
	{"pipelineStages", "gateway-data-plane/pipeline-stages", []string{"GatewayRequest", "GatewayServices", "InboundHttpResponse", "InboundProtocolResponse", "PluginPipelineStep"}},
	{"scheduledJobs", "gateway-plugins-shared", []string{"PluginScheduledJobHandler", "ScheduledJobRunContext"}},
	{"controlRoutes", "gateway-plugins-shared", []string{"PluginControlRoutesAuth", "PluginControlRoutesAuthMethod", "PluginControlRoutesUser", "PluginControlRoutesVars"}},
}

var webContractTypes = []contractTypes{
	{"", "gateway-plugins-shared", []string{"PluginBaseContext", "PluginModule"}},
	{"upstreams", "upstream-web", []string{"UpstreamConfigSectionProps", "UpstreamWebRegistration"}},
	{"panel", "gateway-plugins-shared", []string{"PluginPanelFetch", "PluginPanelLoadContext", "PluginPanelLoader", "PluginPanelProps"}},
}

func CollectDeclaredHostContractTypes(side string) map[string][]string {
	return collectHostContractTypes(side, nil)
}

func CollectRequiredHostContractTypes(side string, contributions *jsonx.Object) map[string][]string {
	return collectHostContractTypes(side, func(key string) bool { return HasDeclaredContribution(contributions, key) })
}

func collectHostContractTypes(side string, include func(string) bool) map[string][]string {
	groups := serverContractTypes
	if side == "web" {
		groups = webContractTypes
	}
	result := make(map[string][]string)
	for _, g := range groups {
		if g.contribution != "" && include != nil && !include(g.contribution) {
			continue
		}
		pkg := "@floway-dev/" + g.module
		result[pkg] = append(result[pkg], g.symbols...)
	}
	return result
}
