package host

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

// Schema exposes the plugin's original parser as a field of a Go Zod object.
type Schema struct{ *Reference }

// Zod decides whether a missing member is valid, including through wrappers.
func (s *Schema) Optional() bool { return true }

func (s *Schema) RunMissing(ctx context.Context) (zodx.Result, error) {
	return s.validate(ctx, jsonx.Undefined, false)
}

func (s *Schema) Run(ctx context.Context, input any) (zodx.Result, error) {
	return s.validate(ctx, input, true)
}

func (s *Schema) validate(ctx context.Context, input any, present bool) (zodx.Result, error) {
	v, err := s.realm.run(ctx, "schema", s.Reference, input, present)
	if err != nil {
		return zodx.Result{}, err
	}
	obj := v.(*jsonx.Object)
	result := zodx.Result{Value: obj.Field("value")}
	issues, _ := obj.Array("issues")
	for _, issue := range issues.All() {
		i := issue.(*jsonx.Object)
		result.Issues = append(result.Issues, zodx.NewIssue(i, i.Field("code") == "custom"))
	}
	return result, nil
}

const schemaSource = `
const z=bundlez.z;
// Object parsing preserves the distinction between omitted and explicit undefined.
const fieldSchemas=new WeakMap();
async function validateField(schema,value,present){
 let parser=fieldSchemas.get(schema);
 if(!parser){parser=z.object({field:schema});fieldSchemas.set(schema,parser)}
 const result=await parser.safeParseAsync(present?{field:value}:{});
 if(result.success)return {value:result.data.field,issues:[]};
 return {value,issues:result.error.issues.map(issue=>({...issue,path:issue.path.slice(1)}))}
}
// Public control-plane schemas support Zod composition and introspection.
const modules=Object.fromEntries(go.names.map(s=>[s,{}]));
const cp=modules["@floway-dev/upstream-control-plane"];
{
 const convert=fn=>(v,ctx)=>{
  try{return fn(v)}catch(e){ctx.addIssue({code:"custom",message:e.message});return z.NEVER}
 };
 const optionalFields=(keys,schema)=>Object.fromEntries(keys.map(k=>[k,schema.exactOptional()]));
 cp.upstreamHueSchema=z.number().int().min(0).max(go.hueDegrees-1);
 cp.limitsSchema=z.object(optionalFields(go.limitKeys,z.number()));
 cp.modelEndpointsSchema=z.object(optionalFields(go.endpointKeys,z.object({})));
 cp.proxyFallbackListSchema=z.array(z.object({id:z.string().min(1),colos:z.array(z.string().min(1)).nonempty().exactOptional()}));
 const form=z.enum(["unprefixed","prefixed"]);
 cp.modelPrefixSchema=z.object({
  prefix:z.string().max(go.shared.MODEL_PREFIX_MAX_LENGTH).regex(new RegExp(go.shared.MODEL_PREFIX_REGEX),"must end with / and use letters, digits, dot, dash, underscore, or slash"),
  addressable:z.array(form).nonempty(),listed:z.array(form)
 }).nullable();
 cp.optionOverridesSchema=z.unknown().refine(v=>v!==undefined).transform(convert(go.up.wire));
 cp.disabledPublicModelIdsSchema=z.array(z.string()).transform(convert(go.models.normalizeDisabledPublicModelIds));
 const unique=schema=>z.array(schema).nonempty().transform(items=>[...new Set(items)]);
 const effort=z.object({supported:unique(z.string().min(1)),default:z.string().min(1)}).superRefine((v,ctx)=>{
  if(v.supported.some(s=>s.toLowerCase()==="none"))ctx.addIssue({code:"custom",path:[],message:'effort.supported must not include "none"; declare reasoning.can_disable'});
  if(!v.supported.includes(v.default))ctx.addIssue({code:"custom",path:[],message:"effort.default must appear in effort.supported"})
 });
 const budget=z.object(optionalFields(["min","max"],z.number().int().nonnegative()))
  .refine(v=>v.min===undefined||v.max===undefined||v.max>=v.min,"budget_tokens.max must be >= budget_tokens.min");
 const reasoning=z.object({
  effort:effort.exactOptional(),budget_tokens:budget.exactOptional(),
  adaptive:z.literal(true).exactOptional(),can_disable:z.literal(true).exactOptional()
 }).refine(v=>v.effort||v.budget_tokens||v.adaptive,"reasoning must have at least one of effort, budget_tokens, adaptive");
 cp.generationSchema=z.object({
  modalities:z.object({input:unique(z.enum(["text","image","audio"])),output:unique(z.enum(["text","image"]))}).exactOptional(),
  image_detail_original:z.boolean().exactOptional(),reasoning:reasoning.exactOptional()
 });
 const price=z.string().transform(convert(v=>go.pricing.parseNonNegativeDecimalString(v,"price")));
 const pricing=z.strictObject({entries:z.array(z.strictObject({
  selector:z.record(z.string(),z.unknown()).exactOptional(),
  rates:z.strictObject(optionalFields(["input_tokens","output_tokens","input_cache_read_tokens","input_cache_write_tokens",
   "input_cache_write_1h_tokens","input_image_tokens","output_image_tokens","input_audio_tokens","input_audio_seconds","rerank_searches"],price))
 })).nonempty()});
 const target=paths=>z.strictObject({protocol:z.enum(Object.keys(paths)),path:z.string().exactOptional()});
 cp.upstreamModelSchema=z.object({
  upstreamModelId:z.string().min(1),publicModelId:z.string().exactOptional(),kind:z.enum(go.shared.MODEL_KINDS).exactOptional(),
  endpoints:cp.modelEndpointsSchema,rerankTarget:target(go.protocols.rerank.DEFAULT_RERANK_PATHS).exactOptional(),
  decisionTarget:target(go.protocols.decision.DEFAULT_DECISION_PATHS).exactOptional(),display_name:z.string().exactOptional(),
  pricing:pricing.exactOptional(),optionOverrides:cp.optionOverridesSchema.exactOptional(),limits:cp.limitsSchema.exactOptional(),
  generation:cp.generationSchema.exactOptional(),opaqueBlobCompatibilityScope:z.strictObject({bindToUpstream:z.boolean(),key:z.string().min(1).exactOptional()}).exactOptional()
 }).superRefine((model,ctx)=>{
  const issue=(field,message)=>ctx.addIssue({code:"custom",path:[field],message});
  if(model.generation&&model.kind!==undefined&&model.kind!=="generation")issue("generation","generation metadata only allowed when kind === 'generation'");
  const output=model.generation?.modalities?.output;
  if(output){
   const problem=go.shared.validateOutputModalitiesForEndpoints(model.endpoints,output);
   if(problem)ctx.addIssue({code:"custom",message:problem==="missing-image-output"?"OpenAI image endpoints require 'image' output modality":"OpenAI image-only endpoints cannot declare 'text' output modality",path:["generation","modalities","output"]})
  }
  const kind=go.up.kind(model.endpoints);
  if(kind==="rerank"&&!model.rerankTarget)issue("rerankTarget","rerankTarget is required when endpoints select rerank");
  if(kind!=="rerank"&&model.rerankTarget)issue("rerankTarget","rerankTarget is only allowed when endpoints select rerank");
  if(kind!=="decision"&&model.decisionTarget)issue("decisionTarget","decisionTarget is only allowed when endpoints select decision")
 });
}
cp.upstreamRecordEnvelope=z.looseObject({
 id:z.string(),kind:z.string(),config:z.unknown(),state:z.unknown(),proxy_fallback_list:cp.proxyFallbackListSchema.exactOptional()
});
cp.recordOnlyBody=z.object({record:cp.upstreamRecordEnvelope});
cp.oauthAuthorizeUrlBody=cp.recordOnlyBody.extend({challenge:z.string().min(1),state:z.string().min(1)});
`
