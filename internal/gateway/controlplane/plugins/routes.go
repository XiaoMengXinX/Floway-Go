// Package cpplugins serves plugin management, dashboard assets and SDK downloads.
package cpplugins

import (
	"context"
	"io"
	"net/http"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/routing"
	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	z "github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

const PluginsAPIBasePath = "/api/plugins"
const directAdminRequired = "Direct admin authentication (session or x-floway-admin-key) is required"

var pluginOpErrorStatus = map[string]int{"invalid-archive": 400, "not-found": 404, "conflict": 409}
var updatePluginBody = z.StrictObject(z.F("enabled", z.Boolean()))

type Manager interface {
	GetEnabledManifest(context.Context, string, plugins.Repository) (*j.Object, error)
	WithPluginLease(context.Context, plugins.Requirements, func() (plugins.Repository, plugins.FileStore), func() (any, error)) (any, error)
	GetWebRuntimeResponse(context.Context, plugins.Repository, func(string, string, string) string) (*j.Object, error)
	ReadWebAsset(context.Context, string, string, string, plugins.Repository, plugins.FileStore) ([]byte, error)
	ListReports(context.Context, plugins.Repository) (*j.Array, error)
	ReadArchive(context.Context, string, plugins.Repository, plugins.FileStore) (*plugins.ArchiveDownload, error)
	ValidateArchive(context.Context, []byte, plugins.Repository) (*j.Object, error)
	InstallOrUpdate(context.Context, []byte, plugins.Repository, plugins.FileStore) (*j.Object, error)
	SetEnabled(context.Context, string, bool, plugins.Repository, plugins.FileStore) (*j.Object, error)
	Uninstall(context.Context, string, plugins.Repository, plugins.FileStore) error
}

var _ Manager = (*plugins.PluginManager)(nil)

type Deps struct {
	Repo          *repo.Repo
	Resolvers     gwruntime.Resolvers
	PluginManager Manager
	ControlRoutes ControlRoutes
}

func Register(m *routing.Mux, d Deps) {
	d.createPluginSDKRoutes(m)
	d.createPluginRoutes(m)
}

func (d Deps) createPluginRoutes(m *routing.Mux) {
	const base = PluginsAPIBasePath
	m.Auth("GET", base+"/web-runtime", d.webRuntime)
	m.Auth("ALL", base+"/:id/ext", d.controlRoute)
	m.Auth("ALL", base+"/:id/ext/*", d.controlRoute)
	m.Auth("GET", base+"/:id/:sha256/assets/*", d.webAsset)
	m.Admin("GET", base, adminDirectAuthMiddleware(d.list))
	m.Admin("GET", base+"/:id/archive", adminDirectAuthMiddleware(d.archive))
	m.Admin("POST", base+"/validate", adminDirectAuthMiddleware(handlePluginOp(d.validate)))
	m.Admin("POST", base, adminDirectAuthMiddleware(handlePluginOp(d.install)))
	m.Admin("PATCH", base+"/:id", adminDirectAuthMiddleware(handlePluginOp(routing.JSON(updatePluginBody, d.setEnabled))))
	m.Admin("DELETE", base+"/:id", adminDirectAuthMiddleware(handlePluginOp(d.uninstall)))
}

func adminDirectAuthMiddleware(next gwruntime.Handler) gwruntime.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		method, err := gwruntime.AuthMethodFromContext(r.Context())
		if err != nil {
			return err
		}
		if method == "api-key" {
			return gwruntime.WriteError(w, r, 403, directAdminRequired)
		}
		return next(w, r)
	}
}

func handlePluginOp(next gwruntime.Handler) gwruntime.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		err := next(w, r)
		op, ok := err.(*plugins.PluginOperationError)
		if !ok {
			return err
		}
		out := j.NewObject(j.M("error", op.Message))
		if op.InUse != nil {
			out.Set("inUse", op.InUse)
		}
		if op.Diagnostics != nil {
			out.Set("diagnostics", op.Diagnostics)
		}
		return gwruntime.WriteJSON(w, r, pluginOpErrorStatus[op.Code], out)
	}
}

func (d Deps) list(w http.ResponseWriter, r *http.Request) error {
	list, err := d.PluginManager.ListReports(r.Context(), plugins.FromRepo(d.Repo))
	if err != nil {
		return err
	}
	return gwruntime.WriteJSON(w, r, 200, j.NewObject(j.M("plugins", list)))
}

func (d Deps) archive(w http.ResponseWriter, r *http.Request) error {
	b, err := d.Resolvers.GatewayRuntimeBindingsFromContext(r)
	if err != nil {
		return err
	}
	id := r.PathValue("id")
	file, err := d.PluginManager.ReadArchive(r.Context(), id, plugins.FromRepo(d.Repo), b.FileStore)
	if err != nil {
		return err
	}
	if file == nil {
		return gwruntime.WriteError(w, r, 404, `Plugin "`+id+`" archive not found.`)
	}
	return download(w, file.Bytes, file.Filename, "application/octet-stream", "private, no-store")
}

func readUploadedPluginBytes(r *http.Request) ([]byte, error) {
	data, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, &z.RequestError{Status: 400, Message: "Plugin archive body is empty"}
	}
	return data, nil
}

func (d Deps) validate(w http.ResponseWriter, r *http.Request) error {
	data, err := readUploadedPluginBytes(r)
	if err != nil {
		return err
	}
	result, err := d.PluginManager.ValidateArchive(r.Context(), data, plugins.FromRepo(d.Repo))
	if err != nil {
		return err
	}
	return gwruntime.WriteJSON(w, r, 200, result)
}

func (d Deps) install(w http.ResponseWriter, r *http.Request) error {
	data, err := readUploadedPluginBytes(r)
	if err != nil {
		return err
	}
	b, err := d.Resolvers.GatewayRuntimeBindingsFromContext(r)
	if err != nil {
		return err
	}
	result, err := d.PluginManager.InstallOrUpdate(r.Context(), data, plugins.FromRepo(d.Repo), b.FileStore)
	if err != nil {
		return err
	}
	status := 200
	if result.Field("created") == true {
		status = 201
	}
	return gwruntime.WriteJSON(w, r, status, result.Field("report"))
}

func (d Deps) setEnabled(w http.ResponseWriter, r *http.Request, body *j.Object) error {
	b, err := d.Resolvers.GatewayRuntimeBindingsFromContext(r)
	if err != nil {
		return err
	}
	result, err := d.PluginManager.SetEnabled(r.Context(), r.PathValue("id"), body.Field("enabled") == true, plugins.FromRepo(d.Repo), b.FileStore)
	if err != nil {
		return err
	}
	return gwruntime.WriteJSON(w, r, 200, result)
}

func (d Deps) uninstall(w http.ResponseWriter, r *http.Request) error {
	b, err := d.Resolvers.GatewayRuntimeBindingsFromContext(r)
	if err != nil {
		return err
	}
	if err = d.PluginManager.Uninstall(r.Context(), r.PathValue("id"), plugins.FromRepo(d.Repo), b.FileStore); err != nil {
		return err
	}
	return gwruntime.WriteJSON(w, r, 200, j.NewObject(j.M("ok", true)))
}
