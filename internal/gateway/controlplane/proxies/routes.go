// Package proxies serves proxy configuration, backoff management and egress checks.
package proxies

import (
	"net/http"
	"strings"

	"github.com/google/uuid"

	ac "github.com/XiaoMengXinX/Floway-Go/internal/gateway/accesscontrol"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/access"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/routing"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/schemas"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy/shared"
)

type Deps struct {
	Repo       *repo.Repo
	UUID       func() string
	SocketDial platform.SocketDial
}

func Register(m *routing.Mux, d Deps) {
	if d.UUID == nil {
		d.UUID = uuid.NewString
	}
	m.Auth("GET", "/api/proxy-options", routing.Query(schemas.ProxyOptionsQuery, d.listProxyOptions))
	m.Admin("GET", "/api/proxies", d.listProxies)
	m.Admin("GET", "/api/proxies/backoffs", d.listAllBackoffs)
	m.Admin("POST", "/api/proxies", routing.JSON(schemas.CreateProxyBody, d.createProxy))
	m.Admin("POST", "/api/proxies/test", routing.JSON(schemas.TestProxyBody, d.testProxy))
	m.Admin("POST", "/api/proxies/:id/backoffs/reset", routing.JSON(schemas.ResetBackoffBody, d.resetProxyBackoffs))
	m.Admin("GET", "/api/proxies/:id/backoffs", d.listProxyBackoffs)
	m.Admin("PATCH", "/api/proxies/:id", routing.JSON(schemas.UpdateProxyBody, d.updateProxy))
	m.Admin("DELETE", "/api/proxies/:id", d.deleteProxy)
}

func ProxyRecordToJSON(p *repo.Proxy) *j.Object {
	var timeout j.Value
	if p.DialTimeoutSeconds != nil {
		timeout = j.Float(*p.DialTimeoutSeconds)
	}
	return j.NewObject(j.M("id", p.ID), j.M("name", p.Name), j.M("url", p.URL), j.M("created_at", p.CreatedAt), j.M("updated_at", p.UpdatedAt), j.M("dial_timeout_seconds", timeout))
}

func (d Deps) listProxies(w http.ResponseWriter, r *http.Request) error {
	records, err := d.Repo.Proxies.List(r.Context())
	if err != nil {
		return err
	}
	list := j.NewArray()
	for _, record := range records {
		list.Append(ProxyRecordToJSON(record))
	}
	return gwruntime.WriteJSON(w, r, 200, list)
}

func (d Deps) listProxyOptions(w http.ResponseWriter, r *http.Request, query *j.Object) error {
	ctx := r.Context()
	user, err := gwruntime.UserFromContext(ctx)
	if err != nil {
		return err
	}
	id, _ := query.String("upstream_id")
	ids := []string{id}
	meta, err := d.Repo.Upstreams.GetMetaByIDs(ctx, ids)
	if err != nil {
		return err
	}
	if len(meta) == 0 {
		return gwruntime.WriteError(w, r, 404, "Upstream not found")
	}
	permissions, err := access.ResolveUpstreamAccesses(ctx, d.Repo, user, ids)
	if err != nil {
		return err
	}
	if a := permissions[id]; !a.View && a.Edit == ac.EditOff {
		return gwruntime.WriteError(w, r, 404, "Upstream not found")
	}
	records, err := d.Repo.Proxies.List(ctx)
	if err != nil {
		return err
	}
	list := j.NewArray()
	for _, record := range records {
		list.Append(j.NewObject(j.M("id", record.ID), j.M("name", record.Name)))
	}
	return gwruntime.WriteJSON(w, r, 200, list)
}

func proxyURIValidationError(err error) string {
	return "Invalid proxy URI: " + strings.TrimPrefix(err.Error(), "malformed proxy URI: ")
}

func dialTimeout(body *j.Object) *float64 {
	if n, ok := body.Number("dial_timeout_seconds"); ok {
		seconds := n.Float64()
		return &seconds
	}
	return nil
}

func (d Deps) createProxy(w http.ResponseWriter, r *http.Request, body *j.Object) error {
	url, _ := body.String("url")
	if _, err := shared.ParseURI(url); err != nil {
		return gwruntime.WriteError(w, r, 400, proxyURIValidationError(err))
	}
	name, _ := body.String("name")
	record, err := d.Repo.Proxies.Insert(r.Context(), repo.ProxyInput{ID: gwruntime.ShortIDFromUUID("proxy", d.UUID()), Name: name, URL: url, DialTimeoutSeconds: dialTimeout(body)})
	if err != nil {
		return err
	}
	return gwruntime.WriteJSON(w, r, 201, ProxyRecordToJSON(record))
}

func (d Deps) updateProxy(w http.ResponseWriter, r *http.Request, body *j.Object) error {
	var patch repo.ProxyPatch
	patch.URL.Value, patch.URL.Set = body.String("url")
	if patch.URL.Set {
		if _, err := shared.ParseURI(patch.URL.Value); err != nil {
			return gwruntime.WriteError(w, r, 400, proxyURIValidationError(err))
		}
	}
	patch.Name.Value, patch.Name.Set = body.String("name")
	patch.DialTimeoutSeconds.Set = body.Has("dial_timeout_seconds")
	patch.DialTimeoutSeconds.Value = dialTimeout(body)
	record, changed, err := d.Repo.Proxies.Patch(r.Context(), r.PathValue("id"), patch)
	if err != nil {
		return err
	}
	if record == nil {
		return gwruntime.WriteError(w, r, 404, "Proxy not found")
	}
	if changed {
		if err := d.Repo.ProxyBackoffs.ResetForProxy(r.Context(), record.ID); err != nil {
			return err
		}
	}
	return gwruntime.WriteJSON(w, r, 200, ProxyRecordToJSON(record))
}

func (d Deps) deleteProxy(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("id")
	store := d.Repo.Proxies
	refs, err := store.FindUpstreamsReferencing(r.Context(), id)
	if err != nil {
		return err
	}
	if len(refs) == 0 {
		deleted, err := store.Delete(r.Context(), id)
		if err != nil {
			return err
		}
		if deleted {
			w.WriteHeader(204)
			return nil
		}
		refs, err = store.FindUpstreamsReferencing(r.Context(), id)
		if err != nil {
			return err
		}
		if len(refs) == 0 {
			return gwruntime.WriteError(w, r, 404, "Proxy not found")
		}
	}
	ids := j.NewArray()
	for _, ref := range refs {
		ids.Append(ref)
	}
	return gwruntime.WriteJSON(w, r, 409, j.NewObject(j.M("error", "Proxy is referenced by upstreams"), j.M("referencing_upstream_ids", ids)))
}
