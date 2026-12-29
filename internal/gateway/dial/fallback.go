// Package dial selects a direct or proxied transport for an upstream.
package dial

import (
	"context"
	"fmt"
	"log"
	"slices"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type BackoffStore interface {
	ListForUpstream(context.Context, string) ([]repo.ProxyBackoff, error)
	RecordDialSuccess(context.Context, string, string) error
	RecordDialFailure(context.Context, string, string, string, repo.ProxyDialBackoffPolicy) error
}

var proxyDialBackoffPolicy = repo.ProxyDialBackoffPolicy{InitialDelaySeconds: 60, MaxDelaySeconds: 3600}

type FallbackConfig struct {
	Backoffs        BackoffStore
	UpstreamID      *string
	FallbackList    []shared.ProxyFallbackEntry
	RuntimeLocation *string
	Catalog         *ProxyCatalog
	SocketDial      func() platform.SocketDial
	Now             func() time.Time
	Warn            func(string, error)
}

type FallbackPlan struct {
	List           []string
	HasDirectFetch bool
}

func EntryMatchesColo(entry shared.ProxyFallbackEntry, location *string) bool {
	return entry.Colos == nil || location != nil && slices.Contains(entry.Colos, *location)
}

func ResolveFallbackPlan(list []shared.ProxyFallbackEntry, location *string) FallbackPlan {
	var plan FallbackPlan
	for _, entry := range list {
		if EntryMatchesColo(entry, location) {
			plan.List = append(plan.List, entry.ID)
			if entry.ID == shared.DirectFetchID {
				plan.HasDirectFetch = true
			}
		}
	}
	if len(plan.List) == 0 {
		plan.List = []string{shared.DirectConnectID}
	}
	return plan
}

type Handlers[T any] struct {
	DirectFetch   func() (T, error)
	DirectConnect func(platform.SocketDial) (T, error)
	Proxied       func(ProxyEntry, platform.SocketDial) (T, error)
}

// RunTwoPassDial keeps the order within each pass, including repeated IDs.
func RunTwoPassDial[T any](ctx context.Context, cfg FallbackConfig, plan FallbackPlan, h Handlers[T]) (T, error) {
	var zero T
	var skipped map[string]bool
	if cfg.UpstreamID != nil && slices.ContainsFunc(plan.List, isProxy) {
		// The signal applies to the transport. Even a pre-canceled call tries the first entry.
		rows, err := cfg.Backoffs.ListForUpstream(context.WithoutCancel(ctx), *cfg.UpstreamID)
		if err != nil {
			return zero, err
		}
		now := cfg.Now
		if now == nil {
			now = time.Now
		}
		seconds := now().Unix()
		skipped = make(map[string]bool, len(rows))
		for _, row := range rows {
			if row.ExpiresAt > seconds {
				skipped[row.ProxyID] = true
			}
		}
	}
	var failures []error
	for _, second := range []bool{false, true} {
		for _, id := range plan.List {
			if skipped[id] != second {
				continue
			}
			value, err, advance := tryEntry(ctx, cfg, plan, id, h)
			if !advance {
				return value, err
			}
			failures = append(failures, err)
		}
	}
	if len(failures) == 1 {
		return zero, failures[0]
	}
	return zero, &httpx.AggregateError{Message: "all proxies failed at the dial layer", Errors: failures}
}

func isProxy(id string) bool { return !shared.IsDirectFallbackID(id) }

type connectFallback interface {
	ShouldConnectErrorFallbackToFetch(cause error) bool
}

func tryEntry[T any](ctx context.Context, cfg FallbackConfig, plan FallbackPlan, id string, h Handlers[T]) (value T, err error, advance bool) {
	var socket platform.SocketDial
	switch id {
	case shared.DirectFetchID:
		value, err = h.DirectFetch()
	case shared.DirectConnectID:
		socket = cfg.SocketDial()
		value, err = h.DirectConnect(socket)
	default:
		entry, ok := cfg.Catalog.Lookup(id)
		if !ok {
			return value, &proxy.DialError{Stage: proxy.StageConfig, Message: unknownProxy(id)}, true
		}
		value, err = h.Proxied(entry, cfg.SocketDial())
		if err == nil && cfg.UpstreamID != nil {
			cfg.record(ctx, id, nil)
		}
	}
	if err == nil || ctx.Err() != nil {
		return value, err, false
	}
	if source := httpx.FindBodySourceError(err); source != nil {
		return value, source, false
	}
	if _, ok := err.(*httpx.UpgradeRejectedError); ok {
		return value, err, false
	}
	if id == shared.DirectFetchID {
		return value, err, true
	}
	failure, ok := err.(*proxy.DialError)
	if !ok {
		return value, err, false
	}
	if id == shared.DirectConnectID {
		if predicate, ok := socket.(connectFallback); ok && failure.Stage == proxy.StageTCPConnect && !plan.HasDirectFetch && predicate.ShouldConnectErrorFallbackToFetch(failure.Cause) {
			value, err = h.DirectFetch()
			return value, err, false
		}
	} else if cfg.UpstreamID != nil {
		cfg.record(ctx, id, failure)
	}
	return value, err, true
}

func unknownProxy(id string) string { return "unknown proxy id in fallback list: " + id }

func (cfg FallbackConfig) record(ctx context.Context, id string, failure *proxy.DialError) {
	ctx = context.WithoutCancel(ctx)
	upstream := *cfg.UpstreamID
	var err error
	action := "clear"
	if failure == nil {
		err = cfg.Backoffs.RecordDialSuccess(ctx, id, upstream)
	} else {
		action = "persist"
		message := fmt.Sprintf("[%s] %s", failure.Stage, failure.Message)
		err = cfg.Backoffs.RecordDialFailure(ctx, id, upstream, message, proxyDialBackoffPolicy)
	}
	if err != nil {
		message := fmt.Sprintf("failed to %s proxy backoff for %s/%s:", action, id, upstream)
		if cfg.Warn != nil {
			cfg.Warn(message, err)
		} else {
			log.Println(message, err)
		}
	}
}

// RunUpstreamTransport classifies failures up to the response head.
func RunUpstreamTransport[T any](ctx context.Context, run func() (T, error)) (T, error) {
	value, err := run()
	if err == nil {
		return value, nil
	}
	if source := httpx.FindBodySourceError(err); source != nil {
		return value, source
	}
	switch err.(type) {
	case *proxy.DialError, *httpx.UpgradeRejectedError:
		return value, err
	}
	if ctx.Err() != nil || httpx.IsFailoverTransportError(err) {
		return value, err
	}
	return value, httpx.NewTransportError(err)
}
