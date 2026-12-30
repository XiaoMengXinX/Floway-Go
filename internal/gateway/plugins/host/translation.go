package host

import (
	"context"
	responses "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"log/slog"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/decision"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/lowering"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/rerank"
)

func multipartParts(values *jsonx.Array) []common.HTTPMultipartPart {
	var parts []common.HTTPMultipartPart
	for _, v := range values.All() {
		o := asObject(v)
		part := common.HTTPMultipartPart{Name: textField(o, "name"), Value: textField(o, "value"), ContentType: optional(o, "contentType")}
		if f := obj(o, "value"); f != nil {
			part.File = uploadedFile(f)
		}
		parts = append(parts, part)
	}
	return parts
}

func translations() *jsonx.Object {
	return object("decision", object(
		"parseSystemOneMultipartRequest", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			return decisionRequestValue(decision.ParseSystemOneMultipartRequestWithStore(ctx, multipartParts(asArray(a[0])), fileStoreArg(a, 1)))
		}),
		"parseDecisionRequest", callback(func(_ context.Context, a []any) (any, error) {
			return decisionRequestValue(decision.ParseRequest(decision.Protocol(str(a[0])), a[1]))
		}),
		"decisionRequestIncompatibility", callback(func(_ context.Context, a []any) (any, error) {
			reason, err := decision.Incompatibility(decision.Protocol(str(a[0])), decisionRequest(asObject(a[1])))
			if reason == "" {
				return nil, err
			}
			return reason, err
		}),
		"serializeDecisionRequest", callback(func(_ context.Context, a []any) (any, error) {
			return decision.SerializeRequest(decision.Protocol(str(a[0])), str(a[1]), decisionRequest(asObject(a[2])))
		}),
		"parseDecisionResponse", callback(func(_ context.Context, a []any) (any, error) {
			return decisionResponseValue(decision.ParseResponse(decision.Protocol(str(a[0])), asObject(a[1])))
		}),
		"renderDecisionResponse", callback(func(_ context.Context, a []any) (any, error) {
			return decision.RenderResponse(decision.Protocol(str(a[0])), decisionResponse(asObject(a[1])))
		})),
		"rerank", object(
			"parseRerankRequest", callback(func(_ context.Context, a []any) (any, error) {
				model, request, err := rerank.ParseRequest(rerank.Protocol(str(a[0])), a[1])
				if err != nil {
					return nil, err
				}
				return object("model", model, "request", rerankRequestValue(request)), nil
			}),
			"rerankRequestIncompatibility", callback(func(_ context.Context, a []any) (any, error) {
				reason := rerank.Incompatibility(rerank.Protocol(str(a[0])), rerankRequest(asObject(a[1])))
				if reason == "" {
					return nil, nil
				}
				return reason, nil
			}),
			"serializeRerankRequest", callback(func(_ context.Context, a []any) (any, error) {
				req := asObject(a[2])
				if !req.Has("documents") {
					return nil, jsonx.TypeErrorf("Cannot read properties of undefined (reading 'map')")
				}
				return rerank.SerializeRequest(rerank.Protocol(str(a[0])), str(a[1]), rerankRequest(req))
			}),
			"parseRerankResponse", callback(func(_ context.Context, a []any) (any, error) {
				r, e := rerank.ParseResponse(rerank.Protocol(str(a[0])), a[1])
				if e != nil {
					return nil, e
				}
				return rerankResponseValue(r), nil
			}),
			"renderRerankResponse", callback(func(_ context.Context, a []any) (any, error) {
				return rerank.RenderResponse(rerank.Protocol(str(a[0])), rerank.Protocol(str(a[1])), rerankResponse(asObject(a[2])), rerankRequest(asObject(a[3])))
			})),
		"images", imageBindings(),
		"lowering", object(
			"lowerOpenAIChatCompletionsCustomTools", lowerRequest("chat"),
			"lowerOpenAIResponsesCustomTools", lowerRequest("responses"),
			"lowerOpenAIResponsesAgentMessages", lowerRequest("agent"),
			"lowerOpenAIResponsesStandaloneToolOutputs", lowerRequest("standalone")))
}

func lowerRequest(kind string) callback {
	return func(_ context.Context, a []any) (any, error) {
		input := asObject(a[0])
		payload := input
		var err error
		var restore func() lowering.StreamRestorer
		switch kind {
		case "agent":
			payload, err = lowering.LowerResponsesAgentMessages(input, responses.IsCodexAudioReference)
		case "standalone":
			payload, err = lowering.LowerResponsesStandaloneToolOutputs(input)
		case "chat":
			var plan *lowering.ChatCustomTools
			plan, err = lowering.LowerChatCustomTools(input)
			if plan != nil {
				payload = plan.Payload
				restore = func() lowering.StreamRestorer { return plan.NewStreamRestorer(slog.Default()) }
			}
		case "responses":
			var plan *lowering.ResponsesCustomTools
			plan, err = lowering.LowerResponsesCustomTools(input)
			if plan != nil {
				payload = plan.Payload
				restore = func() lowering.StreamRestorer {
					return plan.NewStreamRestorer(func() string { return responses.GenerateItemID(responses.CustomToolCallItem) }, slog.Default())
				}
			}
		}
		if e, ok := err.(*lowering.RequestError); ok {
			return object("kind", "error", "message", e.Message, "param", e.Param), nil
		}
		if err != nil {
			return nil, err
		}
		if payload == input {
			return object("kind", "unchanged"), nil
		}
		out := object("kind", "rewritten", "payload", payload)
		if restore != nil {
			out.Set("createStreamRestorer", callback(func(context.Context, []any) (any, error) {
				r := restore()
				return object("push", callback(func(_ context.Context, a []any) (any, error) { return r.Push(asObject(a[0])) }), "flush", callback(func(context.Context, []any) (any, error) { return r.Flush(), nil })), nil
			}))
		}
		return out, nil
	}
}

const translationSource = `
for(const [name,exports] of Object.entries(go.translate))Object.assign(modules["@floway-dev/translate/"+name],exports);
modules["@floway-dev/translate/decision"].parseSystemOneMultipartRequest=async function parseSystemOneMultipartRequest(parts,fileStore){
 return withBlobStore(fileStore,store=>go.translate.decision.parseSystemOneMultipartRequest(parts,store))
};
const imageAPI=modules["@floway-dev/translate/images"];
for(const [name,fn] of Object.entries(imageAPI))if(name.startsWith("route")){
 imageAPI[name]=(...args)=>{
  const r=fn(...args);
  if(r.type==="trip"){const events=r.events;r.events=frames=>toIterator(events(fromIterator(frames)))}
  return r
 }
}
const lower=modules["@floway-dev/translate/lowering"];
for(const [name,fn] of Object.entries(go.translate.lowering))lower[name]=payload=>{
 const r=fn(payload);
 if(r.createStreamRestorer)Object.defineProperty(r.createStreamRestorer,"name",{value:"createStreamRestorer"});
 return r
};
for(const [name,translate] of Object.entries(go.trips)){
 modules["@floway-dev/translate"][name]=async(payload,options)=>{
  const t=await translate(payload,options);
  if(t.type==="trip"){const events=t.events;t.events=src=>toIterator(events(fromIterator(src)))}
  return t
 }
}
class SidecarTaggedValue{constructor(tag,value){this.tag=tag;this.value=value}}
modules["@floway-dev/translate"].SidecarTaggedValue=SidecarTaggedValue;
`
