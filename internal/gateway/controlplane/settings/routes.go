// Package settings serves dashboard settings, search configuration and model aliases.
package settings

import (
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/routing"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/schemas"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/websearch"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

type Deps struct {
	Repo  *repo.Repo
	Now   func() int64
	UUID  func() string
	Fetch httpx.Fetcher
}

func Register(m *routing.Mux, d Deps) {
	if d.Now == nil {
		d.Now = func() int64 { return time.Now().UnixMilli() }
	}
	if d.UUID == nil {
		d.UUID = uuid.NewString
	}
	m.Public("GET", "/api/bootstrap", d.bootstrap)
	m.Admin("GET", "/api/site-settings", d.getSiteSettings)
	m.Admin("GET", "/api/single-sign-on", d.getSingleSignOn)
	m.Admin("PUT", "/api/single-sign-on", routing.JSON(schemas.SingleSignOnSettingsSchema, d.putSingleSignOn))
	m.Admin("POST", "/api/single-sign-on/test", routing.JSON(schemas.SingleSignOnTestBody, d.testSingleSignOn))
	m.Auth("GET", "/api/client-settings", d.getClientSettings)
	m.Auth("PUT", "/api/users/me/client-settings", routing.JSON(schemas.ClientSettingsOverridesBody, d.putOwnClientSettings))
	m.Admin("GET", "/api/aliases", d.listAliases)
	m.Admin("POST", "/api/aliases", routing.JSON(schemas.CreateAliasBody, d.createAlias))
	m.Admin("PUT", "/api/aliases/:id", routing.JSON(schemas.UpdateAliasBody, d.updateAlias))
	m.Admin("DELETE", "/api/aliases/:id", d.deleteAlias)
	m.Admin("PUT", "/api/site-settings", routing.JSON(schemas.SiteSettingsBody, d.putSiteSettings))
	m.Admin("PUT", "/api/client-settings/global", routing.JSON(schemas.ClientSettingsOverridesBody, d.putGlobalClientSettings))
	m.Admin("GET", "/api/search-config", d.getWebSearchConfigRoute)
	m.Admin("PUT", "/api/search-config", routing.JSON(schemas.WebSearchConfigSchema, d.putWebSearchConfigRoute))
	m.Admin("POST", "/api/search-config/test", routing.JSON(schemas.WebSearchConfigSchema, d.testWebSearchConfigRoute))
}

func (d Deps) getClientSettings(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	u, err := gwruntime.UserFromContext(ctx)
	if err != nil {
		return err
	}
	var global, own contracts.ClientSettingsOverrides
	err = shared.Parallel(
		func() error {
			var err error
			global, err = d.Repo.ClientSettings.Get(ctx, contracts.GlobalScope, repo.GlobalScopeID)
			return err
		},
		func() error {
			var err error
			own, err = d.Repo.ClientSettings.Get(ctx, contracts.UserScope, strconv.FormatInt(u.ID, 10))
			return err
		},
	)
	if err != nil {
		return err
	}
	return gwruntime.WriteJSON(w, r, 200, j.NewObject(j.M("global", global.Object()), j.M("user", own.Object())))
}

func (d Deps) putGlobalClientSettings(w http.ResponseWriter, r *http.Request, body *j.Object) error {
	return d.saveClientSettings(w, r, body, contracts.GlobalScope, repo.GlobalScopeID)
}

func (d Deps) putOwnClientSettings(w http.ResponseWriter, r *http.Request, body *j.Object) error {
	method, err := gwruntime.AuthMethodFromContext(r.Context())
	if err != nil {
		return err
	}
	if method == "api-key" {
		return gwruntime.WriteError(w, r, 401, "Client settings require a signed-in dashboard session or admin key")
	}
	u, err := gwruntime.UserFromContext(r.Context())
	if err != nil {
		return err
	}
	return d.saveClientSettings(w, r, body, contracts.UserScope, strconv.FormatInt(u.ID, 10))
}

func (d Deps) saveClientSettings(w http.ResponseWriter, r *http.Request, body *j.Object, scope contracts.SettingsScope, id string) error {
	settings, err := contracts.ParseClientSettingsOverrides(body)
	if err != nil {
		return err
	}
	if err = d.Repo.ClientSettings.Save(r.Context(), scope, id, settings); err != nil {
		return err
	}
	return gwruntime.WriteJSON(w, r, 200, j.NewObject(j.M(string(scope), settings.Object())))
}

func (d Deps) bootstrap(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var site repo.SiteSettings
	var sso repo.SingleSignOnSettings
	err := shared.Parallel(
		func() error { var err error; site, err = d.Repo.SiteSettings.Get(ctx); return err },
		func() error { var err error; sso, err = d.Repo.SingleSignOn.Get(ctx); return err },
	)
	if err != nil {
		return err
	}
	var passkey, offer j.Value
	if state := contracts.ResolvePasskeyOrigin(site.PublicOrigin); state.Ready {
		passkey = j.NewObject(j.M("rpId", state.RPID))
	}
	if sso.Enabled && site.PublicOrigin != nil {
		offer = j.NewObject(j.M("providerName", sso.ProviderName), j.M("startUrl", *site.PublicOrigin+"/auth/oidc/start"))
	}
	info := gwruntime.GetRuntimeInfo()
	runtime := j.NewObject(j.M("kind", info.Kind), j.M("runtimeLocation", info.RuntimeLocation))
	return gwruntime.WriteJSON(w, r, 200, j.NewObject(
		j.M("site_name", nullable(site.SiteName)),
		j.M("public_origin", nullable(site.PublicOrigin)),
		j.M("runtime", runtime),
		j.M("passkey", passkey),
		j.M("single_sign_on", offer),
	))
}

func siteSettingsResponse(site repo.SiteSettings) *j.Object {
	return j.NewObject(
		j.M("site_name", nullable(site.SiteName)),
		j.M("public_origin", nullable(site.PublicOrigin)),
		j.M("offload_large_request_fields", nullable(site.OffloadLargeRequestFields)),
		j.M("offload_large_request_fields_default", contracts.DefaultOffloadLargeRequestFields(string(platform.GetRuntimeKind()))),
	)
}

func (d Deps) getSiteSettings(w http.ResponseWriter, r *http.Request) error {
	site, err := d.Repo.SiteSettings.Get(r.Context())
	if err != nil {
		return err
	}
	return gwruntime.WriteJSON(w, r, 200, siteSettingsResponse(site))
}

func (d Deps) putSiteSettings(w http.ResponseWriter, r *http.Request, body *j.Object) error {
	var site repo.SiteSettings
	if name, ok := body.String("site_name"); ok {
		site.SiteName = &name
	}
	if origin, ok := body.String("public_origin"); ok {
		site.PublicOrigin = &origin
	} else {
		sso, err := d.Repo.SingleSignOn.Get(r.Context())
		if err != nil {
			return err
		}
		if sso.Enabled {
			return gwruntime.WriteError(w, r, 400, "Cannot clear External URL while single sign-on is enabled.")
		}
	}
	if enabled, ok := body.Bool("offload_large_request_fields"); ok {
		site.OffloadLargeRequestFields = &enabled
	}
	if err := d.Repo.SiteSettings.Save(r.Context(), site); err != nil {
		return err
	}
	return gwruntime.WriteJSON(w, r, 200, siteSettingsResponse(site))
}

func (d Deps) getWebSearchConfigRoute(w http.ResponseWriter, r *http.Request) error {
	config, err := websearch.LoadWebSearchConfig(r.Context(), websearch.RepoStore{Repo: d.Repo})
	if err != nil {
		return err
	}
	return gwruntime.WriteJSON(w, r, 200, config.Object())
}

func (d Deps) putWebSearchConfigRoute(w http.ResponseWriter, r *http.Request, body *j.Object) error {
	config, err := websearch.SaveWebSearchConfig(r.Context(), body, websearch.RepoStore{Repo: d.Repo})
	if err != nil {
		return err
	}
	return gwruntime.WriteJSON(w, r, 200, config.Object())
}

func (d Deps) testWebSearchConfigRoute(w http.ResponseWriter, r *http.Request, body *j.Object) error {
	config, err := websearch.ParseWebSearchConfigStrict(body)
	if err != nil {
		return err
	}
	result, err := websearch.TestWebSearchConfigConnection(r.Context(), config, websearch.BackendOptions{Fetch: d.Fetch})
	if err != nil {
		return err
	}
	status := 200
	if result.Field("ok") != true {
		status = 400
	}
	return gwruntime.WriteJSON(w, r, status, result)
}
