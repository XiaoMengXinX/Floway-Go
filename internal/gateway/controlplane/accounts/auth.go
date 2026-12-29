package accounts

import (
	"context"
	"net/http"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/access"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func (d Deps) sessionCapabilities(ctx context.Context, user *repo.User) (shared.Capabilities, error) {
	var caps shared.Capabilities
	err := shared.Parallel(
		func() error {
			var err error
			caps.CanViewPermissions, err = access.CanViewPermissions(ctx, d.Repo, user)
			return err
		},
		func() error {
			var err error
			caps.CanViewUpstreams, err = access.CanViewUpstreams(ctx, d.Repo, user)
			return err
		},
	)
	if err != nil {
		return shared.Capabilities{}, err
	}
	return caps, nil
}

func (d Deps) sessionUser(ctx context.Context, user *repo.User) (*j.Object, error) {
	var preferences contracts.UserPreferences
	var caps shared.Capabilities
	err := shared.Parallel(
		func() error {
			var err error
			caps, err = d.sessionCapabilities(ctx, user)
			return err
		},
		func() error {
			var err error
			preferences, err = d.Repo.UserPreferences.Get(ctx, user.ID)
			return err
		},
	)
	if err != nil {
		return nil, err
	}
	return shared.UserToSessionWire(user, caps, preferences.Object()), nil
}

func (d Deps) resolveLoginUser(ctx context.Context, username, password string) (*repo.User, error) {
	if username == "" {
		return gwruntime.ResolveAuthenticatedAdminKey(ctx, d.Repo, password)
	}
	lookup := d.Repo.Users.FindByUsername
	if strings.Contains(username, "@") {
		lookup = d.Repo.Users.FindByEmail
		username = j.LowerCase(username)
	}
	user, err := lookup(ctx, username)
	if err != nil {
		return nil, err
	}
	if user == nil || user.PasswordHash == nil || *user.PasswordHash == "" {
		dummy, err := shared.DummyPasswordHash()
		if err != nil {
			return nil, err
		}
		_, err = shared.VerifyPassword(password, dummy)
		return nil, err
	}
	match, err := shared.VerifyPassword(password, *user.PasswordHash)
	if err != nil || !match {
		return nil, err
	}
	return user, nil
}

func (d Deps) authLogin(w http.ResponseWriter, r *http.Request, body *j.Object) error {
	ctx := r.Context()
	username, _ := body.String("username")
	password, _ := body.String("password")
	user, err := d.resolveLoginUser(ctx, username, password)
	if err != nil {
		return err
	}
	if user == nil {
		return gwruntime.WriteError(w, r, 401, "Invalid email, username, or password")
	}
	// SQLite commits the session before the preference reads start. A read
	// failure leaves that session in place, and a write error takes precedence.
	session, createErr := d.Repo.Sessions.Create(ctx, user.ID)
	wire, err := d.sessionUser(ctx, user)
	if createErr != nil {
		return createErr
	}
	if err != nil {
		return err
	}
	return gwruntime.WriteJSON(w, r, 200, j.NewObject(j.M("token", session.ID), j.M("user", wire)))
}

func (d Deps) authLogout(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	if id := gwruntime.SessionIDFromContext(ctx); id != "" {
		if _, err := d.Repo.Sessions.DeleteByID(ctx, id); err != nil {
			return err
		}
	}
	return ok(w, r)
}

func (d Deps) authMe(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	user, err := gwruntime.UserFromContext(ctx)
	if err != nil {
		return err
	}
	method, err := gwruntime.AuthMethodFromContext(ctx)
	if err != nil {
		return err
	}
	wire, err := d.sessionUser(ctx, user)
	if err != nil {
		return err
	}
	var keyInfo j.Value
	if method == "api-key" {
		key, err := gwruntime.APIKeyFromContext(ctx)
		if err != nil {
			return err
		}
		keyInfo = j.NewObject(j.M("id", key.ID), j.M("name", key.Name))
	}
	return gwruntime.WriteJSON(w, r, 200, j.NewObject(j.M("user", wire), j.M("viaApiKey", method == "api-key"), j.M("apiKey", keyInfo)))
}
