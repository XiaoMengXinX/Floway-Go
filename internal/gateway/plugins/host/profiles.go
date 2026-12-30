package host

import (
	"bytes"
	"context"
	"errors"
	"io"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

// jsBlobStore adapts a JavaScript BlobStore with an async get(key) method.
type jsBlobStore struct{ object *jsonx.Object }

func (s jsBlobStore) Get(ctx context.Context, key string) ([]byte, error) {
	return s.get(ctx, key)
}

func (s jsBlobStore) GetRange(ctx context.Context, key string, offset, length int64) ([]byte, error) {
	return s.get(ctx, key, object("offset", offset, "length", length))
}

func (s jsBlobStore) get(ctx context.Context, args ...any) ([]byte, error) {
	value, err := Call(ctx, s.object.Field("get"), s.object, args...)
	if err != nil {
		return nil, err
	}
	if value == nil || value == jsonx.Undefined {
		return nil, nil
	}
	data, ok := value.([]byte)
	if !ok {
		return nil, jsonx.TypeErrorf("File store get must resolve to a Uint8Array or null")
	}
	return data, nil
}

func (s jsBlobStore) GetStream(ctx context.Context, key string) (io.ReadCloser, error) {
	data, err := s.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	if data == nil {
		return nil, errors.New("External lazy-text blob missing: " + key)
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func fileStoreArg(a []any, index int) jsonx.BlobStore {
	if len(a) <= index {
		return nil
	}
	switch value := a[index].(type) {
	case goHandle:
		store, _ := value.value.(jsonx.BlobStore)
		return store
	case *jsonx.Object:
		if value != nil && value.Has("get") {
			return jsBlobStore{value}
		}
	}
	return nil
}

func optionalTextArg(a []any, index int) *string {
	if len(a) <= index {
		return nil
	}
	if text, ok := a[index].(string); ok {
		return &text
	}
	return nil
}

func headerObject(entries []core.ClaudeCodeHeaderEntry) *jsonx.Object {
	result := jsonx.NewObject()
	for _, entry := range entries {
		result.Define(entry.Name, entry.Value)
	}
	return result
}

func profiles() *jsonx.Object {
	return object(
		"constants", object(
			"claudeCliVersion", core.ClaudeCliVersion,
			"fingerprintPrefixChars", core.FingerprintPrefixChars,
			"billingBeta", core.ClaudeCodeBillingBeta,
			"cacheBreakpointCap", core.AnthropicCacheBreakpointCap,
			"headersHaiku", headerObject(core.ClaudeCodeHeadersHaiku),
			"headersSonnetOpus", headerObject(core.ClaudeCodeHeadersSonnetOpus),
			"identityBlock", core.ClaudeCodeIdentityBlock,
			"defaultTemplateBlock", core.ClaudeCodeDefaultTemplateBlock,
			"leanTemplateBlock", core.ClaudeCodeLeanTemplateBlock,
		),
		"parseMetadataUserID", callback(func(_ context.Context, a []any) (any, error) {
			id, ok := core.ParseClaudeCodeUserID(str(a[0]))
			if !ok {
				return nil, nil
			}
			return object("deviceId", id.DeviceID, "accountUuid", id.AccountUUID, "sessionId", id.SessionID, "isNewFormat", id.IsNewFormat), nil
		}),
		"check", callback(func(_ context.Context, a []any) (any, error) {
			return core.IsClaudeCodeRequest(headers(a[0]), asObject(a[1]), str(a[2]))
		}),
		"shape", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			input := asObject(a[0])
			opts := core.ClaudeCodeProfileInput{
				Headers: headers(input.Field("headers")), Model: obj(input, "model"), Payload: obj(input, "payload"), UpstreamID: textField(input, "upstreamId"),
				AnthropicBeta: stringsOf(array(input, "anthropicBeta")), CountTokens: input.Field("countTokens") == true,
				FileStore: fileStoreArg([]any{input.Field("fileStore")}, 0),
			}
			r, err := core.ShapeClaudeCodeRequest(ctx, opts)
			if err != nil {
				return nil, err
			}
			return object("payload", r.Payload, "headers", headerArray(r.Headers), "shaped", r.Shaped), nil
		}),
		"backfill", callback(func(_ context.Context, a []any) (any, error) {
			return core.BackfillRequiredFields(asObject(a[0]), asObject(a[1])), nil
		}),
		"billingBlock", callback(func(_ context.Context, a []any) (any, error) {
			return core.BuildBillingBlock(str(a[0]), str(a[1])), nil
		}),
		"reshapedHeaders", callback(func(_ context.Context, a []any) (any, error) {
			options := asObject(a[1])
			headers := core.BuildClaudeCodeReshapedHeaders(str(a[0]), core.ClaudeCodeReshapedHeadersOptions{
				AnthropicBeta:           stringsOf(array(options, "anthropicBeta")),
				StripBillingAttribution: options.Field("stripBillingAttribution") == true,
				SessionID:               textField(options, "sessionId"),
			})
			return headerArray(headers), nil
		}),
		"fingerprint", callback(func(_ context.Context, a []any) (any, error) {
			return core.ComputeCcVersionFingerprint(str(a[0]), asObject(a[1]), optionalTextArg(a, 2))
		}),
		"extractFirstUserText", callback(func(_ context.Context, a []any) (any, error) {
			return core.ExtractFirstUserText(asObject(a[0])), nil
		}),
		"needsPrefix", callback(func(_ context.Context, a []any) (any, error) {
			return core.FirstUserFingerprintNeedsPrefix(a[0]), nil
		}),
		"hoist", callback(func(_ context.Context, a []any) (any, error) {
			return core.HoistUserSystemToMessages(asObject(a[0])), nil
		}),
		"injectBilling", callback(func(_ context.Context, a []any) (any, error) {
			return core.InjectBillingBlock(asObject(a[0]), optionalTextArg(a, 1))
		}),
		"injectDefaultTemplate", callback(func(_ context.Context, a []any) (any, error) {
			return core.InjectDefaultTemplate(asObject(a[0]), str(a[1]))
		}),
		"isLean", callback(func(_ context.Context, a []any) (any, error) {
			return core.IsLeanPromptModel(str(a[0])), nil
		}),
		"synthesize", callback(func(_ context.Context, a []any) (any, error) {
			return core.SynthesizeMetadataUserID(asObject(a[0]), str(a[1]), optionalTextArg(a, 2))
		}),
		"trim", callback(func(_ context.Context, a []any) (any, error) {
			protected := map[int]bool{}
			for _, value := range asArray(a[1]).All() {
				if index, ok := jsonx.ReadSafeInteger(value); ok {
					protected[int(index)] = true
				}
			}
			return core.TrimCallerCacheBreakpoints(asObject(a[0]), protected), nil
		}),
		"apply", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			return core.ApplyClaudeCodeMimicry(ctx, asObject(a[0]), asObject(a[1]), str(a[2]), fileStoreArg(a, 3))
		}),
	)
}

// Headers are converted to plain pairs so that secret values fail before the
// profile logic sees them.
const profileSource = `
(() => {
const P=modules["@floway-dev/pipeline"];
const C=go.profiles.constants;
const ALLOWED_PASSTHROUGH_HEADER_NAMES=["accept","accept-encoding","accept-language","anthropic-dangerous-direct-browser-access","anthropic-version","content-type","sec-fetch-mode","user-agent","x-app","x-claude-code-session-id","x-client-request-id"];
const ALLOWED_STAINLESS_HEADER_RE=/^x-stainless-(?:retry-count|timeout|lang|package-version|os|arch|runtime|runtime-version|helper-method)$/;
const CLAUDE_CODE_INBOUND_HEADER_ALLOWLIST=[...ALLOWED_PASSTHROUGH_HEADER_NAMES,ALLOWED_STAINLESS_HEADER_RE];
const ANTHROPIC_CACHE_BREAKPOINT_CAP=C.cacheBreakpointCap;
const CLAUDE_CLI_VERSION=C.claudeCliVersion;
const CLAUDE_CODE_BILLING_BETA=C.billingBeta;
const CLAUDE_CODE_HEADERS_HAIKU=C.headersHaiku;
const CLAUDE_CODE_HEADERS_SONNET_OPUS=C.headersSonnetOpus;
const DEFAULT_TEMPLATE_BLOCK=C.defaultTemplateBlock;
const IDENTITY_BLOCK=C.identityBlock;
const LEAN_TEMPLATE_BLOCK=C.leanTemplateBlock;
for(const name of ["backfill","synthesize","hoist","injectBilling","injectDefaultTemplate","trim"])go.profiles[name].retain=true;

function parseMetadataUserID(raw){
 return go.profiles.parseMetadataUserID(raw)
}

function isClaudeCodeShapedRequest(input){
 const headers=P.headersToPlainEntries(input.headers);
 return go.profiles.check(headers,input.body,input.upstreamModelId)
}

async function shapeClaudeCodeRequest(input){
 const headers=P.headersToPlainEntries(input.headers);
 const result=await go.profiles.shape({...input,headers});
 if(result.shaped||input.countTokens)result.payload=input.payload;
 if(result.shaped)result.headers=input.headers;
 return result
}

function backfillRequiredFields(payload,model){
 return go.profiles.backfill(payload,model)
}

function buildBillingBlock(version,fingerprint){
 return go.profiles.billingBlock(version,fingerprint)
}

function buildClaudeCodeReshapedHeaders(modelId,options={}){
 return go.profiles.reshapedHeaders(modelId,options)
}

function computeCcVersionFingerprint(version,body,firstUserTextOverride){
 return go.profiles.fingerprint(version,body,firstUserTextOverride)
}

function extractFirstUserText(body){
 return go.profiles.extractFirstUserText(body)
}

function firstUserFingerprintNeedsPrefix(text){
 return go.profiles.needsPrefix(text)
}

function hoistUserSystemToMessages(payload){
 return go.profiles.hoist(payload)
}

function injectBillingBlock(payload,firstUserFingerprintText){
 return go.profiles.injectBilling(payload,firstUserFingerprintText)
}

function injectIdentityBlock(payload){
 if(!Array.isArray(payload.system))throw new Error("inject-identity-block: expected system to be an array (inject-billing-block must run first)");
 return {...payload,system:[...payload.system,IDENTITY_BLOCK]}
}

function injectDefaultTemplate(payload,modelId=""){
 const result=go.profiles.injectDefaultTemplate(payload,modelId);
 const selected=pickDefaultTemplateBlock(modelId);
 const system=result.system;
 if(Array.isArray(system)&&system.length){
  const last=system[system.length-1];
  if(last&&typeof last==="object"&&last.text===selected.text){
   if(!(last.cache_control&&last.cache_control.ttl==="1h"))system[system.length-1]=selected
  }
 }
 return result
}

function isLeanPromptModel(modelId){
 return go.profiles.isLean(modelId)
}

function pickClaudeCodeHeaders(modelId){
 return modelId.includes("haiku")?CLAUDE_CODE_HEADERS_HAIKU:CLAUDE_CODE_HEADERS_SONNET_OPUS
}

function pickDefaultTemplateBlock(modelId){
 return isLeanPromptModel(modelId)?LEAN_TEMPLATE_BLOCK:DEFAULT_TEMPLATE_BLOCK
}

function synthesizeMetadataUserId(payload,upstreamId,firstUserSessionText){
 return go.profiles.synthesize(payload,upstreamId,firstUserSessionText)
}

function trimCallerCacheBreakpoints(payload,protectedSystemIndices){
 return go.profiles.trim(payload,[...protectedSystemIndices])
}

async function applyClaudeCodeMimicry(payload,model,upstreamId,fileStore){
 return go.profiles.apply(payload,model,upstreamId,fileStore)
}

Object.assign(modules["@floway-dev/upstream/client-profiles"],{
 ALLOWED_PASSTHROUGH_HEADER_NAMES,ALLOWED_STAINLESS_HEADER_RE,
 ANTHROPIC_CACHE_BREAKPOINT_CAP,CLAUDE_CLI_VERSION,CLAUDE_CODE_BILLING_BETA,
 CLAUDE_CODE_HEADERS_HAIKU,CLAUDE_CODE_HEADERS_SONNET_OPUS,CLAUDE_CODE_INBOUND_HEADER_ALLOWLIST,
 DEFAULT_TEMPLATE_BLOCK,FINGERPRINT_PREFIX_CHARS:C.fingerprintPrefixChars,IDENTITY_BLOCK,LEAN_TEMPLATE_BLOCK,
 applyClaudeCodeMimicry,backfillRequiredFields,buildBillingBlock,buildClaudeCodeReshapedHeaders,
 computeCcVersionFingerprint,extractFirstUserText,firstUserFingerprintNeedsPrefix,
 hoistUserSystemToMessages,injectBillingBlock,injectDefaultTemplate,injectIdentityBlock,
 isClaudeCodeShapedRequest,isLeanPromptModel,parseMetadataUserID,pickClaudeCodeHeaders,
 pickDefaultTemplateBlock,shapeClaudeCodeRequest,synthesizeMetadataUserId,trimCallerCacheBreakpoints
});
})();
`
