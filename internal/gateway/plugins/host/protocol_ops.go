package host

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

// Keep the original error envelope in JS, including Gemini's single array element.
func isProtocolError(_ context.Context, args []any) (any, error) {
	op := core.ProtocolOp(str(args[0]))
	result := core.DecodeProtocolErrorBody(op, core.ResponseHead{}, bufferedBody(asObject(args[1])))
	return core.OperationErrorOf(result).Kind == core.FailureProtocol, nil
}

const protocolOpsSource = `
function protocolOps(ops){
 function decodeJsonObject(body,{head}){
  const result=U.decodeJsonObjectFromBufferedBody(body,head);
  return result.ok?result:U.transportError(result.error,head)
 }
 function passthroughBufferedBody(body){return ok(body)}
 function contractError(head,body,message,cause){
  const options={status:head.status,headers:head.headers,contentType:P.getHeader(head.headers,"content-type")??null,
   bodySnippet:U.formatBufferedBodySnippet(body)};
  if(cause!==undefined)options.cause=cause;
  return U.transportError(new UpstreamContractError(message,options),head)
 }
 function decodeDecisionScalar(body,{req,head}){
  const {protocol}=U.requireDecisionTarget(req.model);
  if(body.kind!=="json")return contractError(head,body,"Decision response body must be valid JSON");
  if(!J.isJsonObject(body.value))return contractError(head,body,"Decision response body must be an object");
  try{
   const value=go.translate.decision.parseDecisionResponse(protocol,body.value);
   const {inputTokens,cachedTokens,cacheWriteTokens}=value.usage;
   if(inputTokens!==undefined)pc.splitInclusiveInputTokens(inputTokens,cachedTokens,cacheWriteTokens);
   value.raw=body.value;
   return ok(value)
  }catch(e){return contractError(head,body,e.message,e)}
 }
 function decodeRerankScalar(body,{req,head}){
  const {protocol}=U.requireRerankTarget(req.model);
  if(body.kind!=="json")return contractError(head,body,"Rerank response body must be valid JSON");
  try{
   const value=go.translate.rerank.parseRerankResponse(protocol,body.value);
   value.raw=body.value;
   return ok(value)
  }catch(e){return contractError(head,body,e.message,e)}
 }
 function errorDecoder(op){
  return function decodeError(body){
   if(body.kind!=="json"||!go.graph.isProtocolError(op,body))return null;
   return {error:Array.isArray(body.value)?body.value[0]:body.value}
  }
 }
 function aborted(signal){
  return err({kind:"aborted",...signal.reason===undefined?{}:{reason:signal.reason}})
 }
 // The bridge copies plain objects. Return the original JS frame, failure or thrown value.
 async function* decodeFrames(name,frames,signal,expectedChoices){
  if(signal?.aborted){yield aborted(signal);return}
  const source=fromIterator(frames);
  const withFrame=name==="OpenAIImages"||name==="OpenAIAudioTranscriptions"||name==="OpenAIAudioSpeech";
  let frame,failure,thrown;
  const input={close:source.close,async next(){
   let step;
   try{step=await source.next()}catch(e){thrown={value:e};throw e}
   if(step.done)return step;
   const item=step.value;
   if(item.ok){
    if(withFrame)frame=item.value;
    return step
   }
   failure=item.error;
   return {done:false,value:err({kind:"transport"})}
  }};
  function result(item){
   if(item.ok){
    if(withFrame)item.value.frame=frame;
    return ok(item.value)
   }
   const e=item.error;
   if(signal?.aborted)return aborted(signal);
   if(e.kind==="transport")return err({kind:"transport",error:failure});
   if(e.kind==="parse"&&e.error!==undefined)return err({kind:e.kind,message:e.message,raw:e.raw,cause:e.error});
   return err(e)
  }
  try{yield* toIterator(input,it=>go.events.decode(name,it,expectedChoices,undefined),result)}
  catch(e){throw thrown?thrown.value:e}
 }
 function stream(name,expectedChoices){
  return (frames,signal)=>decodeFrames(name,frames,signal,expectedChoices)
 }
 async function* decodeOpenAIAudioSpeechBytesStream(chunks,{signal}={}){
  if(signal?.aborted){yield aborted(signal);return}
  for await(const item of chunks){
   if(signal?.aborted){yield aborted(signal);return}
   if(!item.ok){yield err({kind:"transport",error:item.error});return}
   if(item.value.length)yield ok({kind:"audio",chunk:item.value})
  }
 }
 Object.assign(modules["@floway-dev/protocols/openai-audio"],{
  decodeOpenAIAudioSpeechBytesStream,
  async *decodeOpenAIAudioSpeechStream(frames,options={}){yield* decodeFrames("OpenAIAudioSpeech",frames,options.signal)},
  isOpenAIAudioSpeechDeltaEvent:event=>event.type==="speech.audio.delta"&&typeof event.audio==="string",
  isOpenAIAudioSpeechDoneEvent:event=>event.type==="speech.audio.done"
 });
 function decodeSpeechRawStream({scope,body}){
  return ok(createStream(scope,async function*(producer){
   if(!body)return;
   const reader=producer.open(body);
   try{yield* decodeOpenAIAudioSpeechBytesStream(reader,{signal:producer.signal})}
   finally{reader.discard()}
  },{moveResources:body?[body]:[]}))
 }
 const openai=errorDecoder("openaiChatCompletions"),anthropic=errorDecoder("anthropicMessages"),gemini=errorDecoder("geminiGenerateContent");
 Object.assign(ops.openaiChatCompletions,{
  decodeStream:({req})=>stream("OpenAIChatCompletions",J.readSafeJsonInteger(req.payload.n)??1),decodeError:openai
 });
 Object.assign(ops.openaiResponses,{decodeStream:()=>stream("OpenAIResponses"),decodeError:errorDecoder("openaiResponses")});
 Object.assign(ops.openaiResponsesInputTokens,{decodeScalar:decodeJsonObject,decodeError:errorDecoder("openaiResponsesInputTokens")});
 Object.assign(ops.anthropicMessages,{decodeStream:()=>stream("AnthropicMessages"),decodeError:anthropic});
 Object.assign(ops.anthropicMessagesCountTokens,{decodeScalar:decodeJsonObject,decodeError:anthropic});
 Object.assign(ops.geminiGenerateContent,{decodeStream:()=>stream("GeminiGenerateContent"),decodeError:gemini});
 Object.assign(ops.geminiGenerateContentCountTokens,{decodeScalar:decodeJsonObject,decodeError:gemini});
 Object.assign(ops.openaiCompletions,{decodeStream:()=>stream("OpenAICompletions"),decodeScalar:decodeJsonObject,decodeError:openai});
 Object.assign(ops.openaiEmbeddings,{decodeScalar:decodeJsonObject,decodeError:openai});
 for(const op of [ops.openaiImagesGenerations,ops.openaiImagesEdits]){
  Object.assign(op,{decodeStream:()=>stream("OpenAIImages"),decodeScalar:decodeJsonObject,decodeError:openai})
 }
 Object.assign(ops.openaiAudioSpeech,{decodeStream:()=>stream("OpenAIAudioSpeech"),decodeRawStream:decodeSpeechRawStream,decodeError:openai});
 Object.assign(ops.openaiAudioTranscriptions,{decodeStream:()=>stream("OpenAIAudioTranscriptions"),decodeScalar:passthroughBufferedBody,decodeError:openai});
 ops.rerank.decodeScalar=decodeRerankScalar;
 ops.decision.decodeScalar=decodeDecisionScalar;
 Object.assign(ops.alphaSearch,{decodeScalar:passthroughBufferedBody,decodeError:openai});
 return freeze(ops)
}
`
