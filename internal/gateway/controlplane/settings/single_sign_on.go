package settings

import (
	"context"
	"errors"
	"net/http"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/oidc"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/schemas"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

func ParseSingleSignOn(ctx context.Context, value j.Value) (repo.SingleSignOnSettings, error) {
	result, err := schemas.SingleSignOnSettingsSchema.Run(ctx, value)
	if err != nil {
		return repo.SingleSignOnSettings{}, err
	}
	if len(result.Issues) > 0 {
		return repo.SingleSignOnSettings{}, errors.New(result.Issues[0].Message)
	}
	return singleSignOnSettings(result.Value.(*j.Object)), nil
}

func singleSignOnSettings(body *j.Object) repo.SingleSignOnSettings {
	hours, _ := j.ReadSafeInteger(body.Field("sessionTtlHours"))
	return repo.SingleSignOnSettings{
		Enabled:         body.Field("enabled").(bool),
		ProviderName:    body.Field("providerName").(string),
		Issuer:          body.Field("issuer").(string),
		ClientID:        body.Field("clientId").(string),
		ClientSecret:    body.Field("clientSecret").(string),
		Scopes:          body.Field("scopes").(string),
		DefaultGroupIDs: shared.IDs(body, "defaultGroupIds"),
		SessionTTLHours: hours,
	}
}

func SingleSignOnWire(s repo.SingleSignOnSettings) *j.Object {
	return j.NewObject(
		j.M("enabled", s.Enabled), j.M("providerName", s.ProviderName),
		j.M("issuer", s.Issuer), j.M("clientId", s.ClientID), j.M("clientSecret", s.ClientSecret),
		j.M("scopes", s.Scopes),
		j.M("defaultGroupIds", s.DefaultGroupIDArray()), j.M("sessionTtlHours", j.Int(s.SessionTTLHours)),
	)
}

func (d Deps) getSingleSignOn(w http.ResponseWriter, r *http.Request) error {
	s, err := d.Repo.SingleSignOn.Get(r.Context())
	if err != nil {
		return err
	}
	return gwruntime.WriteJSON(w, r, 200, SingleSignOnWire(s))
}

func (d Deps) putSingleSignOn(w http.ResponseWriter, r *http.Request, body *j.Object) error {
	s := singleSignOnSettings(body)
	ctx := r.Context()
	if s.Enabled {
		site, err := d.Repo.SiteSettings.Get(ctx)
		if err != nil {
			return err
		}
		if site.PublicOrigin == nil {
			return gwruntime.WriteError(w, r, 400, "Single sign-on requires External URL to be configured in Site settings.")
		}
		if len(s.DefaultGroupIDs) > 0 {
			groups, err := d.Repo.Groups.List(ctx)
			if err != nil {
				return err
			}
			known := make(map[int64]bool, len(groups))
			for _, group := range groups {
				known[group.ID] = true
			}
			for _, id := range s.DefaultGroupIDs {
				if !known[id] {
					return gwruntime.WriteError(w, r, 400, "One or more default groups no longer exist. Remove them and try again.")
				}
			}
		}
		if err := checkProvider(ctx, s.Issuer); err != nil {
			return providerError(w, r, err)
		}
	}
	if err := d.Repo.SingleSignOn.Save(ctx, s); err != nil {
		return err
	}
	return gwruntime.WriteJSON(w, r, 200, body)
}

func (d Deps) testSingleSignOn(w http.ResponseWriter, r *http.Request, body *j.Object) error {
	if err := checkProvider(r.Context(), body.Field("issuer").(string)); err != nil {
		return providerError(w, r, err)
	}
	return gwruntime.WriteJSON(w, r, 200, j.NewObject(j.M("ok", true)))
}

func checkProvider(ctx context.Context, issuer string) error {
	u, err := weburl.Parse(issuer)
	if err != nil {
		return err
	}
	_, err = oidc.FetchProviderMetadata(ctx, u)
	return err
}

func providerError(w http.ResponseWriter, r *http.Request, err error) error {
	if failure, ok := errors.AsType[*oidc.Failure](err); ok {
		return gwruntime.WriteError(w, r, 400, "The identity provider cannot be used: "+failure.Message)
	}
	return err
}
