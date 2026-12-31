package host

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/custom"
)

func CustomMetadataRegistration(entry *Reference) *custom.MetadataRegistration {
	registration := &custom.MetadataRegistration{Resolve: func(ctx context.Context) (custom.MetadataEnricher, error) {
		fn, err := entry.realm.run(ctx, "resolveCustomMetadata", entry)
		if err != nil {
			return nil, err
		}
		return func(ctx context.Context, entries *jsonx.Array, info *jsonx.Object) (any, error) {
			info.Set("signal", signalBinding(ctx))
			return entry.realm.run(ctx, "customMetadata", fn, entries, info)
		}, nil
	}}
	retain(registration, entry)
	return registration
}

// The Go model refresh and the JS registry own the same overlay. Retain the
// registered JS entry so find() preserves both entry and callback identity.
func metadataRegistryBindings() *jsonx.Object {
	registry := core.GetUpstreamContributionRegistry[*custom.MetadataRegistration]("customModelMetadata")
	return object(
		"find", callback(func(ctx context.Context, args []any) (any, error) {
			entry, ok := registry.Find(str(args[0]))
			if ok {
				if ref := retainedRef(entry.Value); ref != nil && ref.realm == ctx.(*callbackContext).realm {
					return ref, nil
				}
			}
			return jsonx.Undefined, nil
		}),
		"count", callback(func(_ context.Context, args []any) (any, error) { return registry.PluginEntryCount(str(args[0])), nil }),
		"set", callback(func(_ context.Context, args []any) (any, error) {
			items := asArray(args[1])
			entries := make([]core.ContributionEntry[*custom.MetadataRegistration], items.Len())
			for i, item := range items.All() {
				pair := asArray(item)
				entries[i] = core.ContributionEntry[*custom.MetadataRegistration]{ID: str(pair.At(0)), Value: CustomMetadataRegistration(pair.At(1).(*Reference))}
			}
			return registry.SetPluginOverlay(str(args[0]), entries, nil)
		}),
		"clear", callback(func(_ context.Context, args []any) (any, error) {
			return registry.ClearPluginOverlay(str(args[0])), nil
		}),
		"reset", callback(func(_ context.Context, _ []any) (any, error) { registry.ResetForTesting(); return jsonx.Undefined, nil }),
	)
}

const customMetadataActions = `
 bindMetadata(c){
  const {registerCustomModelMetadata:register,pluginId,kv,files}=c;
  c.registerCustomModelMetadata=enricher=>register(typeof enricher==="function"
    ? new StageRef({pluginId,id:pluginId,value:{enricher,storage:{kv,files}}})
    : undefined)
 },
 resolveCustomMetadata({value}){
  if(value==null)throw new TypeError("Cannot read properties of "+value+" (reading 'enricher')");
  const {enricher,storage}=value;
  return pack((entries,{signal,...info})=>{
   if(storage==null)throw new TypeError("Cannot read properties of "+storage+" (reading 'kv')");
   const ctx={...info,kv:storage.kv,files:storage.files,signal:watchSignal(signal)};
   if(typeof enricher!=="function")throw new TypeError("enricher is not a function");
   return enricher(entries,ctx)
  })
 },
 customMetadata:async(fn,entries,ctx)=>pack(await fn(entries,ctx),new Set(),false,true),
`
