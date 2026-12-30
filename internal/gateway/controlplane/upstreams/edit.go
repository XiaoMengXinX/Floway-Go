package upstreams

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	ac "github.com/XiaoMengXinX/Floway-Go/internal/gateway/accesscontrol"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/access"
	common "github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/host"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	gw "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func unavailable(kind string) string {
	return fmt.Sprintf("Plugin for upstream kind \"%s\" is unavailable", kind)
}
func invalid(message string) error { return &zodx.RequestError{Status: 400, Message: message} }

func validationError(err error) error {
	if err == nil {
		return nil
	}
	message, _ := cp.UpstreamErrorMessage(err)
	return invalid(message)
}

func normalizeModelPrefixField(raw j.Value) (*shared.ModelPrefixConfig, error) {
	prefix, err := shared.NormalizeModelPrefix(raw)
	return prefix, validationError(err)
}

func validateProxyFallbackList(entries []shared.ProxyFallbackEntry, known map[string]bool) error {
	for _, e := range entries {
		if !shared.IsDirectFallbackID(e.ID) && !known[e.ID] {
			return invalid("unknown proxy id in fallback list: " + e.ID)
		}
	}
	return nil
}

func normalizeConfig(reg *cp.Registration, u *shared.UpstreamRecord) error {
	config, err := reg.NormalizeConfig(u)
	if err != nil {
		return validationError(err)
	}
	u.Config = config
	return nil
}

func validateManualModels(reg *cp.Registration, raw j.Value) (cp.ManualModelsInput, error) {
	if reg.ValidateManualModelsInput == nil {
		models, err := reg.ValidateManualModels(raw)
		return cp.ManualModelsInput{Models: models}, validationError(err)
	}
	manual, err := reg.ValidateManualModelsInput(raw, false)
	if err == host.ErrManualModelsValidator {
		return cp.ManualModelsInput{}, invalid("validator is not a function")
	}
	return manual, validationError(err)
}

func mergeConfigPatch(reg *cp.Registration, record *shared.UpstreamRecord, plugin bool, patch j.Value) (j.Value, error) {
	changes, ok := patch.(*j.Object)
	if !ok {
		return nil, invalid("config must be an object")
	}
	existing := record.Config
	if reg.MergeConfigPatch != nil {
		if plugin {
			existing = record
		}
		config, err := reg.MergeConfigPatch(existing, patch)
		return config, validationError(err)
	}
	base, _ := existing.(*j.Object)
	merged := base.ShallowCopy()
	merged.Assign(changes)
	return cp.CloneValue(merged), nil
}

func applyFields(u *shared.UpstreamRecord, body *j.Object, known map[string]bool) error {
	if v, ok := body.String("name"); ok {
		u.Name = v
	}
	if v, ok := body.Bool("enabled"); ok {
		u.Enabled = v
	}
	if v, ok := body.Number("usage_refresh_interval_minutes"); ok {
		u.UsageRefreshIntervalMinutes = v.Float64()
	}
	if v, ok := body.Number("hue"); ok {
		u.Hue = v.Float64()
	}
	if v, ok := body.Object("option_overrides"); ok {
		u.OptionOverrides = v
	}
	if v, ok := body.Array("disabled_public_model_ids"); ok {
		u.DisabledPublicModelIDs = stringList(v)
	}
	if list, ok := body.Array("proxy_fallback_list"); ok {
		entries := make([]shared.ProxyFallbackEntry, list.Len())
		for i, v := range list.All() {
			e := v.(*j.Object)
			entries[i].ID, _ = e.String("id")
			if colos, ok := e.Array("colos"); ok {
				entries[i].Colos = stringList(colos)
			}
		}
		u.ProxyFallbackList = shared.NormalizeProxyFallbackList(entries)
		if err := validateProxyFallbackList(u.ProxyFallbackList, known); err != nil {
			return err
		}
	}
	if v, ok := body.Get("model_prefix"); ok {
		prefix, err := normalizeModelPrefixField(v)
		if err != nil {
			return err
		}
		u.ModelPrefix = prefix
	}
	return nil
}

func (d Deps) timestamp() string {
	return time.UnixMilli(d.now()).UTC().Format("2006-01-02T15:04:05.000Z")
}

func (d Deps) change(r *http.Request, previous *repo.StoredUpstream, next *shared.UpstreamRecord, manual cp.ManualModelsInput) (Change, error) {
	schedule, err := d.Resolvers.BackgroundSchedulerFromContext(r)
	if err != nil {
		return Change{}, err
	}
	location := gw.GetRuntimeLocation()
	return Change{
		Previous: previous, Next: next, ManualModels: manual.Models, RawManualModels: manual.Raw,
		RuntimeLocation: &location, Scheduler: schedule,
	}, nil
}

func (d Deps) CreateUpstream(w http.ResponseWriter, r *http.Request, body *j.Object) error {
	kind, _ := body.String("kind")
	return d.lease(r.Context(), kind, func(ctx context.Context) error {
		reg, ok := d.Registry.Find(kind)
		if !ok {
			return gw.WriteError(w, r, 409, unavailable(kind))
		}
		known, err := d.loadKnownProxyIDs(ctx)
		if err != nil {
			return err
		}
		u := &shared.UpstreamRecord{Kind: kind, Enabled: true, Config: body.Field("config"), OptionOverrides: j.NewObject(), DisabledPublicModelIDs: []string{}, ProxyFallbackList: []shared.ProxyFallbackEntry{}}
		if err = applyFields(u, body, known); err != nil {
			return err
		}
		var manual cp.ManualModelsInput
		if reg.ValidateManualModels != nil {
			manual, err = validateManualModels(reg, body.Field("manual_models"))
			if err != nil {
				return err
			}
		}
		if reg.ValidateCreateState != nil {
			u.State, err = reg.ValidateCreateState(body.Field("state"))
			if err != nil {
				return invalid("Invalid state for " + kind + ": " + err.Error())
			}
		}
		if d.UUID == nil {
			u.ID = gw.ShortID("up")
		} else {
			u.ID = gw.ShortIDFromUUID("up", d.UUID())
		}
		u.CreatedAt = d.timestamp()
		u.UpdatedAt = u.CreatedAt
		if err = normalizeConfig(reg, u); err != nil {
			return err
		}
		c, err := d.change(r, nil, u, manual)
		if err != nil {
			return err
		}
		saved, err := d.AppendUpstream(ctx, c)
		if err != nil {
			return err
		}
		count, err := d.modelCount(ctx, saved.ID)
		if err != nil {
			return err
		}
		out, err := d.response(ctx, saved, projection{includeQuota: true, manual: effectiveManual(manual, nil), count: count, proxies: known})
		if err != nil {
			return err
		}
		return gw.WriteJSON(w, r, 201, out)
	})
}

func validatePatch(kind, edit string, reg *cp.Registration, body *j.Object) error {
	manual := body.Has("manual_models")
	if reg == nil && (body.Has("config") || manual) {
		return &zodx.RequestError{Status: 409, Message: unavailable(kind) + "; config cannot be edited while the plugin is disabled or missing."}
	}
	if edit == ac.EditModels {
		var keys []string
		for key := range body.All() {
			if key != "disabled_public_model_ids" && key != "manual_models" {
				keys = append(keys, key)
			}
		}
		if len(keys) > 0 {
			return &zodx.RequestError{Status: 403, Message: "Models-only edit access cannot change: " + strings.Join(keys, ", ")}
		}
		if manual && reg.ValidateManualModels == nil {
			return &zodx.RequestError{Status: 403, Message: "Models-only edit access cannot change " + kind + " manual models"}
		}
	}
	if k, ok := body.String("kind"); ok && k != kind {
		return invalid("kind cannot be changed")
	}
	if manual && reg.ValidateManualModels == nil {
		return invalid(kind + " upstream does not support manual_models")
	}
	return nil
}

func (d Deps) updateUpstream(w http.ResponseWriter, r *http.Request, body *j.Object) error {
	return d.withRecord(r, true, nil, func(ctx context.Context, subject *repo.User, u *repo.StoredUpstream, before access.UpstreamAccess) error {
		reg, _ := d.Registry.Find(u.Kind)
		if err := validatePatch(u.Kind, before.Edit, reg, body); err != nil {
			return err
		}
		next := u.UpstreamRecord
		if patch, ok := body.Get("config"); ok {
			_, plugin := d.Registry.PluginOwner(u.Kind)
			config, err := mergeConfigPatch(reg, StoredRecord(u), plugin, patch)
			if err != nil {
				return err
			}
			next.Config = config
		}
		var known map[string]bool
		var responseManual repo.ManualModelValues
		err := common.Parallel(
			func() error { var err error; known, err = d.loadKnownProxyIDs(ctx); return err },
			func() error { var err error; responseManual, err = d.manualModels(ctx, u); return err },
		)
		if err != nil {
			return err
		}
		if err = applyFields(&next, body, known); err != nil {
			return err
		}
		var manual cp.ManualModelsInput
		if raw, ok := body.Get("manual_models"); ok {
			manual, err = validateManualModels(reg, raw)
			if err != nil {
				return err
			}
		}
		next.UpdatedAt = d.timestamp()
		if reg != nil {
			if err = normalizeConfig(reg, &next); err != nil {
				return err
			}
			if reg.StateSurvivesConfigChange != nil {
				keep, err := reg.StateSurvivesConfigChange(u.Config, next.Config)
				if err != nil {
					return err
				}
				if !keep {
					next.State = nil
				}
			}
		}
		c, err := d.change(r, u, &next, manual)
		if err != nil {
			return err
		}
		saved, err := d.SaveUpstream(ctx, c)
		if err != nil {
			return err
		}
		var perms access.UpstreamAccesses
		var count *int64
		err = common.Parallel(
			func() error {
				var err error
				perms, err = access.ResolveUpstreamAccesses(ctx, d.Repo, subject, []string{u.ID})
				return err
			},
			func() error { var err error; count, err = d.modelCount(ctx, u.ID); return err },
		)
		if err != nil {
			return err
		}
		after := perms[u.ID]
		full := after.Edit == ac.EditFull
		out, err := d.response(ctx, saved, projection{full: full, includeQuota: after.View || full, manual: effectiveManual(manual, responseManual), count: count, proxies: known})
		if err != nil {
			return err
		}
		out.Set("editLevel", before.Edit)
		out.Set("view", after.View)
		return gw.WriteJSON(w, r, 200, out)
	})
}
