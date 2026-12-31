package cpplugins

import (
	"net/http"

	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/shared"
	gw "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	z "github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

type ControlRoutes interface {
	LookupControlRoutes(id string) (policy string, prepare func(*http.Request, *j.Object) (http.Handler, error))
}

func (d Deps) controlRoute(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	id := r.PathValue("id")
	const missing = "Plugin control routes not found."
	if !shared.PluginIDPattern.MatchString(id) {
		return gw.WriteError(w, r, 404, missing)
	}
	db := plugins.FromRepo(d.Repo)
	manifest, err := d.PluginManager.GetEnabledManifest(ctx, id, db)
	if err != nil {
		return err
	}
	contributions, _ := manifest.Object("contributions")
	routes, ok := contributions.Object("controlRoutes")
	if !ok {
		return gw.WriteError(w, r, 404, missing)
	}
	user, err := gw.UserFromContext(ctx)
	if err != nil {
		return err
	}
	method, err := gw.AuthMethodFromContext(ctx)
	if err != nil {
		return err
	}
	check := func(policy string) error {
		if policy == "authenticated" {
			return nil
		}
		if !user.IsAdmin {
			return &z.RequestError{Status: 403, Message: "Admin privileges required"}
		}
		if method == "api-key" {
			return &z.RequestError{Status: 403, Message: directAdminRequired}
		}
		return nil
	}
	policy, _ := routes.String("auth")
	if err := check(policy); err != nil {
		return err
	}
	response, err := d.PluginManager.WithPluginLease(ctx, plugins.Requirements{"controlRoutes": {id}}, func() (plugins.Repository, plugins.FileStore) {
		return db, d.Resolvers.Bindings(r).FileStore
	}, func() (any, error) {
		policy, prepare := d.ControlRoutes.LookupControlRoutes(id)
		if prepare == nil {
			return nil, &z.RequestError{Status: 503, Message: `Plugin "` + id + `" control routes are unavailable.`}
		}
		if err := check(policy); err != nil {
			return nil, err
		}
		var email, keyID any
		if user.Email != nil {
			email = *user.Email
		}
		if method == "api-key" {
			key, err := gw.APIKeyFromContext(ctx)
			if err != nil {
				return nil, err
			}
			keyID = key.ID
		}
		profile := j.NewObject(j.M("id", j.Int(user.ID)), j.M("username", user.Username), j.M("email", email), j.M("isAdmin", user.IsAdmin))
		return prepare(r, j.NewObject(j.M("user", profile), j.M("authMethod", method), j.M("apiKeyId", keyID)))
	})
	if err != nil {
		return err
	}
	// A lease protects dispatch through the response head, not the streamed body.
	response.(http.Handler).ServeHTTP(w, r)
	return nil
}
