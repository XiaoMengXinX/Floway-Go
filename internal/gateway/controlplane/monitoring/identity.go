package monitoring

import (
	"context"
	"maps"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/collation"
	ac "github.com/XiaoMengXinX/Floway-Go/internal/gateway/accesscontrol"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/access"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

type identity struct {
	actor            *repo.User
	owned            []*repo.APIKey
	names            map[string]string
	users            []*repo.User
	upstreams        []*repo.UpstreamMeta
	visibleUsers     map[int64]bool
	visibleUpstreams map[string]bool
}

func (d Deps) loadMonitoringOverviewIdentity(ctx context.Context) (*identity, error) {
	actor, err := gwruntime.UserFromContext(ctx)
	if err != nil {
		return nil, err
	}
	id := &identity{actor: actor, names: map[string]string{}, visibleUsers: map[int64]bool{}, visibleUpstreams: map[string]bool{}}
	err = shared.Parallel(
		func() error {
			var err error
			id.owned, err = d.Repo.APIKeys.ListByUserIDIncludingDeleted(ctx, actor.ID)
			return err
		},
		func() error {
			var err error
			id.users, err = d.Repo.Users.ListIncludingDeleted(ctx)
			return err
		},
		func() error {
			var err error
			id.upstreams, err = d.Repo.Upstreams.ListMeta(ctx)
			return err
		},
	)
	if err != nil {
		return nil, err
	}
	for _, k := range id.owned {
		id.names[k.ID] = k.Name
	}
	checks := make([]ac.AccessCheck, 0, len(id.users)+len(id.upstreams))
	for _, u := range id.users {
		checks = append(checks, ac.AccessCheck{Target: ac.AccessScope{Kind: ac.UserScope, UserID: u.ID}, Requirement: ac.AccessRequirement{Permission: ac.UserViewStats}})
	}
	for _, u := range id.upstreams {
		checks = append(checks, viewUpstream(u.ID))
	}
	allowed, err := access.CheckMany(ctx, d.Repo, actor, checks)
	if err != nil {
		return nil, err
	}
	for i, u := range id.users {
		if allowed[i] {
			id.visibleUsers[u.ID] = true
		}
	}
	for i, u := range id.upstreams {
		if allowed[len(id.users)+i] {
			id.visibleUpstreams[u.ID] = true
		}
	}
	return id, nil
}

func (id *identity) scope(start, end string) repo.OverviewScope {
	return repo.OverviewScope{
		ActorUserID: id.actor.ID, IsAdmin: id.actor.IsAdmin, Start: start, End: end,
		VisibleUserIDs:   slices.Sorted(maps.Keys(id.visibleUsers)),
		VisibleUpstreams: slices.SortedFunc(maps.Keys(id.visibleUpstreams), j.Compare),
	}
}

func stringArray[S ~string](values []S) *j.Array {
	a := j.NewArray()
	for _, v := range values {
		a.Append(string(v))
	}
	return a
}

func (id *identity) monitoringOverviewVisibility(scope repo.OverviewScope, owned bool) *j.Object {
	users := shared.IDArray(scope.VisibleUserIDs)
	upstreams := stringArray(scope.VisibleUpstreams)
	var visible j.Value
	switch {
	case owned:
		visible = "owned-keys"
	case id.actor.IsAdmin:
		visible = "all"
	default:
		visible = j.NewObject(j.M("userIds", users), j.M("upstreamIds", upstreams))
	}
	keys := stringArray(slices.SortedFunc(maps.Keys(id.names), j.Compare))
	return j.NewObject(
		j.M("scope", j.NewObject(j.M("actorId", j.Int(id.actor.ID)), j.M("ownedKeyIds", keys), j.M("visibility", visible))),
		j.M("metadataVisibility", j.NewObject(j.M("complete", id.actor.IsAdmin), j.M("userIds", users), j.M("upstreamIds", upstreams))))
}

func (id *identity) monitoringUpstreamMetadata(revealed map[string]bool) *j.Array {
	a := j.NewArray()
	slices.SortStableFunc(id.upstreams, func(a, b *repo.UpstreamMeta) int { return collation.Compare(a.ID, b.ID) })
	for _, u := range id.upstreams {
		if id.visibleUpstreams[u.ID] || revealed[u.ID] {
			a.Append(j.NewObject(j.M("id", u.ID), j.M("name", u.Name), j.M("hue", j.Float(u.Hue))))
		}
	}
	return a
}

func keyMetadata(keys []*repo.APIKey) *j.Array {
	a := j.NewArray()
	for _, k := range keys {
		a.Append(j.NewObject(j.M("id", k.ID), j.M("name", k.Name), j.M("createdAt", k.CreatedAt)))
	}
	return a
}

func (id *identity) monitoringIdentityMetadata(revealed map[int64]bool) *j.Object {
	a := j.NewArray()
	for _, u := range id.users {
		if id.visibleUsers[u.ID] || revealed[u.ID] {
			a.Append(j.NewObject(j.M("id", j.Int(u.ID)), j.M("username", u.Username)))
		}
	}
	return j.NewObject(j.M("users", a), j.M("keys", keyMetadata(id.owned)))
}

func (id *identity) monitoringIdentityError(keys []string) error {
	for _, k := range keys {
		if _, ok := id.names[k]; !ok {
			return &zodx.RequestError{Status: 404, Message: "Unknown filter_key_id"}
		}
	}
	return nil
}

func (id *identity) monitoringRecordVisible(key string, upstream *string, owners *j.Object) bool {
	return id.actor.IsAdmin || id.visibleUsers[usageUserIDForKey(key, owners)] || upstream != nil && id.visibleUpstreams[*upstream]
}

func (id *identity) compareOwnedKeyGroup(a, b string) int {
	named := func(k string) contracts.NamedAPIKey {
		name, ok := id.names[k]
		if !ok {
			name = k
		}
		return contracts.NamedAPIKey{ID: k, Name: name}
	}
	return contracts.CompareAPIKeysByName(named(a), named(b))
}
