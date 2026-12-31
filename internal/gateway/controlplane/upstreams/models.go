package upstreams

import (
	"context"
	"fmt"
	"net/http"
	"regexp"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/access"
	common "github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	gw "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

const modelListingFailureCode = "upstream_model_listing_failed"

var malformedConfig = regexp.MustCompile("Malformed [^\r\n\u2028\u2029]* upstream config")

func malformedConfigResponse(err error) bool { return malformedConfig.MatchString(err.Error()) }

func listingFailure(message string, response *core.ModelsResponse) *j.Object {
	var display j.Value
	if response != nil {
		headers := j.NewArray()
		for _, h := range response.Headers {
			headers.Append(j.NewArray(h.Name, h.Reveal()))
		}
		display = j.NewObject(j.M("status", j.Int(int64(response.Status))), j.M("headers", headers), j.M("body", response.Body))
	}
	return j.NewObject(j.M("message", message), j.M("type", "api_error"), j.M("code", modelListingFailureCode), j.M("upstreamResponse", display))
}

func (d Deps) FetchSavedModels(w http.ResponseWriter, r *http.Request) error {
	const conflict = "Upstream changed during models refresh"
	return d.withRecordLease(r, true, nil, true, func(ctx context.Context, _ *repo.User, u *repo.StoredUpstream, _ access.UpstreamAccess) error {
		if !d.Registry.Has(u.Kind) {
			return gw.WriteError(w, r, 409, unavailable(u.Kind))
		}
		location := gw.GetRuntimeLocation()
		signal, _, stop := gw.ClientSignal(ctx)
		defer stop()
		result, refreshErr := d.refresher().RefreshModelsExplicit(signal, catalog.RefreshTarget{UpstreamID: u.ID, Version: u.Version}, &location)
		version := u.Version
		unavailable, _ := refreshErr.(*core.ModelsUnavailableError)
		_, missingPlugin := refreshErr.(*core.UpstreamPluginDependencyUnavailableError)
		if refreshErr == nil {
			if result.Kind != "discovered" || result.Publication == "lost-race" {
				return gw.WriteError(w, r, 409, conflict)
			}
			version = *result.Version
		} else if unavailable == nil && !missingPlugin && !catalog.IsModelsRefreshConfigurationError(refreshErr) && !malformedConfigResponse(refreshErr) {
			return refreshErr
		}
		var current *repo.StoredUpstream
		var count *int64
		err := common.Parallel(
			func() error { var err error; current, err = d.Repo.Upstreams.GetByID(ctx, u.ID); return err },
			func() error { var err error; count, err = d.modelCount(ctx, u.ID); return err },
		)
		if err != nil {
			return err
		}
		if current == nil || current.Version != version {
			return gw.WriteError(w, r, 409, conflict)
		}
		cache, err := ModelsCacheStatus(d.Registry, current, count)
		if err != nil {
			return err
		}
		if refreshErr == nil {
			data, err := dashboardModels(result.Entries)
			if err != nil {
				return err
			}
			return gw.WriteJSON(w, r, 200, j.NewObject(j.M("kind", u.Kind), j.M("data", data), j.M("modelsCache", cache)))
		}
		message, err := catalog.ModelsRefreshErrorMessage(refreshErr)
		if err != nil {
			return err
		}
		status := 400
		var failure j.Value = message
		if missingPlugin {
			status = 409
		} else if unavailable != nil {
			status = 502
			failure = listingFailure(message, unavailable.DisplayResponse)
		}
		return gw.WriteJSON(w, r, status, j.NewObject(j.M("error", failure), j.M("modelsCache", cache)))
	})
}

func toControlPlaneModel(model catalog.InternalModel, upstreams []catalog.CatalogUpstreamMeta) (*j.Object, error) {
	out, err := catalog.ToPublicModel(model)
	if err != nil {
		return nil, err
	}
	sources := j.NewArray()
	for _, u := range upstreams {
		sources.Append(j.NewObject(j.M("kind", u.Kind), j.M("id", u.ID), j.M("name", u.Name), j.M("hue", j.Float(u.Hue))))
	}
	out.Set("upstreams", sources)
	return out, nil
}

func toUnlistedControlPlaneModel(entry catalog.AddressableIDEntry) (*j.Object, error) {
	out, err := toControlPlaneModel(entry.Model, entry.Upstreams)
	if err != nil {
		return nil, err
	}
	out.Set("id", entry.ID)
	if _, ok := entry.Model.String("display_name"); !ok {
		out.Set("display_name", entry.ID)
	}
	out.Set("unlisted", true)
	return out, nil
}

type withoutAliases struct{ *repo.ModelAliasStore }

func (withoutAliases) List(context.Context) ([]*contracts.ModelAlias, error) { return nil, nil }

func (d Deps) models(ctx context.Context, q *j.Object) (*j.Object, error) {
	user, err := gw.UserFromContext(ctx)
	if err != nil {
		return nil, err
	}
	var scope []string
	if !user.IsAdmin {
		scope = gw.EffectiveUpstreamIDsFromContext(ctx)
	}
	reader := catalog.NewReader(d.Repo)
	aliases := q.Field("aliases") != "false"
	if !aliases {
		reader.Aliases = withoutAliases{d.Repo.ModelAliases}
	}
	listing, err := reader.LoadModelListingCatalog(ctx, catalog.Subject{ID: user.ID, IsAdmin: user.IsAdmin}, scope)
	if err != nil {
		return nil, err
	}
	models := listing.RealModels
	if aliases {
		models = catalog.MergeAliasesIntoModels(listing.AliasInput(!user.IsAdmin))
	}
	index := make(map[string][]catalog.CatalogUpstreamMeta, len(listing.CallerAddressable))
	for _, e := range listing.CallerAddressable {
		index[e.ID] = e.Upstreams
	}
	listed := make(map[string]bool, len(models))
	data := j.NewArray()
	for _, m := range models {
		id, _ := m.String("id")
		listed[id] = true
		var sources []catalog.CatalogUpstreamMeta
		if !m.Has("aliasedFrom") {
			var ok bool
			sources, ok = index[id]
			if !ok {
				return nil, fmt.Errorf("Missing upstream index for listed model %s", id)
			}
		}
		obj, err := toControlPlaneModel(m, sources)
		if err != nil {
			return nil, err
		}
		data.Append(obj)
	}
	if q.Field("include_unlisted") == "true" {
		for _, e := range listing.CallerAddressable {
			if !e.Unlisted || listed[e.ID] {
				continue
			}
			obj, err := toUnlistedControlPlaneModel(e)
			if err != nil {
				return nil, err
			}
			data.Append(obj)
		}
	}
	var first, last j.Value
	if data.Len() > 0 {
		first = data.At(0).(*j.Object).Field("id")
		last = data.At(data.Len() - 1).(*j.Object).Field("id")
	}
	return j.NewObject(j.M("object", "list"), j.M("has_more", false), j.M("first_id", first), j.M("last_id", last), j.M("data", data)), nil
}

func (d Deps) ControlPlaneModels(w http.ResponseWriter, r *http.Request, q *j.Object) error {
	out, err := d.models(r.Context(), q)
	if err != nil {
		return gw.WriteJSON(w, r, 502, j.NewObject(j.M("error", j.NewObject(j.M("message", err.Error()), j.M("type", "api_error")))))
	}
	return gw.WriteJSON(w, r, 200, out)
}
