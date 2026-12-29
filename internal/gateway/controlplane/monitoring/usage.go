package monitoring

import (
	"context"
	"fmt"
	"net/http"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

const rangeRequired = "start and end query parameters are required (e.g. 2026-03-09T00)"

type usageView struct {
	view        string
	scopeUserID int64
	keyID       string
}

func resolveUsageView(ctx context.Context, q *j.Object) (usageView, error) {
	view, _ := q.String("view")
	key, _ := q.String("key_id")
	result := usageView{view: view, keyID: key}
	if view == "self-by-key" {
		user, err := gwruntime.UserFromContext(ctx)
		if err != nil {
			return usageView{}, err
		}
		result.scopeUserID = user.ID
	} else if key != "" {
		return usageView{}, &zodx.RequestError{Status: 400, Message: "key_id is not allowed in all-by-user mode"}
	}
	return result, nil
}

func (d Deps) tokenUsage(w http.ResponseWriter, r *http.Request, q *j.Object) error {
	return d.usage(w, r, q, false)
}

func (d Deps) webSearchUsage(w http.ResponseWriter, r *http.Request, q *j.Object) error {
	return d.usage(w, r, q, true)
}

func (d Deps) usage(w http.ResponseWriter, r *http.Request, q *j.Object, search bool) error {
	start, _ := q.String("start")
	end, _ := q.String("end")
	if start == "" || end == "" {
		return gwruntime.WriteError(w, r, 400, rangeRequired)
	}
	backend, hasBackend := q.String("backend")
	if search && hasBackend && !contracts.IsWebSearchBackendName(backend) {
		return gwruntime.WriteError(w, r, 400, "backend must be one of 'tavily', 'microsoft-web-iq', 'jina'")
	}
	ctx := r.Context()
	view, err := resolveUsageView(ctx, q)
	if err != nil {
		return err
	}
	request := usageRequest{usageView: view, start: start, end: end, backend: backend, search: search}
	var body j.Value
	if view.view == "all-by-user" {
		body, err = d.usageByUser(ctx, request, q.Field("include_user_metadata") == "1")
	} else {
		body, err = d.usageByKey(ctx, request, q.Field("include_key_metadata") == "1")
	}
	if err != nil {
		return err
	}
	return gwruntime.WriteJSON(w, r, 200, body)
}

type usageRequest struct {
	usageView
	start, end, backend string
	search              bool
}

func (q usageRequest) searchQuery() repo.WebSearchUsageQuery {
	return repo.WebSearchUsageQuery{Start: q.start, End: q.end, Backend: q.backend, KeyID: q.keyID}
}

func (q usageRequest) withMetadata(records *j.Array, field string, metadata j.Value) *j.Object {
	return j.NewObject(j.M("view", q.view), j.M("records", records), j.M(field, metadata))
}

func (d Deps) usageByUser(ctx context.Context, q usageRequest, include bool) (j.Value, error) {
	var keys []*repo.APIKey
	var id *identity
	var usage []contracts.UsageRecord
	var searches []contracts.WebSearchUsageRecord
	err := shared.Parallel(
		func() error {
			var err error
			if q.search {
				searches, err = d.Repo.WebSearchUsage.Query(ctx, q.searchQuery())
			} else {
				usage, err = d.Repo.Usage.Query(ctx, repo.UsageQuery{Start: q.start, End: q.end})
			}
			return err
		},
		func() error {
			var err error
			keys, err = d.Repo.APIKeys.ListIncludingDeleted(ctx)
			return err
		},
		func() error {
			var err error
			id, err = d.loadMonitoringOverviewIdentity(ctx)
			return err
		},
	)
	if err != nil {
		return nil, err
	}
	owners := BuildKeyToUserMap(keys)
	var records *j.Array
	if q.search {
		searches = slices.DeleteFunc(searches, func(v contracts.WebSearchUsageRecord) bool { return !id.monitoringRecordVisible(v.KeyID, nil, owners) })
		records = AggregateWebSearchUsageByUser(searches, owners)
	} else {
		usage = slices.DeleteFunc(usage, func(v contracts.UsageRecord) bool { return !id.monitoringRecordVisible(v.KeyID, v.Upstream, owners) })
		records, err = AggregateUsageByUserForDisplay(usage, owners)
		if err != nil {
			return nil, err
		}
	}
	if !include {
		return records, nil
	}
	revealed := map[int64]bool{}
	for _, v := range records.All() {
		n, _ := v.(*j.Object).Number("userId")
		revealed[int64(n.Float64())] = true
	}
	return q.withMetadata(records, "users", id.monitoringIdentityMetadata(revealed).Field("users")), nil
}

func (d Deps) usageByKey(ctx context.Context, q usageRequest, include bool) (j.Value, error) {
	keys, err := d.Repo.APIKeys.ListByUserIDIncludingDeleted(ctx, q.scopeUserID)
	if err != nil {
		return nil, err
	}
	owned := make(map[string]*repo.APIKey, len(keys))
	for _, k := range keys {
		owned[k.ID] = k
	}
	if q.keyID != "" && owned[q.keyID] == nil {
		return nil, &zodx.RequestError{Status: 404, Message: "Unknown key_id"}
	}
	var records *j.Array
	if q.search {
		searches, err := d.Repo.WebSearchUsage.Query(ctx, q.searchQuery())
		if err != nil {
			return nil, err
		}
		searches = slices.DeleteFunc(searches, func(v contracts.WebSearchUsageRecord) bool { return owned[v.KeyID] == nil })
		records = AggregateWebSearchUsageByKey(searches)
		if !include {
			return records, nil
		}
	} else {
		ids := make([]string, 0, len(keys))
		if q.keyID != "" {
			ids = append(ids, q.keyID)
		} else {
			for _, k := range keys {
				ids = append(ids, k.ID)
			}
		}
		usage, err := d.Repo.Usage.Query(ctx, repo.UsageQuery{Start: q.start, End: q.end, KeyIDs: ids})
		if err != nil {
			return nil, err
		}
		records, err = AggregateUsageForDisplay(usage)
		if err != nil {
			return nil, err
		}
	}
	for _, v := range records.All() {
		row := v.(*j.Object)
		key, _ := row.String("keyId")
		k := owned[key]
		if k == nil {
			prefix := ""
			if q.search {
				prefix = "search "
			}
			return nil, fmt.Errorf("%susage row references unknown key %s for user %d", prefix, key, q.scopeUserID)
		}
		row.Set("keyName", k.Name)
		row.Set("keyCreatedAt", k.CreatedAt)
	}
	if !include {
		return records, nil
	}
	return q.withMetadata(records, "keys", keyMetadata(keys)), nil
}
