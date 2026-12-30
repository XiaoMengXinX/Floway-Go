// Package transfer implements the administrator backup and restore routes.
package transfer

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	ac "github.com/XiaoMengXinX/Floway-Go/internal/gateway/accesscontrol"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/schemas"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/settings"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/websearch"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	z "github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

type Upstream struct {
	Record       shared.UpstreamRecord
	ManualModels []shared.ModelConfig
}

type Data struct {
	Users               []*repo.User
	ExternalIdentities  []*repo.ExternalIdentity
	Passkeys            []*repo.Passkey
	UserPreferences     []repo.UserPreferencesRecord
	Groups              []repo.GroupWithMembers
	AccessRecords       []ac.AccessRecordInput
	APIKeys             []*repo.APIKey
	Upstreams           []Upstream
	Proxies             []repo.ProxyInput
	Usage               []contracts.UsageRecord
	SearchUsage         []contracts.WebSearchUsageRecord
	UpstreamMetrics     []contracts.UpstreamMetricRecord
	PerformanceIncluded bool
	SearchConfig        contracts.WebSearchConfig
	SiteSettings        repo.SiteSettings
	SingleSignOn        repo.SingleSignOnSettings
	ClientSettings      []repo.ClientSettingsRecord
	Performance         []*contracts.PerformanceMetricsRecord
}

func parseValue(ctx context.Context, schema z.Schema, v j.Value) (*j.Object, error) {
	parsed, err := z.Parse(ctx, schema, v)
	if e, ok := err.(*z.Error); ok {
		return nil, errors.New(e.FirstMessage())
	}
	if err != nil {
		return nil, err
	}
	return parsed.(*j.Object), nil
}

func parseRecord(v j.Value, msg string) (*j.Object, error) {
	o, ok := v.(*j.Object)
	if !ok {
		return nil, errors.New(msg)
	}
	return o.ShallowCopy(), nil
}

func objectIncludingArray(v j.Value, msg string) (*j.Object, error) {
	if _, ok := v.(*j.Array); ok {
		return j.NewObject(), nil
	}
	return parseRecord(v, msg)
}

func nonEmptyString(f string) z.StringType {
	return z.String().Message(f+" must be a string").Trim().Min(1, f+" must be a non-empty string")
}

func nonEmptyWithError(msg string) z.StringType { return z.String().Message(msg).Min(1, msg) }

func nullableString(f string) z.Schema {
	return z.String().Message(f + " must be null or an ISO string").Nullable()
}

func importID(v j.Value) (int64, bool) {
	n, ok := j.ReadFinite(v)
	if !ok || n < 1 || math.Trunc(n) != n {
		return 0, false
	}
	// Positive IDs leave negative keys available for lossless reference checks
	// and wire output. Restore rejects these keys at the SQLite write boundary.
	if n >= 1<<63 {
		return -int64(math.Float64bits(n)), true
	}
	return int64(n), true
}

func importNumber(id int64) j.Number {
	if id < 0 {
		return j.Float(math.Float64frombits(uint64(-id)))
	}
	return j.Float(float64(id))
}

func idText(id int64) string { return importNumber(id).String() }

func positiveInteger(f string) z.Schema {
	return z.Custom(func(v j.Value) bool { _, ok := importID(v); return ok }, f+" must be a positive integer")
}

func nonNegativeSafeInteger(msg string) z.NumberType {
	return z.Number().Message(msg).Int(msg).NonNegative(msg)
}

func integer(o *j.Object, key string) int64 {
	n, _ := j.ReadSafeInteger(o.Field(key))
	return n
}

func number(o *j.Object, key string) float64 {
	n, _ := o.Number(key)
	return n.Float64()
}

func optionalString(v j.Value) *string {
	s, ok := v.(string)
	if !ok {
		return nil
	}
	return &s
}

func sequentialArray[T any](raw *j.Array, parse func(j.Value) (T, error), recordError func(int, error) error) ([]T, error) {
	out := make([]T, raw.Len())
	for i, v := range raw.All() {
		item, err := parse(v)
		if err != nil {
			if recordError != nil {
				err = recordError(i, err)
			}
			return nil, err
		}
		out[i] = item
	}
	return out, nil
}

func parseCollection[T any](o *j.Object, label string, optional bool, parse func(j.Value) (T, error)) ([]T, error) {
	v := o.Field(label)
	if optional && v == j.Undefined {
		return []T{}, nil
	}
	a, ok := v.(*j.Array)
	if !ok {
		if label == "performance" {
			return nil, errors.New("invalid performance: performance must be an array when included")
		}
		return nil, fmt.Errorf("invalid %s: %s must be an array", label, label)
	}
	if label == "performance" {
		label += " record"
	}
	return sequentialArray(a, parse, func(i int, err error) error { return fmt.Errorf("invalid %s at index %d: %w", label, i, err) })
}

func uniqueIDs[T any](items []T, collection, label string, id func(T) string) error {
	seen := make(map[string]int, len(items))
	for i, item := range items {
		key := id(item)
		if prior, ok := seen[key]; ok {
			return fmt.Errorf("invalid %s: duplicate %s id %s at indexes %d and %d", collection, label, key, prior, i)
		}
		seen[key] = i
	}
	return nil
}

var siteSettingsSchema = z.StrictObject(
	z.F("siteName", z.String().Refine(func(v j.Value) bool { return j.UTF16Len(v.(string)) <= schemas.SiteNameMaxLength }, "Too big: expected string to have <=64 characters").Nullable()),
	z.F("publicOrigin", schemas.PublicOriginSchema),
	z.F("offloadLargeRequestFields", z.Boolean().Nullable()),
)

// ParseImportData validates references only after parsing the corresponding collections.
func ParseImportData(ctx context.Context, value j.Value, registry cp.Registry, lease catalog.WithUpstreamKind) (*Data, error) {
	o, err := parseRecord(value, "data is required")
	if err != nil {
		return nil, err
	}
	d := &Data{}
	p := identityParser{
		ctx: ctx, users: map[int64]bool{}, groups: map[int64]bool{}, prefs: map[int64]bool{},
		keys: map[string]bool{}, settings: map[string]bool{},
	}
	d.APIKeys, err = parseCollection(o, "apiKeys", false, p.apiKey)
	if err != nil {
		return nil, err
	}
	d.Users, err = parseCollection(o, "users", false, p.user)
	if err != nil {
		return nil, err
	}
	if !p.users[1] {
		return nil, errors.New("invalid users: payload must include user 1 (the primary administrator)")
	}
	bound := map[int64]bool{}
	d.ExternalIdentities, err = parseExternalIdentities(ctx, o, d.Users, bound)
	if err != nil {
		return nil, err
	}
	d.Passkeys, err = parsePasskeys(ctx, o, p.users, bound)
	if err != nil {
		return nil, err
	}
	d.UserPreferences, err = parseCollection(o, "userPreferences", true, p.preferences)
	if err != nil {
		return nil, err
	}
	d.Groups, err = parseCollection(o, "groups", false, p.group)
	if err != nil {
		return nil, err
	}
	for i, g := range d.Groups {
		for _, id := range g.MemberIDs {
			if !p.users[id] {
				return nil, fmt.Errorf("invalid groups at index %d: member user %s does not match any user in the payload", i, idText(id))
			}
		}
	}
	d.AccessRecords, err = parseCollection(o, "accessRecords", false, func(v j.Value) (ac.AccessRecordInput, error) {
		raw, err := parseValue(ctx, schemas.AccessRecordBody, v)
		if err != nil {
			return ac.AccessRecordInput{}, err
		}
		return ac.RecordInputOf(raw), nil
	})
	if err != nil {
		return nil, err
	}
	for i, a := range d.AccessRecords {
		principal := a.Principal
		ids := p.users
		if principal.Kind == ac.GroupPrincipal {
			ids = p.groups
		}
		if !ids[principal.ID] {
			return nil, fmt.Errorf("invalid accessRecords at index %d: principal %s %s does not match the payload", i, principal.Kind, idText(principal.ID))
		}
	}
	for i, k := range d.APIKeys {
		if !p.users[k.UserID] {
			return nil, fmt.Errorf("invalid apiKeys at index %d: user_id %s does not match any user in the payload", i, idText(k.UserID))
		}
	}
	d.ClientSettings, err = parseCollection(o, "clientSettings", true, p.clientSettings)
	if err != nil {
		return nil, err
	}
	m := monitoringParser{ctx}
	d.Usage, err = parseCollection(o, "usage", false, m.usage)
	if err != nil {
		return nil, err
	}
	d.Upstreams, err = parseUpstreamsCollection(ctx, o, registry, lease)
	if err != nil {
		return nil, err
	}
	if err = uniqueIDs(d.Upstreams, "upstreams", "upstream", func(u Upstream) string { return u.Record.ID }); err != nil {
		return nil, err
	}
	d.Proxies, err = parseCollection(o, "proxies", true, func(v j.Value) (repo.ProxyInput, error) { return parseProxy(ctx, v) })
	if err != nil {
		return nil, err
	}
	if err = uniqueIDs(d.Proxies, "proxies", "proxy", func(p repo.ProxyInput) string { return p.ID }); err != nil {
		return nil, err
	}
	d.SearchUsage, err = parseCollection(o, "searchUsage", false, m.searchUsage)
	if err != nil {
		return nil, err
	}
	d.UpstreamMetrics, err = parseCollection(o, "upstreamMetrics", false, m.upstreamMetric)
	if err != nil {
		return nil, err
	}
	d.SearchConfig, err = websearch.ParseWebSearchConfigStrict(o.Field("searchConfig"))
	if err != nil {
		return nil, fmt.Errorf("invalid searchConfig: %w", err)
	}
	site, err := parseValue(ctx, siteSettingsSchema, o.Field("siteSettings"))
	if err != nil {
		return nil, fmt.Errorf("invalid siteSettings: %w", err)
	}
	name, _ := site.String("siteName")
	if name = j.Trim(name); name != "" {
		d.SiteSettings.SiteName = &name
	}
	d.SiteSettings.PublicOrigin = optionalString(site.Field("publicOrigin"))
	if enabled, ok := site.Bool("offloadLargeRequestFields"); ok {
		d.SiteSettings.OffloadLargeRequestFields = &enabled
	}
	d.SingleSignOn, err = settings.ParseSingleSignOn(ctx, o.Field("singleSignOn"))
	if err != nil {
		return nil, fmt.Errorf("invalid singleSignOn: %w", err)
	}
	if d.SingleSignOn.Enabled {
		if d.SiteSettings.PublicOrigin == nil {
			return nil, errors.New("invalid singleSignOn: External URL must be configured in siteSettings while single sign-on is enabled")
		}
		active := make(map[int64]bool, len(d.Groups))
		for _, g := range d.Groups {
			active[g.ID] = g.DeletedAt == nil
		}
		var missing []string
		for _, id := range d.SingleSignOn.DefaultGroupIDs {
			if !active[id] {
				missing = append(missing, idText(id))
			}
		}
		if len(missing) > 0 {
			return nil, fmt.Errorf("invalid singleSignOn: default groups %s do not match any active group in the payload", strings.Join(missing, ", "))
		}
	}
	var ok bool
	d.PerformanceIncluded, ok = o.Bool("performanceIncluded")
	if !ok {
		return nil, errors.New("performanceIncluded must be a boolean")
	}
	if !d.PerformanceIncluded && o.Has("performance") {
		return nil, errors.New("performance must be omitted unless performanceIncluded is true")
	}
	if d.PerformanceIncluded {
		d.Performance, err = parseCollection(o, "performance", false, m.performance)
		if err != nil {
			return nil, err
		}
	}
	return d, nil
}
