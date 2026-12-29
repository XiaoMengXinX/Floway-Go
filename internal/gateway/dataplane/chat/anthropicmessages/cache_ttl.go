package anthropicmessages

import (
	"context"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

const extendedCacheBeta = "extended-cache-ttl-2025-04-11"

type cacheRewrite struct {
	ttl  string
	seen bool
}

type mapMode int

const (
	mapIfArray mapMode = iota
	mapIfPresent
	mapRequired
)

func mapIfChanged(o *j.Object, key string, mode mapMode, f func(*j.Object) (*j.Object, error)) (*j.Object, error) {
	value := o.Field(key)
	if mode == mapIfPresent && value == j.Undefined {
		return o, nil
	}
	items, ok := value.(*j.Array)
	if !ok {
		if mode == mapIfArray {
			return o, nil
		}
		switch value {
		case nil:
			return nil, j.TypeErrorf("Cannot read properties of null (reading 'map')")
		case j.Undefined:
			return nil, j.TypeErrorf("Cannot read properties of undefined (reading 'map')")
		}
		return nil, j.TypeErrorf("items.map is not a function")
	}
	out := items
	for i, v := range items.Items() {
		b := object(v)
		if b == nil {
			continue
		}
		next, err := f(b)
		if err != nil {
			return nil, err
		}
		if next != b {
			if out == items {
				out = items.ShallowCopy()
			}
			out.Set(i, next)
		}
	}
	if out == items {
		return o, nil
	}
	return with(o, key, out), nil
}

func (r *cacheRewrite) ephemeral(c *j.Object) *j.Object {
	if c.Field("type") != "ephemeral" {
		return c
	}
	r.seen = true
	if r.ttl == "1h" && c.Field("ttl") != "1h" {
		return with(c, "ttl", "1h")
	}
	if r.ttl == "5m" && c.Has("ttl") {
		return with(c, "ttl", j.Undefined)
	}
	return c
}

func (r *cacheRewrite) block(b *j.Object) *j.Object {
	c := child(b, "cache_control")
	if next := r.ephemeral(c); next != c {
		return with(b, "cache_control", next)
	}
	return b
}

func (r *cacheRewrite) messageBlock(b *j.Object) (*j.Object, error) {
	b = r.block(b)
	if b.Field("type") == "tool_result" {
		next, err := mapIfChanged(b, "content", mapIfArray, func(c *j.Object) (*j.Object, error) { return r.block(c), nil })
		if err != nil {
			return nil, err
		}
		b = next
	}
	return b, nil
}

func overrideCacheTTL(payload *j.Object, beta []string, ttl string) (*j.Object, []string, error) {
	if ttl == "off" {
		return payload, beta, nil
	}
	r := cacheRewrite{ttl: ttl}
	payload = r.block(payload)
	plain := func(b *j.Object) (*j.Object, error) { return r.block(b), nil }
	var err error
	if payload, err = mapIfChanged(payload, "tools", mapIfPresent, plain); err != nil {
		return nil, nil, err
	}
	if payload, err = mapIfChanged(payload, "system", mapIfArray, plain); err != nil {
		return nil, nil, err
	}
	if payload, err = mapIfChanged(payload, "messages", mapRequired, func(m *j.Object) (*j.Object, error) {
		next, err := mapIfChanged(m, "content", mapIfArray, func(b *j.Object) (*j.Object, error) { return r.messageBlock(b) })
		if err != nil {
			return nil, err
		}
		return next, nil
	}); err != nil {
		return nil, nil, err
	}
	if ttl == "1h" && r.seen && !slices.Contains(beta, extendedCacheBeta) {
		beta = append(slices.Clip(beta), extendedCacheBeta)
	}
	return payload, beta, nil
}

var cacheStage = p.MustStep(p.StepDef{Name: "gateway:anthropic-messages:override-cache-ttl", Request: p.Edge{Needs: betaFields, Provides: betaFields},
	Execute: func(_ context.Context, req p.Record, s *p.StepScope) (p.Record, error) {
		orig, flags := core.ObjectPayload.Get(req), core.AnthropicBeta.Get(req)
		payload, beta, err := overrideCacheTTL(orig, flags, p.ServicesOf[*common.GatewayServices](s).Auth.ClientSettings.AnthropicMessagesCacheTTL.Value)
		if err != nil {
			return p.Record{}, err
		}
		if payload != orig || len(beta) != len(flags) {
			req = req.With(core.ObjectPayload.Of(payload), core.AnthropicBeta.Of(beta))
		}
		return s.Next(req).Wait()
	}})
