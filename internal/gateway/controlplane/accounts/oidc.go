package accounts

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/oidc"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

func (d Deps) loadOIDCConfig(w http.ResponseWriter, r *http.Request) (*oidc.Config, error) {
	w.Header().Set("Cache-Control", "no-store")
	ctx := r.Context()
	var s repo.SingleSignOnSettings
	var site repo.SiteSettings
	err := shared.Parallel(
		func() error { var err error; s, err = d.Repo.SingleSignOn.Get(ctx); return err },
		func() error { var err error; site, err = d.Repo.SiteSettings.Get(ctx); return err },
	)
	if err != nil {
		return nil, err
	}
	if !s.Enabled {
		return nil, gwruntime.WriteError(w, r, 404, "Single sign-on is not enabled.")
	}
	if site.PublicOrigin == nil {
		return nil, errors.New("single_sign_on_settings is enabled while site_settings.public_origin is null")
	}
	issuer, err := weburl.Parse(s.Issuer)
	if err != nil {
		return nil, err
	}
	return &oidc.Config{
		Issuer: issuer, ClientID: s.ClientID, ClientSecret: s.ClientSecret,
		PublicOrigin: *site.PublicOrigin, Scopes: s.Scopes, DefaultGroupIDs: s.DefaultGroupIDs,
		SessionTTLMS: s.SessionTTLHours * time.Hour.Milliseconds(),
	}, nil
}

var oidcFailures = map[string]struct {
	status  int
	message string
}{
	"cancelled":            {400, "Sign-in was cancelled or refused by the identity provider."},
	"expired":              {400, "This sign-in attempt is no longer valid. Start again."},
	"provider_unavailable": {502, "The identity provider could not be reached."},
	"rejected":             {403, "The identity provider response could not be verified."},
	"account_removed":      {403, "This account was removed."},
	"misconfigured":        {500, "Single sign-on is not configured correctly."},
}

func reportOIDCFailure(err error) *oidc.Failure {
	f, ok := errors.AsType[*oidc.Failure](err)
	if !ok {
		return nil
	}
	if f.Code != "expired" && f.Code != "cancelled" {
		fmt.Fprintln(os.Stderr, "[oidc]", f.Code, f.Message)
	}
	return f
}

func (d Deps) StartOIDC(w http.ResponseWriter, r *http.Request) error {
	c, err := d.loadOIDCConfig(w, r)
	if err != nil || c == nil {
		return err
	}
	schedule, err := d.Resolvers.BackgroundSchedulerFromContext(r)
	if err != nil {
		return err
	}
	returnTo := contracts.ParseReturnTo(r.URL.Query().Get(contracts.ReturnToParam))
	location, attempt, err := oidc.BeginAuthorization(r.Context(), *c, schedule)
	if err == nil {
		err = d.storeTransaction(w, *c, signInAttempt{Attempt: attempt, returnTo: returnTo})
	}
	if err != nil {
		f := reportOIDCFailure(err)
		if f == nil {
			return err
		}
		location = c.PublicOrigin + contracts.SignInPath(returnTo, f.Code)
	}
	w.Header().Set("Location", location)
	w.WriteHeader(http.StatusFound)
	return nil
}

func (d Deps) CompleteOIDC(w http.ResponseWriter, r *http.Request, body *j.Object) error {
	c, err := d.loadOIDCConfig(w, r)
	if err != nil || c == nil {
		return err
	}
	callback, _ := body.String("callback")
	user, attempt, err := d.resolveOIDCUser(w, r, *c, callback)
	if err != nil {
		f := reportOIDCFailure(err)
		if f == nil {
			return err
		}
		response := oidcFailures[f.Code]
		return gwruntime.WriteJSON(w, r, response.status, j.NewObject(j.M("error", response.message), j.M("code", f.Code), j.M("returnTo", attempt.destination())))
	}
	expires := time.UnixMilli(d.Now() + c.SessionTTLMS).UTC().Format("2006-01-02T15:04:05.000Z")
	session, err := d.openSession(r.Context(), user, &expires)
	if err != nil {
		return err
	}
	session.Set("returnTo", attempt.destination())
	return gwruntime.WriteJSON(w, r, 200, session)
}

func (d Deps) resolveOIDCUser(w http.ResponseWriter, r *http.Request, c oidc.Config, callback string) (*repo.User, signInAttempt, error) {
	if origins := r.Header.Values("Origin"); len(origins) != 1 || origins[0] != c.PublicOrigin {
		return nil, signInAttempt{}, &oidc.Failure{Code: "rejected", Message: "sign-in completion must come from " + c.PublicOrigin}
	}
	var attempt *signInAttempt
	if state, ok := oidc.CallbackState(callback); ok {
		var err error
		attempt, err = d.takeTransaction(w, r, c, state)
		if err != nil {
			return nil, signInAttempt{}, err
		}
	}
	if attempt == nil {
		return nil, signInAttempt{}, &oidc.Failure{Code: "expired", Message: "no sign-in attempt matches this callback"}
	}
	schedule, err := d.Resolvers.BackgroundSchedulerFromContext(r)
	if err != nil {
		return nil, *attempt, err
	}
	account, err := oidc.CompleteAuthorization(r.Context(), c, callback, attempt.Attempt, schedule)
	if err != nil {
		return nil, *attempt, err
	}
	user, err := d.signInProviderAccount(r.Context(), account, c.DefaultGroupIDs)
	return user, *attempt, err
}
