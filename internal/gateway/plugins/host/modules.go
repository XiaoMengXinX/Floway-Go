package host

import (
	"context"
	"runtime"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/shared"
	gw "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/anthropicmessages"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	gem "github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols/geminigeneratecontent"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	upstream "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

var serverModules = func() *Modules {
	m := &Modules{namespaces: map[string]*Namespace{}}
	for _, name := range shared.HostServerModuleSpecifiers {
		m.namespaces[name] = &Namespace{name: name}
	}
	return m
}()

var ServerImport = CreateHostImport(serverModules)

func schemaKeys(schema zodx.ObjectType) []string {
	keys := make([]string, 0, len(schema.Fields()))
	for _, field := range schema.Fields() {
		keys = append(keys, field.Name)
	}
	return keys
}

func bindings(origin time.Time) *jsonx.Object {
	// Only synchronous bindings access this map, under the realm lock.
	timers := make(map[int]*time.Timer)
	return object(
		"now", callback(func(context.Context, []any) (any, error) {
			return float64(time.Since(origin)) / float64(time.Millisecond), nil
		}),
		"os", runtime.GOOS, "arch", runtime.GOARCH, "cpus", runtime.NumCPU(),
		"webp", platform.WebPQuality, "profiles", profiles(),
		"wasm", object("describe", callback(describeWasm), "instantiate", callback(instantiateWasm)),
		"language", languageBindings(),
		"deps", platformDependencies(),
		"dialer", callback(dialer), "transport", asyncCallback(socketTransport),
		"crypto", webCrypto(),
		"events", eventBindings(),
		"responses", responseBindings(), "repoHelpers", repoHelpers(),
		"trips", translators(),
		"gateway", gatewayBindings(),
		"auth", asyncCallback(authenticate),
		"translate", translations(),
		"protocols", protocolBindings(),
		"responseCountKeys", openairesponses.InputTokenFields(),
		"messageCountKeys", anthropicmessages.CountTokenFields(),
		"skipThoughtSignature", gem.SkipThoughtSignatureValidator,
		"json", jsonBindings(),
		"pricing", pricingBindings(),
		"platform", platformBindings(),
		"console", callback(consoleLog),
		"hostScope", callback(newHostScope),
		"metadataRegistry", metadataRegistryBindings(),
		"contracts", pluginContractBindings(), "up", upstreamBindings(),
		"services", serviceBindings(),
		"shared", sharedBindings(), "models", modelBindings(),
		"graph", graphBindings(),
		"web", webBindings(),
		"repo", repoBindings(),
		"location", callback(func(context.Context, []any) (any, error) { return gw.GetRuntimeLocation(), nil }),
		"names", shared.HostServerModuleSpecifiers,
		"startTimer", callback(func(ctx context.Context, a []any) (any, error) {
			active := ctx.(*callbackContext)
			id := active.realm.next()
			ms, _ := jsonx.ReadFinite(a[0])
			fire := a[1].(*Function)
			parent := context.WithoutCancel(active.Context)
			timers[id] = time.AfterFunc(time.Duration(ms*float64(time.Millisecond)), func() {
				_, _ = CallSync(parent, fire, jsonx.Undefined, id)
			})
			return id, nil
		}),
		"resetTimer", callback(func(_ context.Context, a []any) (any, error) {
			ms, _ := jsonx.ReadFinite(a[1])
			timers[integer(a[0])].Reset(time.Duration(ms * float64(time.Millisecond)))
			return nil, nil
		}),
		"stopTimer", callback(func(_ context.Context, a []any) (any, error) {
			id := integer(a[0])
			timers[id].Stop()
			delete(timers, id)
			return nil, nil
		}),
		"parse", callback(func(_ context.Context, a []any) (any, error) { return jsonx.Parse(str(a[0])) }),
		"partial", callback(func(_ context.Context, a []any) (any, error) { return jsonx.ParsePartial(str(a[0])) }),
		"raw", callback(func(_ context.Context, a []any) (any, error) { return jsonx.RawNumber(str(a[0])) }),
		"endpointKeys", schemaKeys(cp.ModelEndpointsSchema), "limitKeys", schemaKeys(cp.LimitsSchema), "hueDegrees", upstream.UpstreamHueDegrees)
}

const modulesSource = schemaSource + `
Object.assign(cp,{defineUpstreamControlPlaneRegistration:()=>x=>x,
 isRecord:x=>typeof x==="object"&&x!==null&&!Array.isArray(x),
 hasSecret:x=>typeof x==="string"&&x.length>0,
 cloneValue:x=>cloneGraph(x,hostDatePrototype),
 upstreamErrorMessage:e=>e instanceof Error?e.message:String(e)
});
Object.assign(modules.zod,bundlez);
` + honoSource + controlRoutesSource + pluginStorageSource + pluginContractsSource + graphSource + scopeSource + hostScopeSource + upstreamSource + sharedSource + serviceSource + librarySource + protocolSource + eventSource + translationSource + gatewaySource + authSource + dependencySource + httpSource + cryptoSource + profileSource + responseSource + repoSource + `
// JS callbacks bound through the variadic Go bridge inherit their export name.
const signatures={
  0:["getExternalResourceFetcher","getFetch","getFileStore","getHttpContentDecoders","getHttpContentEncoders","getImageCacheStore","getSocketDial","getWebSocketFetch","createGunzipTransform","createGzipTransform","webSocketUpgradeResolver","generateServerSecret","createGeminiGenerateContentCandidateCompletion","getRuntimeKind","getRepo","doneFrame","createOpenAIChatCompletionsEventAccumulator","buildPromptTooLongBody"],
  2:["canonicalizeOpenAIResponsesPayload","describeOptionValueError","endpointsField","generationField","nonEmptyStringField","normalizeUpstreamMetricIdentity","opaqueBlobCompatibilityScopeField","pricingField","reconcileGenerationForEndpoints","resolveUpstreamOptionsWithSource","validateOutputModalitiesForEndpoints","compareOpenAIResponsesItemsByFreshness","deriveServerSecretSubkey","overviewBucketId","overviewBucketKey","scopedOpenAIResponsesKey","openaiResponsesStateCutoff","routeOpenAIImagesGenerationsViaGeminiGenerateContent","openAIImagesResultToProtocolFrames","serializeOpenAIImagesEditsJsonPayload","serializeOpenAIImagesEditsRequest","createAnthropicMessagesUsage","mergeAnthropicMessagesUsageSnapshot","mergeGeminiGenerateContentLogprobsResult","priceRequest","getEnvOptional","fitWithin","timingSafeEqual","addDecimalStrings","divideDecimalString","multiplyDecimalStrings",
     "requireFiniteJsonNumber","requireNonNegativeSafeJsonInteger","requireSafeJsonInteger","parseJsonNumber",
     "parseDecisionRequest","decisionRequestIncompatibility","parseDecisionResponse","renderDecisionResponse",
     "parseRerankRequest","rerankRequestIncompatibility","parseRerankResponse","resolveEffectiveOptions",
     "modelsField","validateUpstreamPath","negotiateContentEncoding","splitInclusiveOutputTokens"],
  3:["materializeOpaqueBlobCompatibilityIdentity","routeCanonicalImageViaOpenAIImagesGenerations","routeOpenAIImagesEditsViaGeminiGenerateContent","serializeDecisionRequest","serializeRerankRequest","sliceEndOutsideSurrogatePair"],
  4:["renderRerankResponse","routeCanonicalImageViaOpenAIImagesEdits"]
};
for(const ns of Object.values(modules))for(const [name,fn] of Object.entries(ns)){
 if(ns===modules.zod||ns===modules["@floway-dev/translate"]||typeof fn!=="function"||fn.name!==""&&fn.name!=="fn")continue;
 Object.defineProperty(fn,"name",{value:name,configurable:true});
 if(!fn.length&&!["concatTextValues","concatBytes"].includes(name)&&!name.endsWith("EventAccumulator")){
  const entry=Object.entries(signatures).find(([,keys])=>keys.includes(name));
  Object.defineProperty(fn,"length",{value:entry?+entry[0]:1,configurable:true})
 }
}
for(const name of Object.keys(modules))modules[name]=freeze(Object.fromEntries(Object.entries(modules[name]).sort(([a],[b])=>a<b?-1:a>b?1:0)));
Object.freeze(modules);
`
