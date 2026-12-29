package accounts

import (
	"context"
	"fmt"
	"net/http"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

const missingKey = "Key not found"

func apiKeyToJSON(key *repo.APIKey, known map[string]bool, settings contracts.ClientSettingsOverrides) *j.Object {
	var lastUsed, retention, selection j.Value
	if key.LastUsedAt != nil {
		lastUsed = *key.LastUsedAt
	}
	if key.DumpRetentionSeconds != nil {
		retention = j.Int(*key.DumpRetentionSeconds)
	}
	if ids := shared.PruneUnknownUpstreamIDs(key.UpstreamIDs, known); ids != nil {
		values := j.NewArray()
		for _, id := range ids {
			values.Append(id)
		}
		selection = values
	}
	return j.NewObject(
		j.M("id", key.ID), j.M("name", key.Name), j.M("key", key.Key), j.M("enabled", key.Enabled),
		j.M("created_at", key.CreatedAt), j.M("last_used_at", lastUsed), j.M("upstream_ids", selection),
		j.M("dump_retention_seconds", retention), j.M("client_settings", settings.Object()),
	)
}

func (d Deps) listKeys(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	user, err := gwruntime.UserFromContext(ctx)
	if err != nil {
		return err
	}
	var keys []*repo.APIKey
	var known map[string]bool
	err = shared.Parallel(
		func() error {
			var err error
			keys, err = d.Repo.APIKeys.ListByUserID(ctx, user.ID)
			return err
		},
		func() error {
			var err error
			known, err = shared.LoadKnownUpstreamIDs(ctx, d.Repo)
			return err
		},
	)
	if err != nil {
		return err
	}
	ids := make([]string, len(keys))
	for i, key := range keys {
		ids[i] = key.ID
	}
	settings, err := d.Repo.ClientSettings.ListByScope(ctx, contracts.KeyScope, ids)
	if err != nil {
		return err
	}
	out := j.NewArray()
	for _, key := range keys {
		out.Append(apiKeyToJSON(key, known, settings[key.ID]))
	}
	return gwruntime.WriteJSON(w, r, 200, out)
}

func keyFields(body *j.Object) repo.APIKeyUpdate {
	var update repo.APIKeyUpdate
	if name, set := body.String("name"); set {
		update.Name = repo.Some(name)
	}
	if enabled, set := body.Bool("enabled"); set {
		update.Enabled = repo.Some(enabled)
	}
	if value, set := body.Get("upstream_ids"); set {
		var ids []string
		if value != nil {
			arr := value.(*j.Array)
			ids = make([]string, arr.Len())
			for i, v := range arr.All() {
				ids[i] = v.(string)
			}
		}
		update.UpstreamIDs = repo.Some(ids)
	}
	if value, set := body.Get("dump_retention_seconds"); set {
		var retention *int64
		if n, ok := j.ReadSafeInteger(value); ok {
			retention = &n
		}
		update.DumpRetentionSeconds = repo.Some(retention)
	}
	return update
}

func (d Deps) saveSettings(ctx context.Context, id string, value *j.Object) (contracts.ClientSettingsOverrides, error) {
	settings, err := contracts.ParseClientSettingsOverrides(value)
	if err != nil {
		return settings, err
	}
	return settings, d.Repo.ClientSettings.Save(ctx, contracts.KeyScope, id, settings)
}

func (d Deps) createKey(w http.ResponseWriter, r *http.Request, body *j.Object) error {
	ctx := r.Context()
	user, err := gwruntime.UserFromContext(ctx)
	if err != nil {
		return err
	}
	known, err := shared.LoadKnownUpstreamIDs(ctx, d.Repo)
	if err != nil {
		return err
	}
	fields := keyFields(body)
	if msg := shared.UnknownUpstreamIDsError(fields.UpstreamIDs.Value, known); msg != "" {
		return gwruntime.WriteError(w, r, 400, msg)
	}
	template := repo.APIKey{ID: d.UUID(), UserID: user.ID, Name: fields.Name.Value, CreatedAt: d.isoNow(),
		Enabled: !fields.Enabled.Set || fields.Enabled.Value, UpstreamIDs: fields.UpstreamIDs.Value, DumpRetentionSeconds: fields.DumpRetentionSeconds.Value}
	template.ServerSecret, err = d.serverSecret()
	if err != nil {
		return err
	}
	key, err := d.writeKeyForRequest(ctx, template, body)
	if err != nil {
		return writeFailure(w, r, err)
	}
	var settings contracts.ClientSettingsOverrides
	if value, set := body.Object("client_settings"); set {
		settings, err = d.saveSettings(ctx, key.ID, value)
		if err != nil {
			return err
		}
	}
	return gwruntime.WriteJSON(w, r, 201, apiKeyToJSON(key, known, settings))
}

func (d Deps) rotateKey(w http.ResponseWriter, r *http.Request, body *j.Object) error {
	ctx := r.Context()
	template, err := shared.OwnedKeyForUser(ctx, d.Repo, r.PathValue("id"))
	if err != nil {
		return err
	}
	if template == nil {
		return gwruntime.WriteError(w, r, 404, missingKey)
	}
	key, err := d.writeKeyForRequest(ctx, *template, body)
	if err != nil {
		return writeFailure(w, r, err)
	}
	var known map[string]bool
	var settings contracts.ClientSettingsOverrides
	err = shared.Parallel(
		func() error {
			var err error
			known, err = shared.LoadKnownUpstreamIDs(ctx, d.Repo)
			return err
		},
		func() error {
			var err error
			settings, err = d.Repo.ClientSettings.Get(ctx, contracts.KeyScope, key.ID)
			return err
		},
	)
	if err != nil {
		return err
	}
	return gwruntime.WriteJSON(w, r, 200, apiKeyToJSON(key, known, settings))
}

func (d Deps) updateKey(w http.ResponseWriter, r *http.Request, body *j.Object) error {
	if body.Len() == 0 {
		return gwruntime.WriteError(w, r, 400, "Provide a new name, enabled state, upstream selection, request retention, or client settings to update.")
	}
	ctx := r.Context()
	id := r.PathValue("id")
	key, err := shared.OwnedKeyForUser(ctx, d.Repo, id)
	if err != nil {
		return err
	}
	if key == nil {
		return gwruntime.WriteError(w, r, 404, missingKey)
	}
	known, err := shared.LoadKnownUpstreamIDs(ctx, d.Repo)
	if err != nil {
		return err
	}
	fields := keyFields(body)
	if msg := shared.UnknownUpstreamIDsError(fields.UpstreamIDs.Value, known); msg != "" {
		return gwruntime.WriteError(w, r, 400, msg)
	}
	hadRetention := key.DumpRetentionSeconds != nil
	if fields.Name.Set || fields.Enabled.Set || fields.UpstreamIDs.Set || fields.DumpRetentionSeconds.Set {
		key, err = d.Repo.APIKeys.Update(ctx, id, fields)
		if err != nil {
			return err
		}
		if key == nil {
			return fmt.Errorf("API key was deleted during update: %s", id)
		}
	}
	var settings contracts.ClientSettingsOverrides
	if value, set := body.Object("client_settings"); set {
		settings, err = d.saveSettings(ctx, id, value)
	} else {
		settings, err = d.Repo.ClientSettings.Get(ctx, contracts.KeyScope, id)
	}
	if err != nil {
		return err
	}
	if fields.DumpRetentionSeconds.Set && hadRetention && key.DumpRetentionSeconds == nil {
		d.NotifyDisabled(ctx, id, "updateKey retention disable")
	}
	return gwruntime.WriteJSON(w, r, 200, apiKeyToJSON(key, known, settings))
}

func (d Deps) deleteKey(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	key, err := shared.OwnedKeyForUser(ctx, d.Repo, r.PathValue("id"))
	if err != nil {
		return err
	}
	if key == nil {
		return gwruntime.WriteError(w, r, 404, missingKey)
	}
	d.NotifyDisabled(ctx, key.ID, "deleteKey")
	if _, err := d.Repo.APIKeys.SoftDelete(ctx, key.ID); err != nil {
		return err
	}
	return ok(w, r)
}
