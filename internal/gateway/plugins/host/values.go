package host

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"reflect"
	"runtime"
	"strconv"
	"sync"
	"time"
	"weak"

	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

// Keep JS identity outside the payload inspected by pipeline resource assertions.
var retained sync.Map // weak.Pointer[T] -> *Reference or storedData

func retain[T any](value *T, ref any) {
	key := weak.Make(value)
	retained.Store(key, ref)
	runtime.AddCleanup(value, func(key weak.Pointer[T]) { retained.Delete(key) }, key)
}

func retention[T any](value *T) any {
	v, _ := retained.Load(weak.Make(value))
	runtime.KeepAlive(value)
	return v
}

func retainedRef[T any](value *T) *Reference {
	ref, _ := retention(value).(*Reference)
	return ref
}

func num(n int) jsonx.Number { return jsonx.Int(int64(n)) }
func integer(v any) int      { n, _ := jsonx.ReadSafeInteger(v); return int(n) }
func str(v any) string       { s, _ := v.(string); return s }
func object(pairs ...any) *jsonx.Object {
	o := jsonx.NewObject()
	for i := 0; i < len(pairs); i += 2 {
		o.Define(pairs[i].(string), pairs[i+1])
	}
	return o
}

type asyncCallback callback

func (r *realm) bind(fn callback, async bool) any {
	id := r.next()
	r.funcs[id] = fn
	return jsonx.NewArray("go", num(id), async)
}

func (r *realm) bindRef(fn callback) any {
	id := r.next()
	r.funcs[id] = fn
	return jsonx.NewArray("go", num(id), false, "ref")
}

func (r *realm) encode(v any) any {
	tag := jsonx.NewArray
	if v == jsonx.Undefined {
		return tag("u")
	}
	switch x := v.(type) {
	case nil, string, bool:
		return x
	case []byte:
		return tag("bytes", hex.EncodeToString(x))
	case int:
		return num(x)
	case int64:
		return jsonx.Int(x)
	case float64:
		return r.encode(jsonx.Float(x))
	case jsonx.LazyText:
		return tag("lazy", r.encode(fromLazy(x)))
	case jsonx.RawJSONValue:
		text, _ := jsonx.RawJSONText(x)
		return tag("raw", text)
	case jsonx.Number:
		if x.IsRaw() {
			return tag("raw", x.String())
		}
		n := x.Float64()
		if math.IsNaN(n) || math.IsInf(n, 0) || n == 0 && math.Signbit(n) {
			return tag("n", strconv.FormatFloat(n, 'g', -1, 64))
		}
		return x
	case catalogGraph:
		return r.encodeCatalog(x)
	case *jsonx.Object:
		if x == nil {
			return nil
		}
		link := retention(x)
		if ref, ok := link.(*Reference); ok && ref.realm == r {
			return r.encode(ref)
		}
		if data, ok := link.(storedData); ok && data.ref.realm == r {
			return r.encodeStored(data, x)
		}
		return r.encodeData(x)
	case *jsonx.Array:
		if data, ok := retention(x).(storedData); ok && data.ref.realm == r {
			return r.encodeStored(data, x)
		}
		return r.encode(x.Items())
	case []any:
		a := tag("a")
		for _, v := range x {
			a.Append(r.encode(v))
		}
		return a
	case []string:
		a := tag("a")
		for _, v := range x {
			a.Append(v)
		}
		return a
	case []*jsonx.Object:
		a := tag("a")
		for _, v := range x {
			a.Append(r.encode(v))
		}
		return a
	case dialTime:
		return r.encode(float64(time.Time(x).Sub(r.origin)) / float64(time.Millisecond))
	case common.HTTPRequestBody:
		return r.encodeRequestBody(x)
	case *common.StreamError:
		return r.encode(streamErrorValue(x))
	case *core.TransportFailure:
		return r.encode(failureValue(x))
	case repoStore:
		return tag("store", r.encode(goHandle{x.store}), r.encode(x.methods))
	case mapEntries:
		return tag("map", r.encode([]any(x)))
	case goHandle:
		id := r.next()
		r.handles[id] = x
		return tag("native", num(id), false)
	case pipeline.Stage, *pipeline.Pipeline, *pipeline.Space, *pipeline.Compiled, *pipeline.Call, pipeline.Resource:
		id := r.next()
		r.handles[id] = v
		return tag("native", num(id), pipeline.IsStream(x))
	case pipeline.Secret[string]:
		return tag("secret", pipeline.UnwrapSecret(x))
	case *roundtrip.TaggedValue:
		return tag("tagged", jsonx.Int(int64(x.Tag)), r.encode(x.Value))
	case *Schema:
		return r.encode(x.Reference)
	case *Function:
		return r.encode(x.Reference)
	case *Reference:
		return tag("ref", num(x.id))
	case *Namespace:
		if x.name != "" {
			return tag("ns", x.name)
		}
		return tag("freeze", r.encode(x.exports))
	case plugins.PluginStorage:
		return tag("pluginStorage", x.Kind, r.encode(pluginStorageBindings(x)))
	case plugins.HostImport:
		if r.imports == nil {
			r.imports = make(map[reflect.Value]int)
		}
		key := reflect.ValueOf(x)
		id, ok := r.imports[key]
		if !ok {
			id = r.next()
			r.imports[key] = id
			r.funcs[id] = func(_ context.Context, a []any) (any, error) {
				module, err := x(a[0].(string))
				if _, missing := err.(disallowedImport); missing {
					return jsonx.Undefined, nil
				}
				return module, err
			}
		}
		return tag("import", num(id))
	case func(any):
		return r.bind(func(_ context.Context, a []any) (any, error) { x(a[0]); return jsonx.Undefined, nil }, false)
	case SetupCallback:
		return r.bind(func(_ context.Context, a []any) (any, error) { x(a); return jsonx.Undefined, nil }, false)
	case RegistrationCallback:
		return r.bindRef(func(_ context.Context, a []any) (any, error) { x(a[0]); return jsonx.Undefined, nil })
	case func(any) error:
		return r.bind(func(_ context.Context, a []any) (any, error) { return jsonx.Undefined, x(a[0]) }, false)
	case func(*jsonx.Object):
		return r.bind(func(_ context.Context, a []any) (any, error) {
			o, _ := a[0].(*jsonx.Object)
			x(o)
			return jsonx.Undefined, nil
		}, false)
	case childServices:
		return tag("services", r.encode(r.serviceBindingsFor(x.source)), r.encode(goHandle{x.source}))
	case nativeServices:
		native := x.source.Upstreams()
		if ref := retainedRef(native); ref != nil && ref.realm == r {
			return r.encode(ref)
		}
		return tag("services", r.encode(r.serviceBindingsFor(x.source)), r.encode(RegistrationCallback(func(value any) { retain(native, value.(*Reference)) })))
	case fetchCallback:
		return tag("fetch", r.bind(callback(x), true))
	case callback:
		return r.bind(x, false)
	case asyncCallback:
		return r.bind(callback(x), true)
	case *pipeline.Thrown:
		return r.encode(x.Value)
	case *core.UpstreamPluginDependencyUnavailableError:
		if ref := retainedRef(x); ref != nil && ref.realm == r {
			return r.encode(ref)
		}
		return tag("upstreamDependency", x.ContributionType, x.ContributionID, x.Error())
	case error:
		if e, ok := x.(*Exception); ok {
			if ref := retainedRef(e); ref != nil && ref.realm == r {
				return r.encode(ref)
			}
		}
		if aggregate, ok := x.(*httpx.AggregateError); ok {
			members := tag("a")
			for _, member := range aggregate.Errors {
				members.Append(r.encode(member))
			}
			return tag("aggregate", x.Error(), members, r.encode(aggregate.Cause))
		}
		name := "Error"
		if e, ok := x.(interface{ ErrorName() string }); ok {
			name = e.ErrorName()
		}
		if httpx.IsFailoverTransportError(x) {
			fields := jsonx.NewObject()
			switch e := x.(type) {
			case *core.OAuthRefreshTimeoutError:
				fields.Set("timeoutMs", e.TimeoutMs)
			case *proxy.DialError:
				fields.Set("stage", string(e.Stage))
			}
			return tag("transport", name, x.Error(), r.encode(errors.Unwrap(x)), r.encode(fields))
		}
		return tag("error", name, x.Error())
	default:
		if wire, ok := stageWireValue(v); ok {
			return r.encode(wire)
		}
		panic(fmt.Sprintf("unsupported plugin bridge value %T", v))
	}
}

func (r *realm) encodeData(value any) any {
	return encodeContainer(value, r.encode)
}

func encodeContainer(value any, encode func(any) any) any {
	if a, ok := value.(*jsonx.Array); ok {
		out := jsonx.NewArray("a")
		for _, v := range a.All() {
			out.Append(encode(v))
		}
		return out
	}
	out := jsonx.NewArray("o")
	for k, v := range value.(*jsonx.Object).All() {
		out.Append(k, encode(v))
	}
	return out
}

func (r *realm) decode(v any) any {
	a, ok := v.(*jsonx.Array)
	if !ok {
		return v
	}
	switch a.At(0) {
	case "u":
		return jsonx.Undefined
	case "lazy":
		return toLazy(asArray(r.decode(a.At(1))))
	case "raw":
		n, _ := jsonx.RawJSON(str(a.At(1)))
		return n
	case "n":
		f, _ := strconv.ParseFloat(str(a.At(1)), 64)
		return jsonx.Float(f)
	case "bytes":
		b, _ := hex.DecodeString(str(a.At(1)))
		return b
	case "a":
		out := jsonx.NewArray()
		for _, item := range a.Items()[1:] {
			out.Append(r.decode(item))
		}
		return out
	case "o":
		out := jsonx.NewObject()
		if id := integer(a.At(1)); id != 0 {
			retain(out, r.ref(id))
		}
		for i := 2; i < a.Len(); i += 2 {
			out.Define(str(a.At(i)), r.decode(a.At(i+1)))
		}
		return out
	case "updated":
		for _, pair := range a.Items()[2:] {
			r.updateStored(asArray(pair))
		}
		return r.decode(a.At(1))
	case "stored":
		value := r.decode(a.At(2))
		link := storedData{r.ref(integer(a.At(1))), asArray(a.At(2))}
		switch x := value.(type) {
		case *jsonx.Object:
			retain(x, link)
		case *jsonx.Array:
			retain(x, link)
		}
		return value
	case "live":
		obj := asObject(r.decode(a.At(1)))
		ref := retainedRef(obj)
		var inputs []any
		for _, handle := range a.Items()[2:] {
			inputs = append(inputs, r.decode(handle).(goHandle).value)
		}
		obj.Set("toJSON", jsonx.ToJSONFunc(func(jsonx.Value, string) (jsonx.Value, error) {
			return encodedText(r.run(context.Background(), "encodeStored", ref, inputs))
		}))
		return obj
	case "carried":
		return carriedField{r.decode(a.At(1)), asArray(r.decode(a.At(2))).Items()}
	case "native":
		return r.handles[integer(a.At(1))]
	case "secret":
		return pipeline.NewSecret(str(a.At(1)))
	case "tagged":
		return &roundtrip.TaggedValue{Tag: uint64(integer(a.At(1))), Value: r.decode(a.At(2))}
	case "catalogPricing":
		model := r.ref(integer(a.At(1)))
		return object("toJSON", jsonx.ToJSONFunc(func(jsonx.Value, string) (jsonx.Value, error) {
			return r.run(context.Background(), "catalogPricing", model)
		}))
	case "ref":
		return r.ref(integer(a.At(1)))
	case "fn":
		return &Function{r.ref(integer(a.At(1)))}
	case "recordError":
		return &recordError{message: str(a.At(1)), cause: str(a.At(2))}
	case "upstreamDependency":
		e := &core.UpstreamPluginDependencyUnavailableError{ContributionType: str(a.At(1)), ContributionID: str(a.At(2)), Message: str(a.At(3))}
		retain(e, r.ref(integer(a.At(4))))
		return e
	case "err", "transportError":
		e := &Exception{transport: a.At(0) == "transportError", Name: str(a.At(2)), Message: str(a.At(3)), Stack: str(a.At(4))}
		retain(e, r.ref(integer(a.At(1))))
		for _, stream := range asArray(a.At(5)).Items() {
			e.streams = append(e.streams, r.decode(stream))
		}
		if a.Len() > 6 {
			e.Cause = asError(r.decode(a.At(6)))
		}
		return e
	case "schema":
		return &Schema{r.ref(integer(a.At(1)))}
	}
	panic("invalid plugin bridge tag")
}
