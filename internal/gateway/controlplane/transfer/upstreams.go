package transfer

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	proxy "github.com/XiaoMengXinX/Floway-Go/internal/proxy/shared"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	z "github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

var legacyUpstreamPrefixes = []string{"openai:", "copilot:"}

func isLegacyUpstreamIdentity(id string) bool {
	for _, prefix := range legacyUpstreamPrefixes {
		if strings.HasPrefix(id, prefix) {
			return true
		}
	}
	return false
}

const legacyIDError = " must use a raw upstream id, not a legacy provider-prefixed identity"

var proxySchema = z.Object(
	z.F("id", nonEmptyString("id").Refine(func(v j.Value) bool {
		return !shared.IsDirectFallbackID(v.(string))
	}, "id must not be a reserved direct-transport sentinel")),
	z.F("name", nonEmptyString("name")), z.F("url", nonEmptyString("url")),
).Message("record must be an object")

func parseProxy(ctx context.Context, v j.Value) (p repo.ProxyInput, err error) {
	o, err := parseValue(ctx, proxySchema, v)
	if err != nil {
		return p, err
	}
	p.ID, p.Name, p.URL = o.Field("id").(string), o.Field("name").(string), o.Field("url").(string)
	if _, err = proxy.ParseURI(p.URL); err != nil {
		return p, fmt.Errorf("url did not parse: %w", err)
	}
	raw := v.(*j.Object).Field("dial_timeout_seconds")
	if raw != nil {
		timeout, ok := j.ReadFinite(raw)
		if !ok {
			return p, errors.New("dial_timeout_seconds must be null or a positive integer")
		}
		if math.Trunc(timeout) != timeout || timeout <= 0 {
			return p, errors.New("dial_timeout_seconds must be a positive integer")
		}
		p.DialTimeoutSeconds = &timeout
	}
	return p, nil
}

func isJSONValue(v j.Value) bool {
	switch x := v.(type) {
	case nil, string, bool:
		return true
	case j.Number:
		_, ok := j.ReadFinite(x)
		return ok
	case *j.Array:
		for _, child := range x.All() {
			if !isJSONValue(child) {
				return false
			}
		}
	case *j.Object:
		for _, child := range x.All() {
			if !isJSONValue(child) {
				return false
			}
		}
	default:
		return false
	}
	return true
}

var proxyFallbackEntrySchema = z.Object(
	z.F("id", z.String().Message("proxy_fallback_list entry .id must be a string")),
	z.F("colos", z.Array(z.String().Message("proxy_fallback_list entry .colos members must be strings")).
		Message("proxy_fallback_list entry .colos must be an array").OrUndefined()),
).Message("proxy_fallback_list entries must be objects")

func proxyFallbackList(ctx context.Context, v j.Value) ([]shared.ProxyFallbackEntry, error) {
	if v == j.Undefined {
		return []shared.ProxyFallbackEntry{}, nil
	}
	a, ok := v.(*j.Array)
	if !ok {
		return nil, errors.New("proxy_fallback_list must be an array")
	}
	entries, err := sequentialArray(a, func(v j.Value) (e shared.ProxyFallbackEntry, err error) {
		o, err := parseValue(ctx, proxyFallbackEntrySchema, v)
		if err != nil {
			return e, err
		}
		e.ID = o.Field("id").(string)
		colos, _ := o.Array("colos")
		for _, c := range colos.All() {
			e.Colos = append(e.Colos, c.(string))
		}
		return e, nil
	}, nil)
	if err != nil {
		return nil, err
	}
	return shared.NormalizeProxyFallbackList(entries), nil
}

const intervalError = "usage_refresh_interval_minutes must be a nonnegative integer"

var finiteSortOrderSchema = z.Number().Message("sort_order must be a finite number")
var upstreamFields = z.Object(
	z.F("kind", z.Custom(func(v j.Value) bool {
		k, _ := v.(string)
		return shared.IsValidUpstreamKind(k)
	}, "kind must be a valid upstream kind slug")),
	z.F("enabled", z.Boolean().Message("enabled must be a boolean")), z.F("sort_order", finiteSortOrderSchema),
	z.F("id", nonEmptyString("id").Refine(func(v j.Value) bool {
		return !isLegacyUpstreamIdentity(v.(string))
	}, "id"+legacyIDError)),
	z.F("name", nonEmptyString("name")), z.F("usage_refresh_interval_minutes", nonNegativeSafeInteger(intervalError)),
	z.F("created_at", nonEmptyString("created_at")), z.F("updated_at", nonEmptyString("updated_at")),
)

func parseUpstream(ctx context.Context, v j.Value, reg cp.Registry) (u Upstream, err error) {
	defer func() {
		var thrown *pipeline.Thrown
		if errors.As(err, &thrown) {
			message, conversionErr := cp.UpstreamErrorMessage(thrown.Value)
			if conversionErr != nil {
				err = conversionErr
				return
			}
			err = errors.New(message)
		}
	}()

	raw, err := parseRecord(v, "record must be an object")
	if err != nil {
		return u, err
	}
	for _, key := range []string{"enabled_fixes", "flag_overrides"} {
		if raw.Has(key) {
			return u, fmt.Errorf("legacy '%s' field is no longer supported; re-export from the current deployment", key)
		}
	}
	o, err := parseValue(ctx, upstreamFields, raw)
	if err != nil {
		return u, err
	}
	r := &u.Record
	r.Kind, r.ID, r.Name = o.Field("kind").(string), o.Field("id").(string), o.Field("name").(string)
	r.Enabled = o.Field("enabled").(bool)
	r.SortOrder = math.Floor(number(o, "sort_order"))
	r.UsageRefreshIntervalMinutes = number(o, "usage_refresh_interval_minutes")
	r.CreatedAt, r.UpdatedAt = o.Field("created_at").(string), o.Field("updated_at").(string)
	r.OptionOverrides, err = shared.ParseOptionOverridesWire(raw.Field("option_overrides"))
	if err != nil {
		return u, err
	}
	r.DisabledPublicModelIDs, err = shared.ParseDisabledPublicModelIDsWire(raw.Field("disabled_public_model_ids"))
	if err != nil {
		return u, err
	}
	r.ProxyFallbackList, err = proxyFallbackList(ctx, raw.Field("proxy_fallback_list"))
	if err != nil {
		return u, err
	}
	r.ModelPrefix, err = shared.NormalizeModelPrefix(raw.Field("model_prefix"))
	if err != nil {
		return u, err
	}
	r.Hue, err = shared.NormalizeUpstreamHue(raw.Field("hue"))
	if err != nil {
		return u, err
	}
	r.Config = raw.Field("config")
	state, manual := raw.Field("state"), raw.Field("manual_models")
	if registration, ok := reg.Find(r.Kind); ok {
		if validate := registration.ValidateManualModelsInput; validate != nil {
			var input cp.ManualModelsInput
			input, err = validate(manual, true)
			u.ManualModels, u.RawManualModels = input.Models, input.Raw
		} else if validate := registration.ValidateManualModels; validate != nil {
			u.ManualModels, err = validate(manual)
		}
		if err != nil {
			return u, err
		}
		if normalize := registration.NormalizeImportState; normalize != nil {
			r.State, err = normalize(state)
			if err != nil {
				return u, err
			}
		}
		normalize := registration.NormalizeImportConfig
		if normalize == nil {
			normalize = registration.NormalizeConfig
		}
		r.Config, err = normalize(r)
		return u, err
	}
	if !isJSONValue(r.Config) {
		return u, errors.New("config must be a valid JSON value")
	}
	r.Config = j.Clone(r.Config)
	if state != j.Undefined {
		if !isJSONValue(state) {
			return u, errors.New("state must be a valid JSON value")
		}
		r.State = j.Clone(state)
	}
	if manual != j.Undefined {
		u.ManualModels, err = shared.ModelsField(manual, r.Kind)
	}
	return u, err
}

func byKind(ctx context.Context, n int, kindAt func(int) string, lease catalog.WithUpstreamKind, visit func(context.Context, int) error) error {
	return byKindBatch(ctx, n, kindAt, lease, func(ctx context.Context, _ string, indices []int) error {
		for _, i := range indices {
			if err := visit(ctx, i); err != nil {
				return err
			}
		}
		return nil
	})
}

// Keep each kind in one lease while retaining the payload's original indexes.
func byKindBatch(ctx context.Context, n int, kindAt func(int) string, lease catalog.WithUpstreamKind, visit func(context.Context, string, []int) error) error {
	groups := map[string][]int{}
	var order []string
	for i := range n {
		k := kindAt(i)
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], i)
	}
	for _, kind := range order {
		run := func(ctx context.Context) error {
			return visit(ctx, kind, groups[kind])
		}
		var err error
		if lease != nil && kind != "" {
			err = lease(ctx, kind, run)
		} else {
			err = run(ctx)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

type importLeaseError struct{ error }

func (e importLeaseError) Unwrap() error { return e.error }

func parseUpstreamsCollection(ctx context.Context, o *j.Object, registry cp.Registry, lease catalog.WithUpstreamKind) ([]Upstream, error) {
	a, ok := o.Array("upstreams")
	if lease == nil || !ok {
		return parseCollection(o, "upstreams", false, func(v j.Value) (Upstream, error) { return parseUpstream(ctx, v, registry) })
	}
	out := make([]Upstream, a.Len())
	first := a.Len()
	var failure error
	err := byKind(ctx, a.Len(), func(i int) string {
		obj, _ := a.At(i).(*j.Object)
		kind, _ := obj.String("kind")
		if !shared.IsValidUpstreamKind(kind) {
			return ""
		}
		return kind
	}, lease, func(ctx context.Context, i int) error {
		u, err := parseUpstream(ctx, a.At(i), registry)
		if err != nil && i < first {
			first = i
			failure = fmt.Errorf("invalid upstreams at index %d: %w", i, err)
		}
		out[i] = u
		return nil
	})
	if err != nil {
		return nil, importLeaseError{err}
	}
	return out, failure
}
