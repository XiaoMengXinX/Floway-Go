package host

import (
	"context"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func optionSpecs() *jsonx.Object {
	specs := jsonx.NewObject()
	for _, id := range shared.Epoch1UpstreamOptionIDs {
		s := shared.OptionSpec{ID: "vendorDialect", Group: "general", Kind: shared.EnumOption, Values: []string{"standard", "deepseek", "qwen", "mistral"}}
		if id != "vendorDialect" {
			s = shared.UpstreamOptionSpecs[slices.Index(shared.UpstreamOptionIDs, id)]
		}
		o := object("kind", string(s.Kind))
		if s.Values != nil {
			o.Set("values", s.Values)
		}
		if s.Presets != nil {
			o.Set("presets", s.Presets)
		}
		if s.Integer {
			o.Set("integer", true)
		}
		set(o, "minLength", s.MinLength)
		set(o, "maxLength", s.MaxLength)
		set(o, "min", s.Min)
		set(o, "max", s.Max)
		if s.IntegerRange != nil {
			o.Set("integerRange", object("min", s.IntegerRange.Min, "max", s.IntegerRange.Max))
		}
		o.Set("group", s.Group)
		specs.Set(s.ID, o)
	}
	return specs
}
func optionSpec(o *jsonx.Object) shared.OptionSpec {
	spec := shared.OptionSpec{Kind: shared.OptionKind(textField(o, "kind")), Values: stringsOf(array(o, "values")), Presets: stringsOf(array(o, "presets")), Integer: o.Field("integer") == true}
	if n, ok := jsonx.ReadFinite(o.Field("min")); ok {
		spec.Min = &n
	}
	if n, ok := jsonx.ReadFinite(o.Field("max")); ok {
		spec.Max = &n
	}
	if n, ok := jsonx.ReadSafeInteger(o.Field("minLength")); ok {
		v := int(n)
		spec.MinLength = &v
	}
	if n, ok := jsonx.ReadSafeInteger(o.Field("maxLength")); ok {
		v := int(n)
		spec.MaxLength = &v
	}
	if bounds, ok := o.Object("integerRange"); ok {
		min, minOK := jsonx.ReadSafeInteger(bounds.Field("min"))
		max, maxOK := jsonx.ReadSafeInteger(bounds.Field("max"))
		if minOK && maxOK {
			spec.IntegerRange = &shared.OptionIntegerRange{Min: int(min), Max: int(max)}
		}
	}
	return spec
}
func resolveOptions(_ context.Context, a []any) (any, error) {
	var layers []shared.OptionLayer
	for _, v := range asArray(a[1]).All() {
		layer := asObject(v)
		layers = append(layers, shared.OptionLayer{Scope: textField(layer, "scope"), Overrides: obj(layer, "overrides")})
	}
	o := jsonx.NewObject()
	for _, id := range shared.Epoch1UpstreamOptionIDs {
		value, source := asObject(a[0]).Field(id), "default"
		for _, layer := range layers {
			if v, ok := layer.Overrides.Get(id); ok && v != jsonx.Undefined {
				value, source = v, layer.Scope
			}
		}
		o.Set(id, object("source", source, "value", value))
	}
	return o, nil
}
func field(fn func(any, string) (*jsonx.Object, error)) callback {
	return func(_ context.Context, a []any) (any, error) {
		value, err := fn(a[0], str(a[1]))
		if value == nil {
			return jsonx.Undefined, err
		}
		return value, err
	}
}
func optionalString(s string) any {
	if s == "" {
		return nil
	}
	return s
}
func enumStrings[T ~string](values []T) []string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = string(v)
	}
	return out
}
func sharedBindings() *jsonx.Object {
	return object("CLAUDE_CODE_CLIENT_PROFILE_OPTIONS", shared.ClaudeCodeClientProfileOptions,
		"CLIENT_PROFILES", shared.ClientProfiles, "GENERATION_ENDPOINT_KEYS", shared.GenerationEndpointKeys, "IMAGE_ENDPOINT_KEYS", shared.ImageEndpointKeys,
		"MODEL_KINDS", enumStrings(shared.ModelKinds), "MODEL_PREFIX_MAX_LENGTH", shared.ModelPrefixMaxLength, "MODEL_PREFIX_REGEX", shared.ModelPrefixPattern.String(),
		"OUTPUT_MODALITY_ORDER", shared.OutputModalityOrder, "QUOTA_DISPLAYS", enumStrings(shared.QuotaDisplays),
		"UPSTREAM_OPTION_GROUPS", shared.UpstreamOptionGroups, "UPSTREAM_OPTION_SPECS", optionSpecs(),
		"defaultOutputModalitiesForEndpoints", callback(func(_ context.Context, a []any) (any, error) {
			return shared.DefaultOutputModalities(asObject(a[0])), nil
		}),
		"describeOptionValueError", callback(func(_ context.Context, a []any) (any, error) {
			return optionalString(shared.DescribeOptionValueError(optionSpec(asObject(a[0])), a[1])), nil
		}),
		"effectiveOutputModalities", callback(func(_ context.Context, a []any) (any, error) {
			return shared.EffectiveOutputModalities(asObject(a[0])), nil
		}),
		"hasChatEndpoint", objectPredicate(shared.HasChatEndpoint), "hasImageEndpoint", objectPredicate(shared.HasImageEndpoint), "hasTextGenerationEndpoint", objectPredicate(shared.HasTextGenerationEndpoint),
		"isClientProfile", predicate(shared.IsClientProfile),
		"materializeOpaqueBlobCompatibilityIdentity", callback(func(_ context.Context, a []any) (any, error) {
			return shared.MaterializeOpaqueBlobIdentity(asObject(a[0]), str(a[1]), str(a[2])), nil
		}),
		"modelSupportsImageOutput", objectPredicate(shared.SupportsImageOutput), "modelSupportsTextChat", objectPredicate(shared.SupportsTextChat), "modelSupportsTextOutput", objectPredicate(shared.SupportsTextOutput),
		"normalizeModelPrefix", callback(func(_ context.Context, a []any) (any, error) {
			p, err := shared.NormalizeModelPrefix(a[0])
			if p == nil {
				return nil, err
			}
			return p.Object(), nil
		}),
		"outputModalityConstraintsForEndpoints", callback(func(_ context.Context, a []any) (any, error) {
			required, forbidden := shared.OutputModalityConstraints(asObject(a[0]))
			return object("required", required, "forbidden", forbidden), nil
		}),
		"parseModelKind", callback(func(_ context.Context, a []any) (any, error) {
			label := "model.kind"
			if len(a) > 1 {
				label = str(a[1])
			}
			k, err := shared.ParseModelKind(a[0], label)
			return string(k), err
		}),
		"reconcileGenerationForEndpoints", callback(func(_ context.Context, a []any) (any, error) {
			v := shared.ReconcileGeneration(asObject(a[0]), asObject(a[1]))
			if v == nil {
				return jsonx.Undefined, nil
			}
			return v, nil
		}),
		"resolveUpstreamOptionsWithSource", callback(resolveOptions),
		"upstreamMetricAxisPriority", object("subscriptionQuota", shared.SubscriptionQuotaPriority, "remainingQuota", shared.RemainingQuotaPriority, "includedBalance", shared.IncludedBalancePriority,
			"entitlement", shared.EntitlementPriority, "activityCost", shared.ActivityCostPriority, "extraUsage", shared.ExtraUsagePriority, "purchasedBalance", shared.PurchasedBalancePriority, "unknown", shared.UnknownPriority),
		"upstreamMetricIdentityKey", callback(func(_ context.Context, a []any) (any, error) {
			o := asObject(a[0])
			return shared.MetricIdentityKey(shared.MetricIdentity{Name: textField(o, "name"), Labels: obj(o, "labels")})
		}),
		"validateOutputModalitiesForEndpoints", callback(func(_ context.Context, a []any) (any, error) {
			return optionalString(shared.ValidateOutputModalities(asObject(a[0]), stringsOf(asArray(a[1])))), nil
		}))
}
func modelBindings() *jsonx.Object {
	return object("endpointsField", callback(func(_ context.Context, a []any) (any, error) {
		return shared.EndpointsField(a[0], str(a[1]), len(a) > 2 && asObject(a[2]).Field("allowEmpty") == true)
	}), "generationField", field(shared.GenerationField), "pricingField", field(shared.PricingField), "opaqueBlobCompatibilityScopeField", field(shared.OpaqueBlobScopeField),
		"nonEmptyStringField", callback(func(_ context.Context, a []any) (any, error) { return shared.NonEmptyStringField(a[0], str(a[1])) }),
		"normalizeDisabledPublicModelIds", callback(func(_ context.Context, a []any) (any, error) {
			return shared.NormalizeDisabledPublicModelIDs(a[0])
		}),
		"parseDisabledPublicModelIdsWire", callback(func(_ context.Context, a []any) (any, error) { return shared.ParseDisabledPublicModelIDsWire(a[0]) }),
		"normalizeProxyFallbackList", callback(func(_ context.Context, a []any) (any, error) {
			entries, err := shared.ParseProxyFallbackList(a[0])
			return proxyList(entries), err
		}),
		"normalizeUpstreamMetricIdentity", callback(func(_ context.Context, a []any) (any, error) {
			i, err := shared.NormalizeMetricIdentity(a[0], a[1])
			return object("name", i.Name, "labels", i.Labels), err
		}))
}

const sharedSource = `
function createLayeredUpstreamRegistry({entryLabel,registryLabel}){
 let version=0,builtins=new Map();
 const overlays=new Map(),listeners=new Set();
 function notify(){version++;for(const listener of [...listeners])listener()}
 function add(list,r){
  US.assertUpstreamKind(r.kind);
  if(list.get(r.kind)===r)return false;
  if(list.has(r.kind))throw new Error(entryLabel+' "'+r.kind+'" is already registered in '+registryLabel);
  list.set(r.kind,r);return true
 }
 function getPluginOwner(k){for(const [id,items] of overlays)if(items.has(k))return id;return null}
 function find(k){const id=getPluginOwner(k);return id===null?builtins.get(k):overlays.get(id).get(k)}
 function list(){
  const all=new Map(builtins);
  for(const overlay of overlays.values())for(const [k,r] of overlay)all.set(k,r);
  return [...all.values()]
 }
 function clearPluginOverlay(id){if(!overlays.delete(id))return false;notify();return true}
 function setPluginOverlay(id,items){
  if(!items.length)return clearPluginOverlay(id);
  const entries=new Map();
  for(const r of items){
   const k=r.kind;US.assertUpstreamKind(k);
   if(entries.has(k))throw new Error('Plugin "'+id+'" registers duplicate '+entryLabel+' "'+k+'"');
   const owner=getPluginOwner(k);
   if(owner!==null&&owner!==id)throw new Error(entryLabel+' "'+k+'" from plugin "'+id+'" conflicts with plugin "'+owner+'"');
   entries.set(k,r)
  }
  const prior=overlays.get(id);
  if(prior?.size===items.length&&[...prior].every(([k,v],i)=>items[i].kind===k&&items[i]===v))return false;
  overlays.set(id,entries);notify();return true
 }
 const registry={find,get(k){const r=find(k);if(!r)throw new Error(entryLabel+' "'+k+'" is not registered in '+registryLabel);return r},
  has:k=>!!find(k),isBuiltin:k=>builtins.has(k),list,kinds:()=>list().map(r=>r.kind),getPluginOwner,setPluginOverlay,clearPluginOverlay};
 return {registry,registerBuiltin(r){if(add(builtins,r))notify()},subscribe(f){listeners.add(f);return ()=>{listeners.delete(f)}},getVersion:()=>version,
  clearPluginOverlaysForTesting(){if(!overlays.size)return false;overlays.clear();notify();return true},
  replaceAllBuiltinsForTesting(items){const next=new Map();for(const r of items)add(next,r);const old=[...builtins.values()];builtins=next;overlays.clear();notify();return old}}
}
function groupUpstreamMetricSamples(samples){
 const groups=new Map();
 for(const sample of samples){
  const {name,labels}=sample,identity={name,labels},key=US.upstreamMetricIdentityKey(identity);
  if(!groups.has(key))groups.set(key,{identity,samples:[]});
  groups.get(key).samples.push(sample)
 }
 return [...groups.values()]
}
function rawDisplay({name,labels}){
 const pairs=Object.entries(labels).map(([k,v])=>k+"="+(typeof v==="string"?JSON.stringify(v):String(v)));
 return {name:name+(pairs.length?"{"+pairs.join(",")+"}":""),labelKey:null,unit:"none",axisPriority:0,windowSeconds:null,emptyValue:null,form:"line",toDisplayValue:v=>v}
}
Object.assign(US,go.shared,{
 MODEL_PREFIX_REGEX:new RegExp(go.shared.MODEL_PREFIX_REGEX),createLayeredUpstreamRegistry,groupUpstreamMetricSamples,
 quotaPercentDisplay:(opts,direction,display)=>({...display,unit:"percent",toDisplayValue:v=>opts.quotaDisplay===direction?v:100-v}),
 resolveUpstreamMetricDisplaySeries:(samples,opts,resolve)=>groupUpstreamMetricSamples(samples).map(s=>({...s,display:resolve(s.identity,opts)??rawDisplay(s.identity)}))
});
const modelHelpers={...go.models,toUpstreamSnapshot:r=>({id:r.id,kind:r.kind,version:r.version,config:r.config,proxyFallbackList:r.proxyFallbackList})};
Object.assign(U,modelHelpers);Object.assign(US,modelHelpers);
`
