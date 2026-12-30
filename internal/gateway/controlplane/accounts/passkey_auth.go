package accounts

import (
	"errors"
	"net/http"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/passkey"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func unavailablePasskey(origin contracts.PasskeyOriginState) string {
	if origin.Reason == "ip-address" {
		return "Passkeys require a domain name or localhost as External URL; IP addresses are not supported."
	}
	return "Passkeys require External URL to be configured in Site settings."
}

func (d Deps) startPasskey(w http.ResponseWriter, r *http.Request, origin contracts.PasskeyOriginState, userID *int64, options *j.Object) error {
	kind := "authentication"
	if userID != nil {
		kind = "registration"
	}
	id := d.UUID()
	now := time.UnixMilli(d.Now()).UTC()
	const layout = "2006-01-02T15:04:05.000Z"
	challenge, _ := options.String("challenge")
	err := d.Repo.PasskeyChallenges.Create(r.Context(), &repo.PasskeyChallenge{
		ID: id, Kind: kind, UserID: userID, Challenge: challenge, RPID: origin.RPID, Origin: origin.Origin,
		CreatedAt: now.Format(layout), ExpiresAt: now.Add(5 * time.Minute).Format(layout),
	})
	if err != nil {
		return err
	}
	return gwruntime.WriteJSON(w, r, 200, j.NewObject(j.M("challengeId", id), j.M("options", options)))
}

func (d Deps) takePasskey(r *http.Request, body *j.Object, origin contracts.PasskeyOriginState, kind, now string) (*repo.PasskeyChallenge, error) {
	id, _ := body.String("challengeId")
	challenge, err := d.Repo.PasskeyChallenges.Take(r.Context(), id, kind, now)
	if err != nil {
		return nil, err
	}
	if challenge == nil || challenge.RPID != origin.RPID || challenge.Origin != origin.Origin {
		return nil, nil
	}
	return challenge, nil
}

func (d Deps) registrationUser(w http.ResponseWriter, r *http.Request) (*repo.User, error) {
	w.Header().Set("Cache-Control", "no-store")
	user, err := passkeyUser(w, r)
	if user == nil {
		return nil, err
	}
	identity, err := d.Repo.ExternalIdentities.GetByUserID(r.Context(), user.ID)
	if err != nil {
		return nil, err
	}
	if identity != nil {
		return nil, gwruntime.WriteError(w, r, 400, externalPasskeyError)
	}
	return user, nil
}

func (d Deps) startPasskeyRegistration(w http.ResponseWriter, r *http.Request) error {
	user, err := d.registrationUser(w, r)
	if user == nil {
		return err
	}
	site, err := d.Repo.SiteSettings.Get(r.Context())
	if err != nil {
		return err
	}
	origin := contracts.ResolvePasskeyOrigin(site.PublicOrigin)
	if !origin.Ready {
		return gwruntime.WriteError(w, r, 400, unavailablePasskey(origin))
	}
	keys, err := d.Repo.Passkeys.ListByUserID(r.Context(), user.ID)
	if err != nil {
		return err
	}
	name := "Floway"
	if site.SiteName != nil {
		name = *site.SiteName
	}
	return d.startPasskey(w, r, origin, &user.ID, passkey.RegistrationOptions(origin.RPID, name, user.ID, user.Username, keys))
}

func (d Deps) finishPasskeyRegistration(w http.ResponseWriter, r *http.Request, body *j.Object) error {
	user, err := d.registrationUser(w, r)
	if user == nil {
		return err
	}
	ctx := r.Context()
	site, err := d.Repo.SiteSettings.Get(ctx)
	if err != nil {
		return err
	}
	origin := contracts.ResolvePasskeyOrigin(site.PublicOrigin)
	if !origin.Ready {
		return gwruntime.WriteError(w, r, 400, unavailablePasskey(origin))
	}
	now := d.isoNow()
	challenge, err := d.takePasskey(r, body, origin, "registration", now)
	if err != nil {
		return err
	}
	if challenge == nil || challenge.UserID == nil || *challenge.UserID != user.ID {
		return gwruntime.WriteError(w, r, 400, "This passkey registration attempt has expired. Try again.")
	}
	response, _ := body.Object("response")
	key, err := passkey.VerifyRegistration(response, challenge.Challenge, origin.Origin, origin.RPID)
	if err != nil {
		return gwruntime.WriteError(w, r, 400, "Passkey registration verification failed. Try again.")
	}
	existing, err := d.Repo.Passkeys.GetByID(ctx, key.ID)
	if err != nil {
		return err
	}
	if existing != nil {
		return gwruntime.WriteError(w, r, 409, "This passkey is already registered.")
	}
	key.UserID = user.ID
	key.Name, _ = body.String("name")
	if key.Name == "" {
		key.Name = "Passkey"
	}
	key.CreatedAt = now
	if err = d.Repo.Passkeys.Insert(ctx, key); err != nil {
		return err
	}
	keys, err := d.Repo.Passkeys.ListByUserID(ctx, user.ID)
	if err != nil {
		return err
	}
	return gwruntime.WriteJSON(w, r, 201, j.NewObject(j.M("passkey", publicPasskey(key)), j.M("signal", passkeySignal(origin, user, keys))))
}

func (d Deps) startPasskeyLogin(w http.ResponseWriter, r *http.Request) error {
	w.Header().Set("Cache-Control", "no-store")
	site, err := d.Repo.SiteSettings.Get(r.Context())
	if err != nil {
		return err
	}
	origin := contracts.ResolvePasskeyOrigin(site.PublicOrigin)
	if !origin.Ready {
		return gwruntime.WriteError(w, r, 400, unavailablePasskey(origin))
	}
	return d.startPasskey(w, r, origin, nil, passkey.AuthenticationOptions(origin.RPID))
}

func (d Deps) finishPasskeyLogin(w http.ResponseWriter, r *http.Request, body *j.Object) error {
	w.Header().Set("Cache-Control", "no-store")
	ctx := r.Context()
	site, err := d.Repo.SiteSettings.Get(ctx)
	if err != nil {
		return err
	}
	origin := contracts.ResolvePasskeyOrigin(site.PublicOrigin)
	fail := func(code, message string) error {
		out := j.NewObject(j.M("error", message), j.M("code", code))
		if code == "unknown_credential" {
			out.Set("rpId", origin.RPID)
		}
		return gwruntime.WriteJSON(w, r, 400, out)
	}
	if !origin.Ready {
		return fail("unavailable", unavailablePasskey(origin))
	}
	now := d.isoNow()
	challenge, err := d.takePasskey(r, body, origin, "authentication", now)
	if err != nil {
		return err
	}
	if challenge == nil {
		return fail("expired", "This passkey sign-in attempt has expired. Try again.")
	}
	response, _ := body.Object("response")
	id, _ := response.String("id")
	key, err := d.Repo.Passkeys.GetByID(ctx, id)
	if err != nil {
		return err
	}
	var user *repo.User
	if key != nil {
		user, err = d.Repo.Users.GetByID(ctx, key.UserID)
		if err != nil {
			return err
		}
	}
	if user == nil {
		return fail("unknown_credential", "This passkey is no longer recognized by Floway.")
	}
	counter, backedUp, err := passkey.VerifyAuthentication(response, challenge.Challenge, origin.Origin, origin.RPID, key)
	if errors.Is(err, passkey.ErrMalformedPublicKey) {
		return err
	}
	if err != nil {
		return fail("verification_failed", "Passkey verification failed. Try again.")
	}
	if err = d.Repo.Passkeys.RecordUse(ctx, id, counter, backedUp, now); err != nil {
		return err
	}
	var result *j.Object
	var keys []*repo.Passkey
	err = shared.Parallel(
		func() error { var err error; result, err = d.openSession(ctx, user, nil); return err },
		func() error { var err error; keys, err = d.Repo.Passkeys.ListByUserID(ctx, user.ID); return err },
	)
	if err != nil {
		return err
	}
	result.Set("signal", passkeySignal(origin, user, keys))
	return gwruntime.WriteJSON(w, r, 200, result)
}
