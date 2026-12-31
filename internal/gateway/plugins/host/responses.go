package host

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	resp "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
)

// The cursor keeps the JS stream that the plugin supplied, including any
// private state. Every call is synchronous within the current VM turn.
type jsHasher struct {
	ctx   context.Context
	value *jsonx.Object
}

func (h *jsHasher) call(name string, args ...any) any {
	v, err := CallSync(h.ctx, h.value.Field(name), h.value, args...)
	if err != nil {
		panic(err)
	}
	return v
}
func (h *jsHasher) NewStream(cp resp.HashCheckpoint) resp.HashStream {
	if cp == nil {
		cp = jsonx.Undefined
	}
	return &jsStream{&jsHasher{h.ctx, asObject(h.call("create", cp))}}
}
func (h *jsHasher) Finalize(cp resp.HashCheckpoint) string { return str(h.call("finalize", cp)) }

type jsStream struct{ *jsHasher }

func (s *jsStream) WriteBytes(b []byte) error       { s.call("writeBytes", b); return nil }
func (s *jsStream) WriteBlob(b jsonx.BlobRef) error { s.call("writeBlob", blobValue(b)); return nil }
func (s *jsStream) WriteCheckpoint(cp resp.HashCheckpoint) error {
	s.call("writeCheckpoint", cp)
	return nil
}
func (s *jsStream) Checkpoint() resp.HashCheckpoint { return s.call("checkpoint") }
func (s *jsStream) Finalize() string                { return str(s.call("finalize")) }

func history(_ context.Context, a []any) (any, error) {
	return goHandle{resp.NewHistoryState(a[0])}, nil
}
func operateHistory(ctx context.Context, a []any) (any, error) {
	h := &jsHasher{ctx, asObject(a[1])}
	state := a[2].(goHandle).value.(*resp.HistoryState)
	switch a[0] {
	case "finalize":
		return state.Finalize(h)
	case "advance":
		v, err := state.Advance(h, modelList(a[3]))
		return goHandle{v}, err
	default:
		cursor := resp.NewHistoryCursor(h, state)
		return object("state", callback(func(context.Context, []any) (any, error) { return goHandle{cursor.State()}, nil }),
			"feed", callback(func(ctx context.Context, a []any) (any, error) {
				h.ctx = ctx
				return jsonx.Undefined, cursor.Feed(asObject(a[0]))
			}),
			"flushAndFinalize", callback(func(ctx context.Context, _ []any) (any, error) { h.ctx = ctx; return cursor.FlushAndFinalize() })), nil
	}
}
func checkpoint(v any) resp.HashCheckpoint {
	if v == nil || v == jsonx.Undefined {
		return nil
	}
	return v.(goHandle).value
}

func contentHasher(_ context.Context, a []any) (any, error) {
	h, err := repo.NewOpenAIResponsesContentHasher(str(a[0]))
	if err != nil {
		return nil, err
	}
	incremental := incrementalHasher(h)
	return object("incrementalHasher", incremental,
		"hashValue", callback(func(_ context.Context, a []any) (any, error) { return h.HashValue(a[0]) }),
		"assertSameItem", callback(func(_ context.Context, a []any) (any, error) {
			return jsonx.Undefined, h.AssertSameItem(storedItem(a[0]), storedItem(a[1]))
		})), nil
}

func normalizeEvents(ctx context.Context, a []any) (any, error) {
	events := iteratorBridge(ctx, asObject(a[0]), asObject)
	source := func(yield func(resp.ParsedEvent, error) bool) {
		for item, err := range events {
			if err == nil && item.Field("ok") == false {
				err = streamError(item.Field("error"))
			}
			if err != nil {
				yield(resp.ParsedEvent{}, err)
				return
			}
			if item.Field("ok") == true {
				item = obj(item, "value")
			}
			if !yield(resp.ParsedEvent{Event: obj(item, "event"), Raw: textField(item, "raw")}, nil) {
				return
			}
		}
	}
	return streamResults(resp.NormalizeStream(ctx, source), func(v *jsonx.Object) any { return v }), nil
}
func responseBindings() *jsonx.Object {
	return object("state", callback(history), "operate", callback(operateHistory), "normalize", callback(normalizeEvents),
		"write", callback(func(ctx context.Context, a []any) (any, error) {
			return jsonx.Undefined, resp.WriteValue(&jsStream{&jsHasher{ctx, asObject(a[1])}}, a[0])
		}),
		"ws", callback(func(_ context.Context, a []any) (any, error) {
			return resp.WebSocketBody(asObject(a[0]), str(a[1])), nil
		}),
		"lifecycle", callback(func(_ context.Context, a []any) (any, error) {
			f := resp.WebSearchCallEvents
			if a[0] == "image" {
				f = resp.ImageGenerationCallEvents
			}
			start, end := f(asObject(a[1]), integer(a[2]))
			return object("startFrames", start, "endFrames", end), nil
		}),
		"compaction", callback(func(_ context.Context, a []any) (any, error) { return resp.CompactionToEvents(a[0]) }),
		"expand", callback(func(_ context.Context, a []any) (any, error) {
			o := asObject(a[1])
			return resp.ResultToEvents(a[0], resp.ExpandOptions{GenericItems: o.Field("genericOutputItems") == true, Terminal: textField(o, "terminal")})
		}))
}

const responseSource = `
function hashSink(s){
 return {writeBytes:b=>s.writeBytes(b),writeBlob:b=>s.writeBlob(b),writeCheckpoint:c=>s.writeCheckpoint(c),checkpoint:()=>s.checkpoint(),finalize:()=>s.finalize()}
}
function hashAdapter(h){return {create:initial=>hashSink(h.create(initial)),finalize:cp=>h.finalize(cp)}}
function collectOpenAIResponsesToolEntries(payload){
 const entries=[];
 function collect(tools,prefix){
  if(tools==null)throw new TypeError("Cannot read properties of "+tools+" (reading 'map')");
  tools.forEach((tool,i)=>entries.push({tool,path:prefix+"["+i+"]"}))
 }
 if(payload.tools!=null)collect(payload.tools,"tools");
 payload.input?.forEach((item,i)=>{if(["additional_tools","tool_search_output"].includes(item?.type))collect(item.tools,"input["+i+"].tools")});
 return entries
}
Object.assign(responses,{
 collectOpenAIResponsesToolEntries,
 collectOpenAIResponsesTools:payload=>collectOpenAIResponsesToolEntries(payload).map(e=>e.tool),
 createOpenAIResponsesCanonicalHistoryState:seed=>go.responses.state(seed),
 createOpenAIResponsesCanonicalHistoryCursor:(h,state)=>go.responses.operate("cursor",hashAdapter(h),state),
 advanceOpenAIResponsesCanonicalHistory:(h,state,items)=>items.length?go.responses.operate("advance",hashAdapter(h),state,items):state,
 finalizeOpenAIResponsesCanonicalHistory:(h,state)=>go.responses.operate("finalize",hashAdapter(h),state),
 writeValueToHashStream:(value,sink)=>go.responses.write(value,hashSink(sink)),
 buildOpenAIResponsesWebSocketBody:(payload,model)=>go.responses.ws(payload,model),
 decodeOpenAIResponsesError:b=>b.kind==="json"&&(pc.isOpenAIErrorBody(b.value)||responses.isOpenAIResponsesErrorEvent(b.value))?{error:b.value}:null,
 webSearchCallLifecycleEvents:(item,index)=>go.responses.lifecycle("web",item,index),
 imageGenerationCallLifecycleEvents:(item,index)=>go.responses.lifecycle("image",item,index),
 openaiResponsesCompactionToEvents:v=>go.responses.compaction(v),
 openaiResponsesResultToEvents:(v,opts)=>go.responses.expand(v,opts),
 openaiResponsesResultFromStreamEvent:v=>v.response??null,
 async *normalizeOpenAIResponsesStreamEvents(frames,opts={}){yield* toIterator(fromIterator(frames),go.responses.normalize)}
});
`

func incrementalHasher(h resp.Hasher) *jsonx.Object {
	return object(
		"create", callback(func(_ context.Context, a []any) (any, error) {
			var cp resp.HashCheckpoint
			if len(a) > 0 {
				cp = checkpoint(a[0])
			}
			s := h.NewStream(cp)
			return object("writeBytes", callback(func(_ context.Context, a []any) (any, error) { return jsonx.Undefined, s.WriteBytes(a[0].([]byte)) }),
				"writeUtf8", callback(func(_ context.Context, a []any) (any, error) { return jsonx.Undefined, s.WriteBytes([]byte(str(a[0]))) }),
				"writeBlob", callback(func(_ context.Context, a []any) (any, error) {
					return jsonx.Undefined, s.WriteBlob(blobRef(asObject(a[0])))
				}),
				"writeCheckpoint", callback(func(_ context.Context, a []any) (any, error) {
					return jsonx.Undefined, s.WriteCheckpoint(checkpoint(a[0]))
				}),
				"checkpoint", callback(func(context.Context, []any) (any, error) { return goHandle{s.Checkpoint()}, nil }),
				"finalize", callback(func(context.Context, []any) (any, error) { return s.Finalize(), nil })), nil
		}),
		"finalize", callback(func(_ context.Context, a []any) (any, error) { return h.Finalize(checkpoint(a[0])), nil }))
}
