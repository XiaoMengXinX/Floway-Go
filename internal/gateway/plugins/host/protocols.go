package host

import (
	"context"
	"iter"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	am "github.com/XiaoMengXinX/Floway-Go/internal/protocols/anthropicmessages"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/decision"
	ge "github.com/XiaoMengXinX/Floway-Go/internal/protocols/geminigeneratecontent"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaialphasearch"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiaudio"
	cc "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaichatcompletions"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaicompletions"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiimages"
	responses "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/rerank"
)

func protocolPaths[P ~string](names []P, paths map[P]string) *jsonx.Object {
	o := jsonx.NewObject()
	for _, name := range names {
		o.Set(string(name), paths[name])
	}
	return o
}
func unary[T any](fn func(string) T) callback {
	return func(_ context.Context, a []any) (any, error) { return fn(str(a[0])), nil }
}
func objectPredicate(fn func(*jsonx.Object) bool) callback {
	return predicate(func(v any) bool { return fn(asObject(v)) })
}
func predicate(fn func(any) bool) callback {
	return func(_ context.Context, a []any) (any, error) { return fn(a[0]), nil }
}
func canonicalResponse(_ context.Context, a []any) (any, error) {
	value := a[0]
	if len(a) > 1 && asObject(a[1]).Field("allowOmittedInput") == true {
		if o := asObject(value); o != nil && (o.Field("input") == nil || o.Field("input") == jsonx.Undefined) {
			copy := o.ShallowCopy()
			copy.Set("input", jsonx.NewArray())
			value = copy
		}
	}
	model, payload, err := responses.CanonicalizePayload(value)
	if err == nil {
		return object("model", model, "payload", payload), nil
	}
	e := err.(*responses.PayloadError)
	o := object("message", e.Message)
	if e.Param != "" {
		o.Set("param", e.Param)
	}
	if e.Code != "" {
		o.Set("code", e.Code)
	}
	return object("error", o), nil
}

// iteratorBridge pulls one JS item per Go request and returns the iterator
// on early exit. toIterator observes the original return promise in JS.
func iteratorBridge[T any](ctx context.Context, it *jsonx.Object, decode func(any) T) iter.Seq2[T, error] {
	return func(yield func(T, error) bool) {
		for {
			next, err := method(ctx, it, "next")
			if err != nil {
				var zero T
				yield(zero, err)
				return
			}
			o := asObject(next)
			if o.Field("done") == true {
				return
			}
			if !yield(decode(o.Field("value")), nil) {
				_, _ = method(ctx, it, "close")
				return
			}
		}
	}
}
func outputIterator[T any](seq iter.Seq2[T, error], encode func(T) any) *jsonx.Object {
	next, stop := iter.Pull2(seq)
	return object("next", asyncCallback(func(context.Context, []any) (any, error) {
		v, err, ok := next()
		if err != nil {
			stop()
			return nil, err
		}
		if !ok {
			return object("done", true), nil
		}
		return object("value", encode(v), "done", false), nil
	}), "close", asyncCallback(func(context.Context, []any) (any, error) { stop(); return jsonx.Undefined, nil }))
}
func protocolBindings() *jsonx.Object {
	return object(
		"common", object(
			"FAST_SERVICE_TIER", common.FastServiceTier,
			"isBase64ImageDataUrl", callback(func(_ context.Context, a []any) (any, error) {
				return common.IsBase64ImageDataURL(a[0])
			}),
			"isImageMediaType", unary(common.IsImageMediaType),
			"isMultipartFormDataMediaType", unary(common.IsMultipartFormDataMediaType),
			"isTextualMediaType", unary(common.IsTextualMediaType),
			"isXmlMediaType", unary(common.IsXMLMediaType),
			"isOpenAIUsageOnlyEventShape", predicate(common.IsOpenAIUsageOnlyEventShape),
			"googleRpcHttpStatusCode", callback(func(_ context.Context, a []any) (any, error) { return common.GoogleRPCHTTPStatusCode(a[0]), nil }),
			"googleRpcStatusForHttpStatus", callback(func(_ context.Context, a []any) (any, error) {
				if name, ok := common.GoogleRPCStatusForHTTPStatus(integer(a[0])); ok {
					return name, nil
				}
				return jsonx.Undefined, nil
			}),
			"openaiErrorPayloadMessage", callback(func(_ context.Context, a []any) (any, error) {
				if m, ok := common.OpenAIErrorPayloadMessage(a[0]); ok {
					return m, nil
				}
				return jsonx.Undefined, nil
			}),
			"parseMediaType", callback(func(_ context.Context, a []any) (any, error) {
				m, ok := common.ParseMediaType(str(a[0]))
				if !ok {
					return nil, nil
				}
				return object("essence", m.Essence, "type", m.Type, "subtype", m.Subtype), nil
			}),
			"splitInclusiveOutputTokens", callback(func(_ context.Context, a []any) (any, error) {
				v, err := common.SplitInclusiveOutputTokens(a[0], a[1])
				return object("output", v.Output, "reasoning", v.Reasoning), err
			}),
			"mediaTypeEssence", unary(common.MediaTypeEssence), "isEventStreamMediaType", unary(common.IsEventStreamMediaType), "isJsonMediaType", unary(common.IsJSONMediaType),
			"isFastServiceTier", unary(common.IsFastServiceTier), "isOpenAIErrorBody", predicate(common.IsOpenAIErrorBody),
			"parseBase64ImageDataUrl", callback(func(_ context.Context, a []any) (any, error) {
				image, ok := common.ParseBase64ImageDataURL(str(a[0]))
				if !ok {
					return nil, nil
				}
				return object("mimeType", image.MimeType, "base64", image.Base64), nil
			}),
			"splitInclusiveInputTokens", callback(func(_ context.Context, a []any) (any, error) {
				v, err := common.SplitInclusiveInputTokens(a[0], a[1], a[2])
				return object("input", v.Input, "cacheRead", v.CacheRead, "cacheWrite", v.CacheWrite), err
			}),
			"serializeSseFrame", callback(func(_ context.Context, a []any) (any, error) {
				f := asObject(a[0])
				return (common.SSEFrame{Type: common.SSEFrameType(str(f.Field("type"))), Event: f.Field("event"), Data: str(f.Field("data"))}).Serialize()
			}),
			"parseSSEStream", callback(func(ctx context.Context, a []any) (any, error) {
				chunks := iteratorBridge(ctx, asObject(a[0]), func(v any) []byte { return v.([]byte) })
				return outputIterator(common.DecodeSSEFrames(chunks), func(f common.SSEFrame) any {
					o := object("type", string(f.Type))
					o.Set("event", f.Event)
					o.Set("data", f.Data)
					return o
				}), nil
			})),
		"decision", object("DEFAULT_DECISION_PATHS", protocolPaths(decision.Protocols, decision.DefaultPaths)),
		"rerank", object("DEFAULT_RERANK_PATHS", protocolPaths(rerank.Protocols, rerank.DefaultPaths)),
		"anthropic-messages", object(
			"ANTHROPIC_MESSAGES_MISSING_TERMINAL_MESSAGE", am.MissingTerminalMessage,
			"isAnthropicMessagesErrorEvent", predicate(am.IsErrorBody),
			"createAnthropicMessagesUsage", callback(func(_ context.Context, a []any) (any, error) { return am.NewUsage(a[0], a[1]), nil }),
			"toAnthropicMessagesUsageDelta", callback(func(_ context.Context, a []any) (any, error) { return am.UsageDelta(asObject(a[0])), nil }),
			"toAnthropicMessagesUsageDeltaEx", callback(func(_ context.Context, a []any) (any, error) { return am.UsageDeltaEx(asObject(a[0])), nil }),
			"anthropicMessagesUsageSnapshot", callback(func(_ context.Context, a []any) (any, error) { return am.NewUsageSnapshot(asObject(a[0])) }),
			"mergeAnthropicMessagesUsageSnapshot", callback(func(_ context.Context, a []any) (any, error) {
				return am.MergeUsageSnapshot(asObject(a[0]), asObject(a[1]))
			}),
			"splitAnthropicMessagesCacheCreationTokens", callback(func(_ context.Context, a []any) (any, error) {
				v, err := am.SplitCacheCreationTokens(asObject(a[0]))
				return object("cacheWrite", v.FiveMinutes, "cacheWrite1h", v.OneHour), err
			}),
			"PROMPT_TOO_LONG_MESSAGE", am.PromptTooLongMessage, "ANTHROPIC_MESSAGES_FALLBACK_MAX_TOKENS", am.FallbackMaxTokens,
			"ANTHROPIC_MESSAGES_WEB_SEARCH_ERROR_CODES", am.WebSearchErrorCodes, "parseAnthropicBetaHeader", unary(am.ParseBetaHeader),
			"buildPromptTooLongBody", callback(func(context.Context, []any) (any, error) { return am.PromptTooLongBody(), nil }),
			"generateAnthropicId", unary(func(s string) string { return am.GenerateID(am.IDPrefix(s)) })),
		"openai-chat-completions", object(
			"isOpenAIChatCompletionsErrorEvent", predicate(cc.IsErrorEvent), "isOpenAIChatCompletionsTerminalFinishReason", predicate(cc.IsTerminalFinishReason), "toOpenAIChatCompletionsInputAssistantMessage", callback(func(_ context.Context, a []any) (any, error) { return cc.ToInputMessage(asObject(a[0])), nil })),
		"openai-responses", object(
			"OPENAI_RESPONSES_MISSING_TERMINAL_MESSAGE", responses.MissingTerminalMessage, "WEB_SEARCH_HOSTED_TYPE_NAMES", responses.WebSearchToolTypes,
			"isCodexAudioReference", objectPredicate(responses.IsCodexAudioReference),
			"isOpenAIResponsesAssistantInputItem", objectPredicate(responses.IsAssistantItem),
			"isOpenAIResponsesCompactionItem", objectPredicate(responses.IsCompactionItem),
			"isOpenAIResponsesErrorEvent", predicate(responses.IsErrorEvent),
			"isOpenAIResponsesOutputBoundaryItem", objectPredicate(responses.IsOutputBoundaryItem),
			"isOpenAIResponsesStreamEvent", predicate(responses.IsStreamEvent),
			"isOpenAIResponsesTerminalEvent", objectPredicate(responses.IsTerminalEvent),
			"toOpenAIResponsesInputItem", callback(func(_ context.Context, a []any) (any, error) { return responses.ToInputItem(asObject(a[0])) }),
			"collectOpenAIResponsesTools", callback(func(_ context.Context, a []any) (any, error) { return responses.CollectTools(asObject(a[0])) }),
			"createRandomOpenAIResponsesItemId", unary(func(s string) string { return responses.GenerateItemID(responses.GeneratedItemType(s)) }),
			"fillEmptyNamespaceDescriptions", callback(func(_ context.Context, a []any) (any, error) {
				return responses.FillEmptyNamespaceDescriptions(asObject(a[0]))
			}),
			"toCompactPayloadShape", callback(func(_ context.Context, a []any) (any, error) { return responses.CompactPayload(asObject(a[0])), nil }),
			"canonicalizeOpenAIResponsesPayload", callback(canonicalResponse)),
		"gemini-generate-content", object(
			"GEMINI_GENERATE_CONTENT_MISSING_TERMINAL_MESSAGE", ge.MissingTerminalMessage,
			"isGeminiGenerateContentPromptBlockReason", predicate(ge.IsPromptBlockReason),
			"isGeminiGenerateContentTerminalFinishReason", predicate(ge.IsTerminalFinishReason),
			"isGeminiGenerateContentErrorEvent", objectPredicate(ge.IsErrorEvent),
			"isGeminiGenerateContentTerminalEvent", objectPredicate(ge.IsTerminalEvent),
			"hasGeminiGenerateContentPartData", objectPredicate(ge.HasPartData),
			"hasGeminiGenerateContentInlineInputImages", callback(func(_ context.Context, a []any) (any, error) { return ge.HasInlineInputImages(asObject(a[0])) }),
			"mergeGeminiGenerateContentLogprobsResult", callback(func(_ context.Context, a []any) (any, error) { return ge.MergeLogprobsResult(a[0], a[1]) }),
			"createGeminiGenerateContentCandidateCompletion", callback(func(context.Context, []any) (any, error) {
				var c ge.CandidateCompletion
				return object("observe", callback(func(_ context.Context, a []any) (any, error) { return jsonx.Undefined, c.Observe(asObject(a[0])) }), "isComplete", callback(func(context.Context, []any) (any, error) { return c.IsComplete(), nil })), nil
			}),
			"GEMINI_GENERATE_CONTENT_CANDIDATE_KEYS", ge.CandidateKeys, "GEMINI_GENERATE_CONTENT_RESULT_KEYS", ge.ResultKeys,
			"geminiGenerateContentWantsImageOutput", callback(func(_ context.Context, a []any) (any, error) { return ge.ReadImageOutput(asObject(a[0])) }),
			"geminiGenerateContentPartKind", callback(func(_ context.Context, a []any) (any, error) {
				k, err := ge.KindOfPart(asObject(a[0]))
				return string(k), err
			})),
		"openai-alpha-search", object("OPENAI_ALPHA_SEARCH_CONTEXT_SIZES", openaialphasearch.ContextSizes, "OPENAI_ALPHA_SEARCH_RESPONSE_LENGTHS", openaialphasearch.ResponseLengths, "isOpenAIAlphaSearchResponseLength", predicate(openaialphasearch.IsResponseLength)),
		"openai-completions", object("isOpenAICompletionsErrorEvent", predicate(openaicompletions.IsErrorEvent)),
		"openai-audio", object("isOpenAIAudioTranscriptionDoneEvent", predicate(openaiaudio.IsDoneEvent)),
		"openai-images", object(
			"serializeOpenAIImagesEditsJsonPayload", callback(func(_ context.Context, a []any) (any, error) {
				return openaiimages.EditsJSON(edits(asObject(a[0])), str(a[1])), nil
			}), "serializeOpenAIImagesEditsRequest", callback(serializeEdits), "isOpenAIImagesCompletedEvent", predicate(openaiimages.IsCompletedEvent), "isOpenAIImagesPartialImageEvent", predicate(openaiimages.IsPartialImageEvent), "isOpenAIImagesErrorEvent", predicate(openaiimages.IsErrorEvent)))
}

const protocolSource = spillSchemaSource + `
const protocols=go.protocols;
for(const [k,ns] of Object.entries(protocols))Object.assign(modules["@floway-dev/protocols/"+k],ns);
function fromIterator(src){
 const it=src[Symbol.asyncIterator]?.()??src[Symbol.iterator]();
 return {next:()=>it.next(),async close(){await it.return?.()}}
}
async function* toIterator(source,open,project){
 let closing,failed=false;
 const it=open({next:source.next,close(){
  // Go's stop has no error result. Keep the rejection and its identity in JS.
  closing=source.close();
  return closing.catch(()=>{})
 }});
 try{
  while(true){
   const {done,value}=await it.next();
   if(done)return;
   yield project?project(value):value
  }
 }catch(e){failed=true;throw e}
 finally{
  await it.close();
  if(!failed)await closing
 }
}
const pc=modules["@floway-dev/protocols/common"];
function captureExtras(source,known,into){
 const objectArray=v=>Array.isArray(v)&&v.every(J.isJsonObject);
 function merge(target,key,v,nested){
  if(v==null)return;
  const old=Object.hasOwn(target,key)?target[key]:undefined;
  if(typeof old==="string"&&typeof v==="string")v=old+v;
  else if(J.isJsonObject(old)&&J.isJsonObject(v))v={...old,...v};
  else if(!nested&&objectArray(old)&&objectArray(v)){
   if(!v.length)return;
   const byIndex=new Map(),rest=[];
   for(const item of [...old,...v]){
    const index=J.readSafeJsonInteger(item.index);
    if(!(index>=0))rest.push({...item});
    else if(!byIndex.has(index))byIndex.set(index,{...item});
    else for(const [k,value] of Object.entries(item))if(k!=="index")merge(byIndex.get(index),k,value,true)
   }
   v=[...[...byIndex].sort(([a],[b])=>a-b).map(([,x])=>x),...rest]
  }
  Object.defineProperty(target,key,{value:v,writable:true,configurable:true,enumerable:true})
 }
 for(const [key,v] of Object.entries(source))if(!known.has(key))merge(into,key,v,false)
}
async function* parseSSEStream(src){yield* toIterator(fromIterator(src),protocols.common.parseSSEStream)}
async function* decodeSSEFrames(src){
 let failure;
 async function* chunks(){
  for await(const r of src){if(!r.ok){failure=r;throw r}yield r.value}
 }
 try{for await(const v of parseSSEStream(chunks()))yield ok(v)}
 catch(e){if(failure)yield failure;else throw e}
}
Object.assign(pc,{captureExtras,decodeSSEFrames,isLazyUploadedFile:f=>"lazyBase64" in f,sseFrame:(data,event)=>({type:"sse",event,data}),sseCommentFrame:data=>({type:"sse-comment",data}),sseRawFrame:data=>({type:"sse-raw",data}),
 doneFrame:()=>({type:"done"}),eventFrame:event=>({type:"event",event}),
 parseSSEStream,
 openaiErrorBody:(message,type="invalid_request_error",extra)=>({error:{message,type,...extra?.param!==undefined?{param:extra.param}:{},...extra?.code!==undefined?{code:extra.code}:{}}}),
 decodeOpenAIError:b=>b.kind==="json"&&pc.isOpenAIErrorBody(b.value)?b.value:null,
 splitInclusiveInputTokens:(x,r,w)=>protocols.common.splitInclusiveInputTokens(x,r,w)
});
const chat=modules["@floway-dev/protocols/openai-chat-completions"];
chat.reassembleOpenAIChatCompletionsEvents=async events=>{const acc=chat.createOpenAIChatCompletionsEventAccumulator();for await(const e of events)acc.accept(e);return acc.result()};
function countShape(payload,keys){
 const out={};
 for(const key of keys){
  const v=payload[key];
  if(key===keys[0]||v!==undefined)out[key]=v
 }
 return out
}
const responses=modules["@floway-dev/protocols/openai-responses"];
responses.toOpenAIResponsesInputTokensPayloadShape=payload=>countShape(payload,go.responseCountKeys);
responses.mapOpenAIResponsesTools=(payload,f)=>{
 const out={...payload};
 if(payload.input===undefined)throw new TypeError("Cannot read properties of undefined (reading 'map')");
 out.input=payload.input.map(item=>["additional_tools","tool_search_output"].includes(item?.type)?{...item,tools:item.tools.map(f)}:item);
 if(Array.isArray(payload.tools))out.tools=payload.tools.map(f);
 return out
};
const anthropic=modules["@floway-dev/protocols/anthropic-messages"];
anthropic.toAnthropicMessagesCountTokensPayloadShape=payload=>countShape(payload,go.messageCountKeys);
anthropic.decodeAnthropicError=body=>body.kind==="json"&&anthropic.isAnthropicMessagesErrorEvent(body.value)?{error:body.value}:null;
const gemini=modules["@floway-dev/protocols/gemini-generate-content"];
gemini.SKIP_THOUGHT_SIGNATURE_VALIDATOR=go.skipThoughtSignature;
gemini.decodeGeminiGenerateContentError=body=>body.kind==="json"&&gemini.isGeminiGenerateContentErrorEvent(body.value)?{error:body.value}:null;
gemini.appendGeminiGenerateContentPart=(parts,part)=>{
 const mergeable=p=>typeof p?.text==="string"&&!p.thought&&p.thoughtSignature===undefined;
 if(mergeable(parts.at(-1))&&mergeable(part))parts.at(-1).text+=part.text;else parts.push({...part});
 return parts.length-1
};
for(const k of ["GEMINI_GENERATE_CONTENT_CANDIDATE_KEYS","GEMINI_GENERATE_CONTENT_RESULT_KEYS"])gemini[k]=new Set(gemini[k]);
function serializeModelPathOpenAIAudioTranscriptionRequest(req){
 return {kind:"multipart",parts:req.entries.filter(e=>e.name!=="model")}
}
function serializeModelFieldOpenAIAudioTranscriptionRequest(req,model){
 const out=serializeModelPathOpenAIAudioTranscriptionRequest(req);
 out.parts.push({name:"model",value:model});return out
}
Object.assign(modules["@floway-dev/protocols/openai-audio"],{serializeModelPathOpenAIAudioTranscriptionRequest,serializeModelFieldOpenAIAudioTranscriptionRequest});
const alpha=modules["@floway-dev/protocols/openai-alpha-search"];
alpha.isOpenAIAlphaSearchContextSize=s=>alpha.OPENAI_ALPHA_SEARCH_CONTEXT_SIZES.includes(s);
for(const k of ["decision","rerank"]){const ns=modules["@floway-dev/protocols/"+k],name=k.toUpperCase();ns[name+"_PROTOCOLS"]=Object.keys(ns["DEFAULT_"+name+"_PATHS"])}
`
