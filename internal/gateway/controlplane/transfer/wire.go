package transfer

import (
	ac "github.com/XiaoMengXinX/Floway-Go/internal/gateway/accesscontrol"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/settings"
	common "github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func array[T any](items []T, object func(T) *j.Object) *j.Array {
	a := j.NewArray()
	for _, item := range items {
		a.Append(object(item))
	}
	return a
}

func stringsArray(ss []string) *j.Array {
	a := j.NewArray()
	for _, s := range ss {
		a.Append(s)
	}
	return a
}

func nullable[T string | float64 | int64 | bool](p *T) j.Value {
	if p == nil {
		return nil
	}
	switch n := any(*p).(type) {
	case float64:
		return j.Float(n)
	case int64:
		return j.Int(n)
	default:
		return n
	}
}

func keyObject(k *repo.APIKey, id func(int64) j.Number) *j.Object {
	o := j.NewObject(j.M("id", k.ID), j.M("userId", id(k.UserID)), j.M("name", k.Name),
		j.M("key", k.Key), j.M("serverSecret", k.ServerSecret), j.M("createdAt", k.CreatedAt))
	if k.LastUsedAt != nil {
		o.Set("lastUsedAt", *k.LastUsedAt)
	}
	o.Set("enabled", k.Enabled)
	var ids j.Value
	if k.UpstreamIDs != nil {
		ids = stringsArray(k.UpstreamIDs)
	}
	o.Set("upstreamIds", ids)
	o.Set("deletedAt", nullable(k.DeletedAt))
	o.Set("dumpRetentionSeconds", nullable(k.DumpRetentionSeconds))
	return o
}

func upstreamObject(u Upstream) *j.Object {
	r := u.Record
	var prefix j.Value
	if r.ModelPrefix != nil {
		prefix = r.ModelPrefix.Object()
	}
	record := j.NewObject(j.M("id", r.ID), j.M("kind", r.Kind), j.M("name", r.Name), j.M("enabled", r.Enabled),
		j.M("usageRefreshIntervalMinutes", j.Float(r.UsageRefreshIntervalMinutes)), j.M("sortOrder", j.Float(r.SortOrder)),
		j.M("createdAt", r.CreatedAt), j.M("updatedAt", r.UpdatedAt), j.M("optionOverrides", r.OptionOverrides),
		j.M("disabledPublicModelIds", stringsArray(r.DisabledPublicModelIDs)), j.M("proxyFallbackList", array(r.ProxyFallbackList, shared.ProxyFallbackEntry.Object)),
		j.M("modelPrefix", prefix), j.M("hue", j.Float(r.Hue)), j.M("config", r.Config), j.M("state", r.State))
	o := j.NewObject(j.M("record", record))
	if u.RawManualModels != nil {
		o.Set("manualModels", *u.RawManualModels)
	} else if u.ManualModels != nil {
		o.Set("manualModels", array(u.ManualModels, func(model shared.ModelConfig) *j.Object { return model }))
	}
	return o
}

func performanceObject(r *contracts.PerformanceMetricsRecord, export bool) *j.Object {
	o := j.NewObject(j.M("hour", r.Hour), j.M("keyId", r.KeyID), j.M("model", r.Model), j.M("upstream", r.Upstream))
	if export {
		o.Set("operation", string(r.Operation))
	}
	o.Set("runtimeLocation", r.RuntimeLocation)
	o.Set("requests", j.Int(r.Requests))
	o.Set("ttftSamplesOk", j.Int(r.TTFTSamplesOK))
	o.Set("errorsWithOutput", j.Int(r.ErrorsWithOutput))
	o.Set("errorsNoOutput", j.Int(r.ErrorsNoOutput))
	o.Set("neutral", j.Int(r.Neutral))
	o.Set("tpotSamples", j.Int(r.TPOTSamples))
	o.Set("ttftMsSum", j.Float(r.TTFTMSSum))
	o.Set("tpotUsSum", j.Float(r.TPOTUSSum))
	if !export {
		o.Set("operation", string(r.Operation))
	}
	o.Set("buckets", array(r.Buckets, func(b contracts.PerformanceBucketRow) *j.Object {
		return j.NewObject(j.M("metric", b.Metric), j.M("lower", j.Float(b.Lower)), j.M("upper", nullable(b.Upper)), j.M("count", j.Float(b.Count)))
	}))
	return o
}

// Object returns the normalized values produced by ParseImportData.
func (d *Data) Object() *j.Object { return d.wire(nil) }

func (d *Data) wire(exportedUpstreams *j.Array) *j.Object {
	export := exportedUpstreams != nil
	id := importNumber
	if export {
		id = j.Int
	}
	o := j.NewObject()
	o.Set("users", array(d.Users, func(u *repo.User) *j.Object {
		user := j.NewObject(j.M("id", id(u.ID)), j.M("username", u.Username), j.M("email", nullable(u.Email)), j.M("passwordHash", nullable(u.PasswordHash)), j.M("isAdmin", u.IsAdmin))
		if export {
			user.Set("createdAt", u.CreatedAt)
		}
		user.Set("deletedAt", nullable(u.DeletedAt))
		if !export {
			user.Set("createdAt", u.CreatedAt)
		}
		return user
	}))
	o.Set("externalIdentities", array(d.ExternalIdentities, func(e *repo.ExternalIdentity) *j.Object {
		return j.NewObject(j.M("issuer", e.Issuer), j.M("subject", e.Subject), j.M("userId", id(e.UserID)),
			j.M("providerUsername", e.ProviderUsername), j.M("idTokenClaims", e.IDTokenClaims), j.M("createdAt", e.CreatedAt))
	}))
	o.Set("passkeys", array(d.Passkeys, func(k *repo.Passkey) *j.Object {
		return j.NewObject(j.M("id", k.ID), j.M("userId", id(k.UserID)), j.M("name", k.Name), j.M("publicKey", k.PublicKey),
			j.M("counter", j.Int(k.Counter)), j.M("deviceType", k.DeviceType), j.M("backedUp", k.BackedUp), j.M("transports", stringsArray(k.Transports)),
			j.M("aaguid", k.AAGUID), j.M("createdAt", k.CreatedAt), j.M("lastUsedAt", nullable(k.LastUsedAt)))
	}))
	o.Set("userPreferences", array(d.UserPreferences, func(p repo.UserPreferencesRecord) *j.Object {
		return j.NewObject(j.M("userId", id(p.UserID)), j.M("preferences", p.Preferences.Object()))
	}))
	o.Set("groups", array(d.Groups, func(g repo.GroupWithMembers) *j.Object {
		group := common.GroupObject(&g.Group)
		group.Set("id", id(g.ID))
		members := j.NewArray()
		for _, member := range g.MemberIDs {
			members.Append(id(member))
		}
		group.Set("memberIds", members)
		return group
	}))
	o.Set("accessRecords", array(d.AccessRecords, func(a ac.AccessRecordInput) *j.Object {
		return j.NewObject(j.M("principal", a.Principal.Object()), j.M("scope", a.Scope.Object()), j.M("sortOrder", j.Float(a.SortOrder)), j.M("values", a.Values))
	}))
	o.Set("apiKeys", array(d.APIKeys, func(k *repo.APIKey) *j.Object { return keyObject(k, id) }))
	if !export {
		exportedUpstreams = array(d.Upstreams, upstreamObject)
	}
	o.Set("upstreams", exportedUpstreams)
	o.Set("proxies", array(d.Proxies, func(p repo.ProxyInput) *j.Object {
		return j.NewObject(j.M("id", p.ID), j.M("name", p.Name), j.M("url", p.URL), j.M("dial_timeout_seconds", nullable(p.DialTimeoutSeconds)))
	}))
	o.Set("usage", array(d.Usage, func(r contracts.UsageRecord) *j.Object {
		u := j.NewObject(j.M("keyId", r.KeyID), j.M("model", r.Model), j.M("upstream", nullable(r.Upstream)), j.M("hour", r.Hour))
		if export {
			u.Set("pricingSelector", r.PricingSelector)
		}
		u.Set("requests", j.Int(r.Requests))
		if !export {
			u.Set("pricingSelector", r.PricingSelector)
		}
		u.Set("metrics", array(r.Metrics, func(m contracts.UsageMetricRecord) *j.Object {
			return j.NewObject(j.M("metric", m.Metric), j.M("quantity", m.Quantity), j.M("unitPrice", nullable(m.UnitPrice)))
		}))
		return u
	}))
	o.Set("searchUsage", array(d.SearchUsage, func(r contracts.WebSearchUsageRecord) *j.Object {
		return j.NewObject(j.M("backend", string(r.Backend)), j.M("keyId", r.KeyID), j.M("action", r.Action), j.M("hour", r.Hour), j.M("requests", j.Int(r.Requests)))
	}))
	o.Set("upstreamMetrics", array(d.UpstreamMetrics, func(r contracts.UpstreamMetricRecord) *j.Object {
		m := j.NewObject(j.M("upstreamId", r.UpstreamID), j.M("name", r.Name))
		if !export {
			m.Set("labels", r.Labels)
		}
		m.Set("timestamp", j.Float(r.Timestamp))
		m.Set("value", j.Float(r.Value))
		if export {
			m.Set("labels", r.Labels)
		}
		return m
	}))
	if !export {
		o.Set("performance", array(d.Performance, func(r *contracts.PerformanceMetricsRecord) *j.Object { return performanceObject(r, false) }))
	}
	o.Set("performanceIncluded", d.PerformanceIncluded)
	o.Set("searchConfig", d.SearchConfig.Object())
	o.Set("siteSettings", j.NewObject(
		j.M("siteName", nullable(d.SiteSettings.SiteName)),
		j.M("publicOrigin", nullable(d.SiteSettings.PublicOrigin)),
		j.M("offloadLargeRequestFields", nullable(d.SiteSettings.OffloadLargeRequestFields)),
	))
	o.Set("singleSignOn", settings.SingleSignOnWire(d.SingleSignOn))
	o.Set("clientSettings", array(d.ClientSettings, func(r repo.ClientSettingsRecord) *j.Object {
		return j.NewObject(j.M("scope", string(r.Scope)), j.M("scopeId", r.ScopeID), j.M("settings", r.Settings.Object()))
	}))
	if export && d.PerformanceIncluded {
		o.Set("performance", array(d.Performance, func(r *contracts.PerformanceMetricsRecord) *j.Object { return performanceObject(r, export) }))
	}

	return o
}
