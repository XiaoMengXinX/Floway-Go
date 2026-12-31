package host

import (
	"context"
	"errors"
	"iter"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	am "github.com/XiaoMengXinX/Floway-Go/internal/protocols/anthropicmessages"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	ge "github.com/XiaoMengXinX/Floway-Go/internal/protocols/geminigeneratecontent"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiaudio"
	cc "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaichatcompletions"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaicommon"
	comp "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaicompletions"
	img "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiimages"
	resp "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
)

type eventFrame = common.ProtocolFrame[*jsonx.Object]

func readFrame(v any) eventFrame {
	f := asObject(v)
	return eventFrame{Done: f.Field("type") == "done", Event: obj(f, "event")}
}
func sseValue(f common.SSEFrame) any {
	return object("type", string(f.Type), "event", f.Event, "data", f.Data)
}
func frameToSSE(_ context.Context, a []any) (any, error) {
	frame := readFrame(a[1])
	var f common.SSEFrame
	ok := true
	switch a[0] {
	case "AnthropicMessages":
		f, ok = am.FrameToSSE(frame)
	case "GeminiGenerateContent":
		f, ok = ge.FrameToSSE(frame)
	case "OpenAIChatCompletions":
		f, ok = cc.FrameToSSE(frame, a[2] == true)
	case "OpenAICompletions":
		f = comp.FrameToSSE(frame)
	case "OpenAIImages":
		f, ok = img.FrameToSSE(frame)
	case "OpenAIResponses":
		f = resp.FrameToSSE(frame)
	}
	if !ok {
		return nil, nil
	}
	return sseValue(f), nil
}

func collectEvents(ctx context.Context, a []any) (any, error) {
	frames := iteratorBridge(ctx, asObject(a[1]), readFrame)
	switch a[0] {
	case "AnthropicMessages":
		return am.CollectResult(frames)
	case "GeminiGenerateContent":
		return ge.CollectResult(frames)
	case "OpenAIChatCompletions":
		return cc.CollectResult(frames)
	case "OpenAIImages":
		return img.CollectResult(frames)
	default:
		return resp.CollectResult(frames)
	}
}
func reassemble(ctx context.Context, a []any) (any, error) {
	events := iteratorBridge(ctx, asObject(a[1]), asObject)
	switch a[0] {
	case "AnthropicMessages":
		return am.Reassemble(events)
	case "GeminiGenerateContent":
		return ge.Reassemble(events)
	case "OpenAICompletions":
		return comp.Reassemble(events)
	default:
		return resp.Reassemble(events)
	}
}
func accumulator(_ context.Context, a []any) (any, error) {
	var accept func(*jsonx.Object) error
	var result func() (any, error)
	switch a[0] {
	case "AnthropicMessages":
		acc := am.NewEventAccumulator()
		accept = acc.Accept
		result = func() (any, error) { return acc.Result() }
	case "GeminiGenerateContent":
		acc := ge.NewEventAccumulator()
		accept = acc.Accept
		result = func() (any, error) { return acc.Result(), nil }
	case "OpenAIImages":
		acc := img.NewEventAccumulator()
		accept = func(v *jsonx.Object) error { acc.Accept(v); return nil }
		result = func() (any, error) { return acc.Result(), nil }
	case "OpenAIResponses":
		acc := resp.NewEventAccumulator()
		accept = acc.Accept
		result = acc.Result
	default:
		acc := cc.NewEventAccumulator()
		accept = acc.Accept
		result = func() (any, error) { return acc.Result() }
	}
	return object("accept", callback(func(_ context.Context, a []any) (any, error) { return jsonx.Undefined, accept(asObject(a[0])) }),
		"result", callback(func(context.Context, []any) (any, error) { return result() })), nil
}

func streamResults[T any](src iter.Seq2[T, error], value func(T) any) *jsonx.Object {
	seq := func(yield func(any, error) bool) {
		for item, err := range src {
			if err != nil {
				var failure *common.StreamError
				if !errors.As(err, &failure) {
					yield(nil, err)
					return
				}
				detail := streamErrorValue(failure)
				yield(object("ok", false, "error", detail), nil)
				return
			}
			if !yield(object("ok", true, "value", value(item)), nil) {
				return
			}
		}
	}
	return outputIterator(seq, func(v any) any { return v })
}
func decodeEvents(ctx context.Context, a []any) (any, error) {
	source := iteratorBridge(ctx, asObject(a[1]), asObject)
	frames := func(yield func(common.SSEFrame, error) bool) {
		for item, err := range source {
			if err == nil && item.Field("ok") == false {
				err = streamError(item.Field("error"))
			}
			if err != nil {
				yield(common.SSEFrame{}, err)
				return
			}
			f := obj(item, "value")
			frame := common.SSEFrame{Type: common.SSEFrameType(textField(f, "type")), Event: f.Field("event"), Data: textField(f, "data")}
			if !yield(frame, nil) {
				return
			}
		}
	}
	streamItem := func(item openaicommon.StreamItem) any {
		return object("frame", sseValue(item.Frame), "event", item.Event)
	}
	var seq iter.Seq2[*jsonx.Object, error]
	switch a[0] {
	case "AnthropicMessages":
		var onFrame func(common.SSEFrame) error
		if fn, ok := a[3].(*Function); ok {
			onFrame = func(f common.SSEFrame) error { _, err := CallSync(ctx, fn, jsonx.Undefined, sseValue(f)); return err }
		}
		seq = am.DecodeStream(ctx, frames, onFrame)
	case "GeminiGenerateContent":
		seq = ge.DecodeStream(ctx, frames)
	case "OpenAIChatCompletions":
		seq = cc.DecodeStream(ctx, frames, integer(a[2]))
	case "OpenAICompletions":
		seq = comp.DecodeStream(ctx, frames)
	case "OpenAIImages":
		return streamResults(img.DecodeStream(ctx, frames), streamItem), nil
	case "OpenAIAudioSpeech":
		return streamResults(openaiaudio.DecodeSpeechStream(ctx, frames), speechValue), nil
	case "OpenAIAudioTranscriptions":
		return streamResults(openaiaudio.DecodeStream(ctx, frames), streamItem), nil
	case "OpenAIResponses":
		seq = resp.DecodeStream(ctx, frames)
	}
	return streamResults(seq, func(v *jsonx.Object) any { return v }), nil
}

func eventBindings() *jsonx.Object {
	return object("frame", callback(frameToSSE), "decode", callback(decodeEvents), "accumulator", callback(accumulator), "collect", asyncCallback(collectEvents), "reassemble", asyncCallback(reassemble))
}

const eventSource = `
for(const [path,name,prefix] of [
 ["anthropic-messages","AnthropicMessages","anthropicMessages"],
 ["gemini-generate-content","GeminiGenerateContent","geminiGenerateContent"],
 ["openai-chat-completions","OpenAIChatCompletions","openaiChatCompletions"],
 ["openai-completions","OpenAICompletions","openaiCompletions"],
 ["openai-images","OpenAIImages","openaiImages"],
 ["openai-audio","OpenAIAudioTranscriptions"],
 ["openai-responses","OpenAIResponses","openaiResponses"]
]){
 const ns=modules["@floway-dev/protocols/"+path];
 ns["decode"+name+"Stream"]=async function*(frames,opts={}){
  yield* toIterator(fromIterator(frames),input=>go.events.decode(name,input,opts.expectedChoices??1,opts.onSSEFrame))
 };
 if(name==="OpenAIResponses"){
  const decode=ns.decodeOpenAIResponsesStream;
  ns.decodeOpenAIResponsesStream=(frames,opts={})=>decode(frames,opts)
 }
 if(!prefix)continue;
 ns[prefix+"ProtocolFrameToSSEFrame"]=name==="OpenAIChatCompletions"?
  (frame,opts)=>go.events.frame(name,frame,opts?.includeUsageChunk??opts):
  frame=>go.events.frame(name,frame);
 if(name!=="OpenAICompletions"){
  ns["create"+name+"EventAccumulator"]=()=>go.events.accumulator(name);
  ns["collect"+name+"ProtocolEventsToResult"]=async frames=>go.events.collect(name,fromIterator(frames))
 }
 if(name!=="OpenAIImages"&&name!=="OpenAIChatCompletions"){
  ns["reassemble"+name+"Events"]=async events=>go.events.reassemble(name,fromIterator(events))
 }
 if(name==="OpenAICompletions"||name==="OpenAIChatCompletions"){
  ns[prefix+"ErrorPayloadMessage"]=v=>pc.openaiErrorPayloadMessage(v)
 }
}
`

func streamErrorValue(failure *common.StreamError) *jsonx.Object {
	detail := object("kind", string(failure.Kind))
	if failure.Message != "" {
		detail.Set("message", failure.Message)
	}
	if failure.Raw != "" {
		detail.Set("raw", failure.Raw)
	}
	if failure.Cause != nil {
		if failure.Kind == common.StreamAborted {
			detail.Set("reason", failure.Cause)
		} else {
			detail.Set("error", failure.Cause)
		}
	}
	return detail
}
