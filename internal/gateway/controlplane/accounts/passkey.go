package accounts

import (
	"context"
	"encoding/base64"
	"net/http"
	"strconv"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

const externalPasskeyError = "This account signs in through single sign-on and cannot use passkeys."

func passkeyUser(w http.ResponseWriter, r *http.Request) (*repo.User, error) {
	method, err := gwruntime.AuthMethodFromContext(r.Context())
	if err != nil {
		return nil, err
	}
	if method != "session" {
		return nil, gwruntime.WriteError(w, r, 401, "Managing passkeys requires a signed-in dashboard session.")
	}
	return gwruntime.UserFromContext(r.Context())
}

func publicPasskey(key *repo.Passkey) *j.Object {
	transports := j.NewArray()
	for _, transport := range key.Transports {
		transports.Append(transport)
	}
	var used j.Value
	if key.LastUsedAt != nil {
		used = *key.LastUsedAt
	}
	return j.NewObject(j.M("id", key.ID), j.M("name", key.Name), j.M("deviceType", key.DeviceType),
		j.M("backedUp", key.BackedUp), j.M("transports", transports), j.M("aaguid", key.AAGUID),
		j.M("createdAt", key.CreatedAt), j.M("lastUsedAt", used))
}

func passkeySignal(origin contracts.PasskeyOriginState, user *repo.User, keys []*repo.Passkey) j.Value {
	if !origin.Ready {
		return nil
	}
	ids := j.NewArray()
	for _, key := range keys {
		ids.Append(key.ID)
	}
	id := base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(user.ID, 10)))
	return j.NewObject(j.M("rpId", origin.RPID), j.M("userId", id), j.M("userName", user.Username), j.M("allAcceptedCredentialIds", ids))
}

func (d Deps) readPasskeys(ctx context.Context, id int64) (contracts.PasskeyOriginState, []*repo.Passkey, error) {
	var site repo.SiteSettings
	var keys []*repo.Passkey
	err := shared.Parallel(
		func() error { var err error; site, err = d.Repo.SiteSettings.Get(ctx); return err },
		func() error { var err error; keys, err = d.Repo.Passkeys.ListByUserID(ctx, id); return err },
	)
	return contracts.ResolvePasskeyOrigin(site.PublicOrigin), keys, err
}

func (d Deps) listPasskeys(w http.ResponseWriter, r *http.Request) error {
	user, err := passkeyUser(w, r)
	if user == nil {
		return err
	}
	origin, keys, err := d.readPasskeys(r.Context(), user.ID)
	if err != nil {
		return err
	}
	out := j.NewArray()
	for _, key := range keys {
		out.Append(publicPasskey(key))
	}
	return gwruntime.WriteJSON(w, r, 200, j.NewObject(j.M("passkeys", out), j.M("originState", origin.Object()), j.M("signal", passkeySignal(origin, user, keys))))
}

func (d Deps) renamePasskey(w http.ResponseWriter, r *http.Request, body *j.Object) error {
	user, err := passkeyUser(w, r)
	if user == nil {
		return err
	}
	name, _ := body.String("name")
	key, err := d.Repo.Passkeys.Rename(r.Context(), r.PathValue("id"), user.ID, name)
	if err != nil {
		return err
	}
	if key == nil {
		return gwruntime.WriteError(w, r, 404, "Passkey not found")
	}
	return gwruntime.WriteJSON(w, r, 200, j.NewObject(j.M("passkey", publicPasskey(key))))
}

func (d Deps) deletePasskey(w http.ResponseWriter, r *http.Request) error {
	user, err := passkeyUser(w, r)
	if user == nil {
		return err
	}
	deleted, err := d.Repo.Passkeys.DeleteByIDForUser(r.Context(), r.PathValue("id"), user.ID)
	if err != nil {
		return err
	}
	if !deleted {
		return gwruntime.WriteError(w, r, 404, "Passkey not found")
	}
	origin, keys, err := d.readPasskeys(r.Context(), user.ID)
	if err != nil {
		return err
	}
	return gwruntime.WriteJSON(w, r, 200, j.NewObject(j.M("ok", true), j.M("signal", passkeySignal(origin, user, keys))))
}

func (d Deps) clearPasskeys(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	id := shared.ParseID(r.PathValue("id"))
	if id == 0 {
		return gwruntime.WriteError(w, r, 400, invalidUser)
	}
	user, err := d.Repo.Users.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if user == nil {
		return gwruntime.WriteError(w, r, 404, missingUser)
	}
	identity, err := d.Repo.ExternalIdentities.GetByUserID(ctx, id)
	if err != nil {
		return err
	}
	if identity != nil {
		return gwruntime.WriteError(w, r, 400, externalPasskeyError)
	}
	if _, err = d.Repo.Passkeys.DeleteByUserID(ctx, id); err != nil {
		return err
	}
	if _, err = d.Repo.PasskeyChallenges.DeleteByUserID(ctx, id); err != nil {
		return err
	}
	if session := gwruntime.SessionIDFromContext(ctx); session != "" {
		_, err = d.Repo.Sessions.DeleteByUserIDExcept(ctx, id, session)
	} else {
		_, err = d.Repo.Sessions.DeleteByUserID(ctx, id)
	}
	if err != nil {
		return err
	}
	return ok(w, r)
}
