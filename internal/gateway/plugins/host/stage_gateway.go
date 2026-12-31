package host

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	gw "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/websearch"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

func applyGatewayOverlay(s *common.GatewayServices, o *jsonx.Object) {
	if ms, ok := jsonx.ReadSafeInteger(o.Field("startedAt")); ok {
		s.StartedAt = time.UnixMilli(ms)
	}
	if v, ok := o.Field("runtimeLocation").(string); ok {
		s.RuntimeLocation = v
	}
	if v, ok := o.Field("clientSignal").(goHandle); ok {
		s.ClientSignal = v.value.(context.Context)
	}
	if o.Has("externalResourceFetcher") {
		s.ExternalResourceFetcher = nil
		if fn, ok := o.Field("externalResourceFetcher").(*Function); ok {
			fetch := bridgeFetcher(fn, true)
			s.ExternalResourceFetcher = func(ctx context.Context, u *weburl.URL) (*httpx.Response, error) {
				return fetch(ctx, u.String(), httpx.FetchInit{Method: "GET"})
			}
		}
	}
	if o.Has("onClientDisconnectRetained") {
		s.OnRetained = nil
		if fn, ok := o.Field("onClientDisconnectRetained").(*Function); ok {
			s.OnRetained = func() func() {
				value, err := CallSync(context.Background(), fn, jsonx.Undefined)
				if err != nil {
					panic(err)
				}
				release, ok := value.(*Function)
				if !ok {
					return nil
				}
				return func() { callVoid(CallSync(context.Background(), release, jsonx.Undefined)) }
			}
		}
	}
	if o.Has("evictMismatchedOutboundWebSocket") {
		s.EvictMismatchedOutboundWebSocket = nil
		if fn, ok := o.Field("evictMismatchedOutboundWebSocket").(*Function); ok {
			s.EvictMismatchedOutboundWebSocket = func(t common.OutboundWebSocketDispatchTarget) error {
				_, err := Call(context.Background(), fn, jsonx.Undefined, object("upstreamId", t.UpstreamID, "upstreamVersion", t.UpstreamVersion, "op", string(t.Op)))
				return err
			}
		}
	}
	if o.Has("withUpstreamKind") {
		s.WithUpstreamKind = nil
		if fn, ok := o.Field("withUpstreamKind").(*Function); ok {
			s.WithUpstreamKind = func(ctx context.Context, kind string, run func(context.Context) error) error {
				_, err := Call(ctx, fn, jsonx.Undefined, kind, asyncCallback(func(context.Context, []any) (any, error) { return jsonx.Undefined, run(ctx) }))
				return err
			}
		}
	}
	if o.Has("dump") {
		s.Dump = nil
	}
	if o.Has("auth") {
		s.Auth = nil
	}
	if o.Has("localWebSearch") {
		s.LocalWebSearch = nil
	}
	if o.Has("gatewayRepo") {
		s.GatewayRepo = nil
	}
	if o.Has("subRequestServices") {
		s.SubRequestServices = nil
	}
}

func signalBinding(ctx context.Context) *jsonx.Object {
	return object("observe", observeAbort(ctx), "check", callback(func(context.Context, []any) (any, error) {
		if cause := context.Cause(ctx); cause != nil {
			return jsonx.NewArray(cause), nil
		}
		return nil, nil
	}))
}

func (r *realm) gatewayBindingsFor(out *jsonx.Object, source upstreamServices) {
	s, ok := source.(*common.GatewayServices)
	if !ok {
		return
	}
	out.Set("runtimeLocation", s.RuntimeLocation)
	out.Set("startedAt", s.StartedAt.UnixMilli())
	out.Define("dump", nil)
	if auth := s.Auth; auth != nil {
		if ref := retainedRef(auth); ref != nil && ref.realm == r {
			out.Set("auth", ref)
		} else {
			v := authVars(gw.WithAuth(context.Background(), gw.AuthVars{User: auth.User, APIKey: auth.APIKey, ClientSettings: auth.ClientSettings}))
			v.Delete("authMethod")
			v.Delete("effectiveUpstreamIds")
			v.Define("upstreamIds", nil)
			if auth.UpstreamIDs != nil {
				v.Set("upstreamIds", auth.UpstreamIDs)
			}
			out.Set("auth", v)
			out.Set("saveAuth", RegistrationCallback(func(value any) { retain(auth, value.(*Reference)) }))
		}
	}
	if register := s.OnAfterDrain; register != nil {
		out.Set("onAfterDrain", callback(func(_ context.Context, a []any) (any, error) {
			fn := a[0]
			register(func(ctx context.Context) {
				if _, err := Call(ctx, fn, jsonx.Undefined); err != nil {
					fmt.Fprintln(os.Stderr, "[gateway] after-drain cleanup failed:", err)
				}
			})
			return jsonx.Undefined, nil
		}))
	}
	if db := s.GatewayRepo; db != nil {
		out.Set("gatewayRepo", callback(func(_ context.Context, a []any) (any, error) { return nativeRepo(db, a), nil }))
	}
	if ctx := s.ClientSignal; ctx != nil {
		out.Set("clientSignal", signalBinding(ctx))
	}
	if sub := s.SubRequestServices; sub != nil {
		out.Set("subRequestServices", callback(func(context.Context, []any) (any, error) { return childServices{sub()}, nil }))
	}
	if retained := s.OnRetained; retained != nil {
		out.Set("onClientDisconnectRetained", callback(func(context.Context, []any) (any, error) {
			if release := retained(); release != nil {
				return action(release), nil
			}
			return jsonx.Undefined, nil
		}))
	}
	if with := s.WithUpstreamKind; with != nil {
		out.Set("withUpstreamKind", asyncCallback(func(ctx context.Context, a []any) (v any, err error) {
			err = with(ctx, str(a[0]), func(ctx context.Context) error {
				var callErr error
				v, callErr = Call(ctx, a[1], jsonx.Undefined)
				return callErr
			})
			return
		}))
	}
	if evict := s.EvictMismatchedOutboundWebSocket; evict != nil {
		out.Set("evictMismatchedOutboundWebSocket", asyncCallback(func(_ context.Context, a []any) (any, error) {
			o := asObject(a[0])
			return jsonx.Undefined, evict(common.OutboundWebSocketDispatchTarget{UpstreamID: textField(o, "upstreamId"), UpstreamVersion: int64(integer(o.Field("upstreamVersion"))), Op: core.ProtocolOp(textField(o, "op"))})
		}))
	}
	if f := s.ExternalResourceFetcher; f != nil {
		out.Set("externalResourceFetcher", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			u, err := weburl.Parse(str(a[0]))
			if err != nil {
				return nil, err
			}
			r, err := f(ctx, u)
			if err != nil {
				return nil, err
			}
			return fetchResponse(ctx, r), nil
		}))
	}
	if x := s.LocalWebSearch; x != nil {
		out.Set("localWebSearch", searchBindings(x))
	}
	if d := s.Dump; d != nil {
		call := func(fn func(string)) callback {
			return func(_ context.Context, a []any) (any, error) { fn(str(a[0])); return jsonx.Undefined, nil }
		}
		out.Set("dump", object("httpCapture", captureBinding(d.HTTPCapture), "requestedModel", call(d.RequestedModel), "setUpstream", call(d.SetUpstream), "setUpstreamTargetApi", call(d.SetUpstreamTargetAPI), "markUpstreamAttemptError", call(d.MarkUpstreamAttemptError),
			"setTtftMs", callback(func(_ context.Context, a []any) (any, error) {
				var ms *float64
				if n, ok := jsonx.ReadFinite(a[0]); ok {
					ms = &n
				}
				d.SetTTFTMS(ms)
				return jsonx.Undefined, nil
			}),
			"frame", func(o *jsonx.Object) { d.Frame(o) }, "upstreamFrame", func(o *jsonx.Object) { d.UpstreamFrame(o) },
			"recordSentPayloadBytes", callback(func(_ context.Context, a []any) (any, error) {
				d.RecordSentPayloadBytes(int64(integer(a[0])))
				return jsonx.Undefined, nil
			}), "sentPayloadBytes", callback(func(context.Context, []any) (any, error) { return d.SentPayloadBytes(), nil })))
	}
}
func searchBindings(s *websearch.Service) *jsonx.Object {
	method := func(f func(context.Context, *websearch.ConfiguredBackend, string, *jsonx.Object) (*jsonx.Object, error)) asyncCallback {
		return func(ctx context.Context, a []any) (any, error) {
			b, err := s.ResolveBackend(ctx)
			if err != nil {
				return nil, err
			}
			return f(ctx, b, str(a[1]), asObject(a[2]))
		}
	}
	return object("loadConfig", asyncCallback(func(ctx context.Context, _ []any) (any, error) {
		v, err := s.LoadConfig(ctx)
		if err != nil {
			return nil, err
		}
		return v.Object(), nil
	}), "resolveBackend", asyncCallback(func(ctx context.Context, _ []any) (any, error) {
		b, err := s.ResolveBackend(ctx)
		if b == nil || err != nil {
			return nil, err
		}
		return object("type", b.Type, "backend", string(b.Backend)), nil
	}), "search", method(s.Search), "searchImages", method(s.SearchImages), "fetchPage", method(s.FetchPage))
}
