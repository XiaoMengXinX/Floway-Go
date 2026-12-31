package gwruntime

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/google/uuid"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/logcapture"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

// ClientSignal forwards disconnects until stop is called. Stop before the
// handler returns, since net/http also cancels successful requests on return.
func ClientSignal(ctx context.Context) (context.Context, context.CancelCauseFunc, func() bool) {
	client, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	forward := func() { cancel(context.Cause(ctx)) }
	stop := context.AfterFunc(ctx, forward)
	if ctx.Err() != nil {
		forward()
	}
	return client, cancel, stop
}

type bindingsKey struct{}

// WithBindings attaches per-request gateway dependencies to a context.
func WithBindings(ctx context.Context, b *Bindings) context.Context {
	return context.WithValue(ctx, bindingsKey{}, b)
}

// BindingsFromContext returns the gateway dependencies attached by WithBindings.
func BindingsFromContext(ctx context.Context) (*Bindings, bool) {
	b, ok := ctx.Value(bindingsKey{}).(*Bindings)
	return b, ok
}

type Bindings struct {
	Repo                    *repo.Repo
	FileStore               platform.FileStore
	ImageProcessor          platform.ImageProcessor
	ExternalResourceFetcher platform.ExternalResourceFetcher
	DumpStore               dump.DumpStore
	DumpBroker              dump.DumpBroker
	PluginSDKAssets         PluginSDKAssetStore
}

type PluginSDKAssetStore interface {
	// ReadAsset returns nil for a missing asset.
	ReadAsset(ctx context.Context, relPath string) ([]byte, error)
}

type WebSocketSocket interface {
	ReadyState() int
	Send(httpx.Message) error
}

type WebSocketCloser interface {
	Close(code int, reason string) error
}

type WebSocketHandlers struct {
	OnOpen    func(WebSocketSocket)
	OnMessage func(httpx.Message, WebSocketSocket)
	OnClose   func(httpx.CloseInfo, WebSocketSocket)
	OnError   func(error, WebSocketSocket)
}

type WebSocketUpgrade func(w http.ResponseWriter, r *http.Request, handlers WebSocketHandlers, headers []httpx.HeaderLine) error

// Resolvers are supplied when constructing the application. Bindings and the
// background scheduler are resolved per request.
type Resolvers struct {
	Background func(*http.Request) platform.BackgroundScheduler
	Bindings   func(*http.Request) *Bindings
	Upgrade    WebSocketUpgrade
}

func (rs Resolvers) BackgroundSchedulerFromContext(r *http.Request) (platform.BackgroundScheduler, error) {
	if rs.Background == nil {
		return nil, errors.New("Background scheduler resolver not initialized — call initBackgroundSchedulerResolver() first")
	}
	return rs.Background(r), nil
}

func (rs Resolvers) GatewayRuntimeBindingsFromContext(r *http.Request) (*Bindings, error) {
	if rs.Bindings == nil {
		return nil, errors.New("GatewayRuntimeBindings resolver not initialized — call initGatewayRuntimeBindingsResolver() at platform startup")
	}
	return rs.Bindings(r), nil
}

func (rs Resolvers) WebSocketUpgradeResolver() WebSocketUpgrade { return rs.Upgrade }

func errorText(err error) string {
	name := "Error"
	if named, ok := err.(interface{ ErrorName() string }); ok {
		name = named.ErrorName()
	}
	if err.Error() == "" {
		return name
	}
	return name + ": " + err.Error()
}

// RunBackground keeps request values available after the handler has returned.
func RunBackground(ctx context.Context, schedule platform.BackgroundScheduler, work func(context.Context) error) {
	schedule(func() {
		if err := work(context.WithoutCancel(ctx)); err != nil {
			if !logcapture.Record("error", "[background]", err) {
				fmt.Fprintln(os.Stderr, "[background]", errorText(err))
			}
		}
	})
}

func GetRuntimeLocation() string {
	location := platform.EnvOr("RUNTIME_LOCATION", "")
	if location == "" {
		return "LOCAL"
	}
	return cases.Upper(language.Und).String(location)
}

func GetRuntimeInfo() contracts.RuntimeInfo {
	return contracts.RuntimeInfo{Kind: string(platform.GetRuntimeKind()), RuntimeLocation: GetRuntimeLocation()}
}

func ShortID(prefix string) string { return ShortIDFromUUID(prefix, uuid.NewString()) }

func ShortIDFromUUID(prefix, id string) string {
	return prefix + "_" + strings.ReplaceAll(id, "-", "")[:24]
}
