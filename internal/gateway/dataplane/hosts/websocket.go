package hosts

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dial"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/websearch"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type connection struct {
	ctx      context.Context
	cancel   context.CancelFunc
	inbound  *common.AsyncMessageQueue[httpx.Message]
	outbound *common.OutboundWebSocketSlot
	ready    chan struct{}

	mu     sync.Mutex
	socket gwruntime.WebSocketSocket
	closed bool
	code   int
	reason string
}

func closeSocket(socket gwruntime.WebSocketSocket, code int, reason string) {
	if closer, ok := socket.(gwruntime.WebSocketCloser); ok {
		closer.Close(code, reason)
	}
}

func (c *connection) bind(socket gwruntime.WebSocketSocket, open bool) bool {
	c.mu.Lock()
	if !c.closed && c.socket == nil {
		c.socket = socket
		close(c.ready)
	}
	closed, code, reason := c.closed, c.code, c.reason
	c.mu.Unlock()
	if open && closed {
		closeSocket(socket, code, reason)
	}
	return !closed
}

func (c *connection) close(code int, reason string) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	if code != 0 {
		c.code, c.reason = code, reason
	}
	socket := c.socket
	c.mu.Unlock()
	if code != 0 {
		closeSocket(socket, code, reason)
	}
	c.inbound.Close()
	c.cancel()
	c.outbound.CloseAll()
}

func (c *connection) handlers() gwruntime.WebSocketHandlers {
	return gwruntime.WebSocketHandlers{
		OnOpen: func(s gwruntime.WebSocketSocket) { c.bind(s, true) },
		OnMessage: func(m httpx.Message, s gwruntime.WebSocketSocket) {
			if c.bind(s, false) {
				c.inbound.Push(m)
			}
		},
		OnClose: func(httpx.CloseInfo, gwruntime.WebSocketSocket) { c.close(0, "") },
		OnError: func(error, gwruntime.WebSocketSocket) { c.close(0, "") },
	}
}

func (c *connection) produce(ctx context.Context, _ *pipeline.Scope, yield pipeline.Yield[httpx.Message]) error {
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return nil
		case step := <-c.inbound.Shift():
			if step.Done || ctx.Err() != nil {
				return nil
			}
			yield.Ok(step.Value)
		}
	}
	return nil
}

func (c *connection) pump(reader *pipeline.Reader[httpx.Message]) error {
	for {
		item, ok, err := reader.Next()
		if err != nil {
			return err
		}
		if !ok {
			c.close(1000, "")
			return nil
		}
		select {
		case <-c.ctx.Done():
			return nil
		case <-c.ready:
		}
		c.mu.Lock()
		socket, closed := c.socket, c.closed
		c.mu.Unlock()
		if closed || socket.ReadyState() != 1 {
			return nil
		}
		m := item.Value
		if m.Binary {
			m.Data = common.ToOwnedBytes(m.Data)
		}
		if socket.Send(m) != nil {
			return nil
		}
	}
}

type turnDumps struct {
	host    *pipeline.Host
	ctx     context.Context
	pending sync.WaitGroup
}

func (d *turnDumps) persist(acc *dump.DumpAccumulator, status int, h pipeline.Headers) {
	d.pending.Go(func() {
		d.host.DrainBackground()
		lines, err := h.PlainEntries()
		if err == nil {
			err = acc.WriteCaptured(d.ctx, dump.ResponseSnapshot{
				Status: &status, Headers: dumpHeaders(lines), Streamed: true, Bytes: []byte{}, PayloadBytes: acc.SentPayloadBytes(),
			})
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "[dump] archive write failed:", err)
		}
	})
}

func (d *turnDumps) drain() {
	d.host.DrainBackground()
	d.pending.Wait()
}

func (c *connection) services(r *http.Request, b *gwruntime.Bindings, options Options, rawKey string, writes *turnDumps) *common.GatewayWebSocketServices {
	location := gwruntime.GetRuntimeLocation()
	path := gwruntime.RequestPath(r)
	headers := WebHeaderPairs(requestHeaders(r))
	stores := dial.Stores{Proxies: b.Repo.Proxies, Backoffs: b.Repo.ProxyBackoffs}
	catalog := dial.NewOnDemandDialFactory(stores, &location, nil).SharedProxyCatalog
	c.outbound = common.NewOutboundWebSocketSlot(func(u *shared.UpstreamSnapshot) dial.WebSocketDialer {
		return dial.NewOnDemandDialFactory(stores, &location, catalog).WebSocketDialer(u)
	}, nil)
	search := websearch.CreateLocalWebSearchService(websearch.ServiceOptions{Store: websearch.RepoStore{Repo: b.Repo}})
	return &common.GatewayWebSocketServices{
		Reauthenticate: func(ctx context.Context) (*common.GatewayAuth, *gwruntime.AuthFailure, error) {
			auth, failure, err := gwruntime.ResolveAuthenticatedAPIKey(ctx, b.Repo, rawKey)
			if failure != nil || err != nil {
				return nil, failure, err
			}
			return &common.GatewayAuth{User: auth.User, APIKey: auth.APIKey, UpstreamIDs: auth.APIKey.UpstreamIDs, ClientSettings: auth.ClientSettings}, nil, nil
		},
		CreateTurnServices: func(turn common.TurnOptions) *common.GatewayServices {
			var d *dump.DumpAccumulator
			key := turn.Auth.APIKey
			if key.DumpRetentionSeconds != nil {
				var err error
				d, err = newDump(c.ctx, b, key, "WS", path, headers, requestBody{data: turn.RequestBytes}, turn.StartedAt)
				if err != nil {
					panic(err)
				}
			}
			return common.NewGatewayServices(common.GatewayServicesOptions{
				Auth: turn.Auth, StartedAt: turn.StartedAt, RuntimeLocation: location, Bindings: b, Dump: d,
				SharedProxyCatalog: catalog, OutboundWebSocket: c.outbound, GracefulInterrupt: turn.GracefulInterrupt,
				LocalWebSearch: search, WithUpstreamKind: options.bind(b),
			})
		},
		PersistTurnDump: writes.persist,
	}
}

func ServePipelineWebSocket(w http.ResponseWriter, r *http.Request, entry *pipeline.Compiled, options Options) error {
	if !strings.EqualFold(strings.Join(r.Header.Values("Upgrade"), ", "), "websocket") {
		return gwruntime.WriteJSON(w, r, 426, jsonx.NewObject(jsonx.M("error", "Expected Upgrade: websocket")))
	}
	upgrade := options.Resolvers.WebSocketUpgradeResolver()
	if upgrade == nil {
		return errors.New("WebSocket upgrade resolver not initialized")
	}
	key, err := gwruntime.APIKeyFromContext(r.Context())
	if err != nil {
		return err
	}
	b, err := options.Resolvers.GatewayRuntimeBindingsFromContext(r)
	if err != nil {
		return err
	}
	waitUntil, err := options.Resolvers.BackgroundSchedulerFromContext(r)
	if err != nil {
		return err
	}

	parent := context.WithoutCancel(r.Context())
	ctx, cancel := context.WithCancel(parent)
	c := &connection{ctx: ctx, cancel: cancel, inbound: common.NewAsyncMessageQueue[httpx.Message](), ready: make(chan struct{}), code: 1000}
	host := pipeline.NewHost(ctx, pipeline.HostOptions{})
	writes := &turnDumps{host: host, ctx: parent}
	services := c.services(r, b, options, key.Key, writes)
	sessionClosed := make(chan struct{})
	waitUntil(func() { <-sessionClosed; writes.drain() })

	var call *pipeline.Call
	var reader *pipeline.Reader[httpx.Message]
	finish := func() {
		c.close(0, "")
		if call != nil {
			host.Cancel(call)
		}
		if reader != nil {
			reader.Discard()
		}
		host.Close()
		close(sessionClosed)
	}
	inbound, err := pipeline.NewStream(&host.Scope, pipeline.StreamOptions{}, c.produce)
	if err != nil {
		finish()
		return err
	}
	call = host.Run(entry, pipeline.NewRecord(
		common.InboundHTTPURL.Of(requestURL(r)),
		core.InboundHTTPHeaders.Of(StripFlowayAuthHeaders(pipeline.HeadersFromHTTP(requestHeaders(r)))),
		common.InboundWSMessages.Of(inbound),
	), services)
	res, err := call.Wait()
	if err != nil {
		finish()
		return err
	}
	response := common.InboundWSResponseKey.Get(res)
	lines, err := response.Headers.PlainEntries()
	if err != nil {
		finish()
		return err
	}
	headers := make([]httpx.HeaderLine, len(lines))
	for i, p := range lines {
		headers[i] = httpx.HeaderLine{Name: p[0], Value: p[1]}
	}
	outbound := response.Messages
	go func() {
		defer finish()
		var pumpErr error
		reader, pumpErr = outbound.Open(host)
		if pumpErr == nil {
			pumpErr = c.pump(reader)
		}
		if pumpErr != nil && ctx.Err() == nil {
			fmt.Fprintln(os.Stderr, "[ws-pipeline]", pumpErr)
			c.close(1011, "Internal server error")
		}
	}()
	if err := upgrade(w, r, c.handlers(), headers); err != nil {
		c.close(0, "")
		return err
	}
	return nil
}
