package upstreams

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"

	ac "github.com/XiaoMengXinX/Floway-Go/internal/gateway/accesscontrol"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/access"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	gw "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type modelUse struct {
	allowed bool
	count   *int64
}

func (d Deps) inspectModelUse(ctx context.Context, subject *repo.User, items []*repo.UpstreamMeta) (map[string]modelUse, error) {
	if subject.IsAdmin {
		return nil, nil
	}
	result := make(map[string]modelUse, len(items))
	if len(items) == 0 {
		return result, nil
	}
	resolver, err := access.LoadSubjectAccessResolver(ctx, d.Repo, subject)
	if err != nil {
		return nil, err
	}
	eval := ac.AccessEvaluation{TargetGroups: []int64{}, SubjectUserID: &subject.ID}
	plan := resolver.PlanModelUse(eval)
	scope := gw.EffectiveUpstreamIDsFromContext(ctx)
	requirement := ac.AccessRequirement{Permission: ac.ModelUse}
	var inspect []string
	for _, u := range items {
		grant, err := resolver.Satisfies(ctx, ac.AccessScope{Kind: ac.UpstreamScope, UpstreamID: u.ID}, requirement, eval)
		if err != nil {
			return nil, err
		}
		use := modelUse{allowed: grant}
		if u.Enabled && slices.Contains(plan.UpstreamsWithModelRules, u.ID) && (grant || slices.Contains(plan.UpstreamsWithModelGrants, u.ID) && (scope == nil || slices.Contains(scope, u.ID))) {
			inspect = append(inspect, u.ID)
			use.count = new(int64)
		}
		result[u.ID] = use
	}
	if len(inspect) == 0 {
		return result, nil
	}
	models, err := d.Repo.UpstreamModels.ListAddressableIDsForUpstreams(ctx, inspect)
	if err != nil {
		return nil, err
	}
	seen := map[[2]string]bool{}
	for _, m := range models {
		key := [2]string{m.UpstreamID, m.ModelID}
		if seen[key] {
			continue
		}
		target := ac.AccessScope{Kind: ac.UpstreamModelScope, UpstreamID: m.UpstreamID, Model: ac.ModelPattern{Kind: ac.ExactPattern, Value: m.AddressableID}}
		allowed, err := resolver.Satisfies(ctx, target, requirement, eval)
		if err != nil {
			return nil, err
		}
		if allowed {
			seen[key] = true
			use := result[m.UpstreamID]
			use.allowed = true
			*use.count++
			result[m.UpstreamID] = use
		}
	}
	return result, nil
}

func (d Deps) listUpstreamOptions(w http.ResponseWriter, r *http.Request, q *j.Object) error {
	ctx := r.Context()
	user, err := gw.UserFromContext(ctx)
	if err != nil {
		return err
	}
	items, err := d.Repo.Upstreams.ListMeta(ctx)
	if err != nil {
		return err
	}
	slices.SortStableFunc(items, func(a, b *repo.UpstreamMeta) int { return cmp.Compare(a.SortOrder, b.SortOrder) })
	var grants []bool
	var use map[string]modelUse
	if !user.IsAdmin {
		switch q.Field("view") {
		case "all":
			return gw.WriteError(w, r, 403, "Admin privileges required")
		case "view":
			checks := make([]ac.AccessCheck, len(items))
			for i, u := range items {
				checks[i] = ac.AccessCheck{Target: ac.AccessScope{Kind: ac.UpstreamScope, UpstreamID: u.ID}, Requirement: ac.AccessRequirement{Permission: ac.UpstreamView}}
			}
			grants, err = access.CheckMany(ctx, d.Repo, user, checks)
			if err != nil {
				return err
			}
		default:
			use, err = d.inspectModelUse(ctx, user, items)
			if err != nil {
				return err
			}
			if use == nil {
				return errors.New("Non-admin Model.Use resolution returned an admin projection")
			}
		}
	}
	ids := make([]string, 0, len(items))
	visible := make([]*repo.UpstreamMeta, 0, len(items))
	for i, u := range items {
		if grants != nil && !grants[i] || use != nil && !use[u.ID].allowed {
			continue
		}
		ids = append(ids, u.ID)
		visible = append(visible, u)
	}
	counts, err := d.Repo.UpstreamModels.CountActiveByUpstream(ctx, ids)
	if err != nil {
		return err
	}
	out := j.NewArray()
	for _, u := range visible {
		count := counts[u.ID]
		if count != nil && use[u.ID].count != nil {
			count = use[u.ID].count
		}
		out.Append(j.NewObject(j.M("id", u.ID), j.M("name", u.Name), j.M("kind", u.Kind), j.M("enabled", u.Enabled), j.M("hue", j.Float(u.Hue)), j.M("modelCount", nullableInt(count))))
	}
	return gw.WriteJSON(w, r, 200, out)
}
