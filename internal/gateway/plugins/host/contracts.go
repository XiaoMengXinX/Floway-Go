package host

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func pluginContractBindings() *jsonx.Object {
	return object(
		"PLUGIN_ID_PATTERN", shared.PluginIDPattern.String(),
		"PLUGIN_CONTRIBUTION_SLUG_PATTERN", shared.PluginContributionSlugPattern.String(),
		"PLUGIN_CONTRIBUTION_ID_PATTERN", shared.PluginContributionIDPattern.String(),
		"PLUGIN_STORAGE_MAX_KEY_LENGTH", shared.PluginStorageMaxKeyLength,
		"PLUGIN_STORAGE_DEFAULT_LIST_LIMIT", shared.PluginStorageDefaultListLimit,
		"PLUGIN_STORAGE_MAX_LIST_LIMIT", shared.PluginStorageMaxListLimit,
		"PLUGIN_KV_MAX_VALUE_BYTES", shared.PluginKVMaxValueBytes,
		"parsePluginLocalizedText", callback(func(_ context.Context, a []any) (any, error) {
			v, err := shared.ParsePluginLocalizedText(a[0])
			if err == nil {
				return object("ok", true, "value", v), nil
			}
			issues := jsonx.NewArray()
			for _, issue := range err.(*zodx.Error).Issues {
				obj := issue.Object()
				issues.Append(object("path", obj.Field("path"), "message", obj.Field("message")))
			}
			return object("ok", false, "issues", issues), nil
		}),
		"resolvePluginLocalizedText", callback(func(_ context.Context, a []any) (any, error) {
			return shared.ResolvePluginLocalizedText(a[0], str(a[1])), nil
		}),
	)
}

const pluginContractsSource = `
const contracts=modules["@floway-dev/plugin-contracts"];
Object.assign(contracts,go.contracts);
for(const name of ["PLUGIN_ID_PATTERN","PLUGIN_CONTRIBUTION_SLUG_PATTERN","PLUGIN_CONTRIBUTION_ID_PATTERN"])contracts[name]=new RegExp(contracts[name]);
Object.assign(contracts,{
 formatNamespacedContributionId:(id,slug)=>id+":"+slug,
 isNamespacedContributionId:id=>contracts.PLUGIN_CONTRIBUTION_ID_PATTERN.test(id)&&String(id).includes(":"),
 parseOwnedContributionSlug:(id,key)=>{
  if(!key.startsWith(id+":"))return null;
  const slug=key.slice(id.length+1);
  return contracts.PLUGIN_CONTRIBUTION_SLUG_PATTERN.test(slug)?slug:null
 },
 parsePluginLocalizedText:raw=>go.contracts.parsePluginLocalizedText(raw),
 resolvePluginLocalizedText:(value,language)=>{
  if(typeof value==="string")return value;
  const tag=language.trim();
  if(value==null)throw new TypeError("Cannot convert undefined or null to object");
  return go.contracts.resolvePluginLocalizedText(value,tag)
 }
});
`
