package proxies

import (
	"fmt"
	"net/http"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func BackoffRowToJSON(row repo.ProxyBackoff, u *repo.UpstreamMeta) *j.Object {
	upstream := j.NewObject(j.M("id", u.ID), j.M("name", u.Name), j.M("kind", u.Kind), j.M("hue", j.Float(u.Hue)))
	var message, at j.Value
	if row.LastError != nil {
		message = *row.LastError
	}
	if row.LastErrorAt != nil {
		at = j.Int(*row.LastErrorAt)
	}
	return j.NewObject(j.M("proxy_id", row.ProxyID), j.M("upstream_id", row.UpstreamID), j.M("upstream", upstream),
		j.M("fail_count", j.Int(row.FailCount)), j.M("expires_at", j.Int(row.ExpiresAt)), j.M("last_error", message), j.M("last_error_at", at))
}

func BackoffRowsToJSON(rows []repo.ProxyBackoff, meta []*repo.UpstreamMeta) (*j.Array, error) {
	byID := make(map[string]*repo.UpstreamMeta, len(meta))
	for _, u := range meta {
		byID[u.ID] = u
	}
	list := j.NewArray()
	for _, row := range rows {
		u := byID[row.UpstreamID]
		if u == nil {
			return nil, fmt.Errorf("Proxy backoff references missing upstream %s", row.UpstreamID)
		}
		list.Append(BackoffRowToJSON(row, u))
	}
	return list, nil
}

func (d Deps) listAllBackoffs(w http.ResponseWriter, r *http.Request) error {
	rows, err := d.Repo.ProxyBackoffs.ListAll(r.Context())
	if err != nil {
		return err
	}
	return d.writeBackoffs(w, r, rows)
}

func (d Deps) listProxyBackoffs(w http.ResponseWriter, r *http.Request) error {
	rows, err := d.Repo.ProxyBackoffs.ListForProxy(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	return d.writeBackoffs(w, r, rows)
}

func (d Deps) writeBackoffs(w http.ResponseWriter, r *http.Request, rows []repo.ProxyBackoff) error {
	ids := make([]string, len(rows))
	for i, row := range rows {
		ids[i] = row.UpstreamID
	}
	meta, err := d.Repo.Upstreams.GetMetaByIDs(r.Context(), ids)
	if err != nil {
		return err
	}
	list, err := BackoffRowsToJSON(rows, meta)
	if err != nil {
		return err
	}
	return gwruntime.WriteJSON(w, r, 200, list)
}

func (d Deps) resetProxyBackoffs(w http.ResponseWriter, r *http.Request, body *j.Object) error {
	id := r.PathValue("id")
	var err error
	if upstream, ok := body.String("upstream_id"); ok {
		err = d.Repo.ProxyBackoffs.Reset(r.Context(), id, upstream)
	} else {
		err = d.Repo.ProxyBackoffs.ResetForProxy(r.Context(), id)
	}
	if err != nil {
		return err
	}
	return gwruntime.WriteJSON(w, r, 200, j.NewObject(j.M("ok", true)))
}
