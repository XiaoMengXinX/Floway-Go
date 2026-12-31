package host

import (
	"context"
	"io"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

// A plugin can wrap an existing socket service before passing it to a native
// stage. Keep the state opaque so a connection checkpoint survives that trip.
type jsSocketService struct{ o *jsonx.Object }

func (s jsSocketService) PeekState(key string) any {
	v, err := syncMethod(s.o, "peekState", key)
	if err != nil {
		panic(err)
	}
	if handle, ok := v.(goHandle); ok {
		return handle.value
	}
	return v
}
func (s jsSocketService) ActiveGeneration(key string) (int64, bool) {
	v, err := syncMethod(s.o, "activeGeneration", key)
	if err != nil {
		panic(err)
	}
	return jsonx.ReadSafeInteger(v)
}
func (s jsSocketService) SetState(generation int64, state any) {
	callVoid(syncMethod(s.o, "setState", generation, goHandle{state}))
}
func (s jsSocketService) ClearState(key string) { callVoid(syncMethod(s.o, "clearState", key)) }
func (s jsSocketService) DiscardActive(key string, reason error) {
	callVoid(method(context.Background(), s.o, "discardActive", key, reason))
}
func (s jsSocketService) IsHTTPFallbackCoolingDown(key string) bool {
	return mustValue[bool](syncMethod(s.o, "isHttpFallbackCoolingDown", key))
}
func (s jsSocketService) MarkHTTPFallbackCooldown(key string, d time.Duration) {
	callVoid(syncMethod(s.o, "markHttpFallbackCooldown", key, float64(d)/float64(time.Millisecond)))
}

func (s jsSocketService) Acquire(ctx context.Context, r core.WebSocketRequest) (core.WebSocketHandle, error) {
	closed := make(chan struct{})
	v, err := method(ctx, s.o, "acquire", object("upstream", snapshot(r.Upstream), "op", string(r.Op), "connectionKey", r.ConnectionKey, "url", r.URL, "headers", headerArray(r.Headers), "signal", signalBinding(ctx)), action(func() { close(closed) }))
	if err != nil {
		return core.WebSocketHandle{}, err
	}
	o := asObject(v)
	return core.WebSocketHandle{Reused: o.Field("reused") == true, Connection: &jsSocket{o, closed}, Discard: func(reason error) { callVoid(method(context.Background(), o, "discard", reason)) }}, nil
}

type jsSocket struct {
	o      *jsonx.Object
	closed <-chan struct{}
}

func (s *jsSocket) ResponseHeaders() []httpx.HeaderLine { return headerLines(s.o) }
func (s *jsSocket) Read(ctx context.Context) (httpx.Message, error) {
	v, err := method(ctx, s.o, "read")
	if err != nil {
		return httpx.Message{}, err
	}
	if v == nil {
		return httpx.Message{}, io.EOF
	}
	o := asObject(v)
	if o.Field("kind") == "binary" {
		b, _ := o.Field("bytes").([]byte)
		return httpx.Message{Binary: true, Data: b}, nil
	}
	return httpx.Message{Text: textField(o, "text")}, nil
}
func (s *jsSocket) CancelRead(reason error) {
	callVoid(method(context.Background(), s.o, "cancel", reason))
}
func (s *jsSocket) SendText(ctx context.Context, v string) error {
	_, err := method(ctx, s.o, "sendText", v, signalBinding(ctx))
	return err
}
func (s *jsSocket) SendTextStream(ctx context.Context, open func(context.Context) (io.ReadCloser, error)) error {
	body, err := open(ctx)
	if err != nil {
		return err
	}
	transfer, cancel := context.WithCancel(ctx)
	defer cancel()
	_, err = method(ctx, s.o, "sendStream", streamReader(transfer, body), signalBinding(ctx))
	return err
}
func (s *jsSocket) SendBinary(ctx context.Context, v []byte) error {
	_, err := method(ctx, s.o, "sendBinary", v, signalBinding(ctx))
	return err
}
func (s *jsSocket) IsOpen() bool { return mustValue[bool](syncMethod(s.o, "isOpen")) }
func (s *jsSocket) CloseInfo() (httpx.CloseInfo, bool) {
	v, err := syncMethod(s.o, "info")
	if err != nil {
		panic(err)
	}
	o := asObject(v)
	if o == nil {
		return httpx.CloseInfo{}, false
	}
	return httpx.CloseInfo{Code: integer(o.Field("code")), Reason: textField(o, "reason"), WasClean: o.Field("wasClean") == true}, true
}
func (s *jsSocket) Closed() <-chan struct{} { return s.closed }
func (s *jsSocket) Close(code int, reason string) {
	callVoid(method(context.Background(), s.o, "close", code, reason))
}
func (s *jsSocket) Abort(reason error) { callVoid(method(context.Background(), s.o, "abort", reason)) }

const stageSocketSource = `
function stageSocketService(ws){
 return {
  peekState:k=>ws.peekState(k),activeGeneration:k=>ws.activeGeneration(k),
  setState:(g,v)=>ws.setState(g,v),clearState:k=>ws.clearState(k),
  discardActive:(k,reason)=>ws.discardActive(k,reason),
  isHttpFallbackCoolingDown:k=>ws.isHttpFallbackCoolingDown(k),
  markHttpFallbackCooldown:(k,d)=>ws.markHttpFallbackCooldown(k,d),
  async acquire(input,closed){
   const signal=watchSignal(input.signal);
   const h=await ws.acquire({...input,signal});
   if(signal.aborted){await h.discard(signal.reason);throw signal.reason}
   const c=h.connection;
   c.closed.then(()=>closed());
   let reader;
   return {
    reused:h.reused,discard:r=>h.discard(r),headers:c.responseHeaders,
    isOpen:()=>c.isOpen,info:()=>c.closeInfo,close:(...args)=>c.close(...args),abort:r=>c.abort(r),
    async read(){
     const {value,done}=await (reader??=c.readable.getReader()).read();
     return done?null:value
    },
    cancel:r=>reader?reader.cancel(r):c.readable.cancel(r),
    sendText:(v,s)=>c.sendText(v,{signal:watchSignal(s)}),
    sendStream:(v,s)=>c.sendText(readBody(v),{signal:watchSignal(s)}),
    sendBinary:(v,s)=>c.sendBinary(v,{signal:watchSignal(s)})
   }
  }
 }
}
`
